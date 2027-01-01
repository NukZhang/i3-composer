package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/store"
)

const migrationRoot = "database/migrations/"
const resourceRoot = "backend/src/main/resources/db/migration/"

func hasFlywayMigrations(files map[string]string) bool { return HasFlywayMigrations(files) }
func migrationPath(name string) bool {
	return (strings.HasPrefix(name, migrationRoot) || strings.HasPrefix(name, resourceRoot)) && strings.HasSuffix(name, ".sql")
}
func HasFlywayMigrations(files map[string]string) bool {
	for name := range files {
		if migrationPath(name) {
			return true
		}
	}
	return false
}

func DeclaredMigrationDialect(files map[string]string) string {
	for _, key := range []string{"pbc.yaml", "capability-manifest.yaml", "backend/pom.xml"} {
		pattern := `(?im)(?:^\s*|[{,]\s*)(?:dialect|database|dbType|engine|vendor|type|provider):\s*["']?(postgres(?:ql)?(?:16)?|mysql8?)\b`
		if key == "backend/pom.xml" {
			pattern = `(?i)(postgresql|mysql-connector-j|flyway-mysql)`
		}
		if m := regexp.MustCompile(pattern).FindStringSubmatch(files[key]); m != nil {
			if strings.Contains(strings.ToLower(m[1]), "mysql") {
				return "mysql"
			}
			return "postgres"
		}
	}
	return ""
}
func MigrationDialect(files map[string]string) string {
	if dialect := DeclaredMigrationDialect(files); dialect != "" {
		return dialect
	}
	pg := regexp.MustCompile(`(?i)\b(serial|bigserial|jsonb|btree_gist|timestamptz|uuid|exclude|ilike)\b|create extension|::|unique index[^;]+where`)
	for n, sql := range files {
		if migrationPath(n) && (strings.Contains(n, "/postgresql/") || pg.MatchString(sql)) {
			return "postgres"
		}
	}
	return "mysql"
}

type MigrationRequest struct {
	Commit, By, Dialect, BaselineTag, BaselineCommit string
	Files, Baseline                                  map[string]string
	Jar                                              []byte
}

var migrationName = regexp.MustCompile(`^V([0-9]+)__[a-zA-Z0-9_]+\.sql$`)
var comments = regexp.MustCompile(`--[^\n]*|(?s:/\*.*?\*/)`)
var forbidden = regexp.MustCompile(`(?i)\b(drop\s+table|truncate|pbc_seed|pbc_demo|demo_user|fixture_only|case[0-9]+)\b`)

type scripts map[string]string

func collectScripts(files map[string]string, dialect string) (scripts, error) {
	out := scripts{}
	seen := map[int]bool{}
	bad := errors.New("迁移目录、版本、锁文件、破坏性 DDL 或种子检查失败")
	if files[codegen.V4Receipt] != "" && files["database/migrations.lock.json"] == "" {
		return nil, bad
	}
	lock := map[string]string{}
	if raw, ok := files["database/migrations.lock.json"]; ok && (json.Unmarshal([]byte(raw), &lock) != nil || lock == nil) {
		return nil, bad
	}
	for n, sql := range files {
		if !strings.HasPrefix(n, migrationRoot) && !strings.HasPrefix(n, resourceRoot) {
			continue
		}
		key := strings.TrimPrefix(strings.TrimPrefix(n, migrationRoot), resourceRoot)
		folder := path.Dir(key)
		if folder == "postgresql" && dialect == "mysql" || folder == "mysql" && dialect == "postgres" {
			continue
		}
		if folder != "." && folder != "common" && folder != "postgresql" && folder != "mysql" {
			return nil, bad
		}
		m := migrationName.FindStringSubmatch(path.Base(n))
		if m == nil {
			return nil, bad
		}
		v, err := strconv.Atoi(m[1])
		clean := comments.ReplaceAllString(sql, " ")
		if err != nil || v < 1 || seen[v] || strings.TrimSpace(clean) == "" || forbidden.MatchString(clean) {
			return nil, bad
		}
		seen[v] = true
		out[n] = sql
		if _, ok := files["database/migrations.lock.json"]; ok {
			k := strings.TrimPrefix(key, "common/")
			if lock[k] != fmt.Sprintf("%x", sha256.Sum256([]byte(sql))) {
				return nil, bad
			}
			delete(lock, k)
		}
	}
	if len(lock) > 0 || len(out) == 0 {
		return nil, bad
	}
	return out, nil
}

func checkHistory(old, cur scripts) error {
	max := 0
	for name, body := range old {
		if cur[name] != body {
			return errors.New("已发布迁移被删除或修改")
		}
		n, _ := strconv.Atoi(migrationName.FindStringSubmatch(path.Base(name))[1])
		if n > max {
			max = n
		}
	}
	for name := range cur {
		if _, ok := old[name]; !ok {
			n, _ := strconv.Atoi(migrationName.FindStringSubmatch(path.Base(name))[1])
			if n <= max {
				return errors.New("新增版本早于已发布迁移")
			}
		}
	}
	return nil
}

// 只允许本地 Engine。数据库不发布端口，Flyway 仅共享其隔离网络命名空间。
type migrationBox struct {
	backlogEngine
	ctx     context.Context
	pg      bool
	db, cli string
}

var unavailable = errors.New("判不了，Docker、数据库或 Flyway 不可用")
var sqlFailed = errors.New("数据库执行失败")

func (b *migrationBox) start(image, network string, env []string, tmp string) (string, error) {
	host := map[string]any{"NetworkMode": network}
	cfg := map[string]any{"Image": image, "Env": env, "Labels": map[string]string{"io.i3-composer.migration-verify": "true"}, "HostConfig": host}
	if tmp != "" {
		host["Tmpfs"] = map[string]string{tmp: "rw,size=1g"}
	} else {
		cfg["Entrypoint"] = []string{"sleep", "600"}
	}
	var res struct{ ID string }
	if b.json(b.ctx, "POST", "/containers/create", cfg, &res) != nil || res.ID == "" {
		return "", unavailable
	}
	if b.json(b.ctx, "POST", "/containers/"+res.ID+"/start", nil, nil) != nil {
		return res.ID, unavailable
	}
	return res.ID, nil
}

func (b *migrationBox) close() error {
	var failure error
	for _, id := range []string{b.cli, b.db} {
		if id == "" {
			continue
		}
		// Engine 负载高时强杀可能已经完成，但删除尚未结束。独立超时重试，两只容器都要回收。
		for attempt := 0; attempt < 3; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			err := b.json(ctx, "DELETE", "/containers/"+id+"?force=1&v=1", nil, nil)
			cancel()
			if err == nil || backlogDockerStatus(err, 404) {
				break
			}
			if attempt == 2 {
				failure = unavailable
				break
			}
			time.Sleep(time.Second)
		}
	}
	return failure
}

// 不将数据库输出、SQL 正文或 Engine 错误落账。
func (b *migrationBox) exec(id string, args ...string) (string, error) {
	var res struct{ ID string }
	if b.json(b.ctx, "POST", "/containers/"+id+"/exec", map[string]any{"Cmd": args, "AttachStdout": true, "AttachStderr": true, "Tty": true}, &res) != nil {
		return "", unavailable
	}
	r, err := b.request(b.ctx, "POST", "/exec/"+res.ID+"/start", "application/json", strings.NewReader(`{"Detach":false,"Tty":true}`))
	if err != nil {
		return "", unavailable
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil || len(raw) >= 4<<20 {
		return "", unavailable
	}
	var state struct {
		ExitCode int
		Running  bool
	}
	if b.json(b.ctx, "GET", "/exec/"+res.ID+"/json", nil, &state) != nil || state.Running {
		return "", unavailable
	}
	output := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", ""))
	if state.ExitCode != 0 {
		return output, sqlFailed
	}
	return output, nil
}

func (b *migrationBox) query(db, sql string) (string, error) {
	if b.pg {
		return b.exec(b.db, "psql", "-XAtq", "-h", "127.0.0.1", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-P", "pager=off", "-F", "|", "-c", sql)
	}
	return b.exec(b.db, "mysql", "--batch", "--skip-column-names", "--raw", "-h127.0.0.1", "-uroot", db, "-e", sql)
}

func (b *migrationBox) setup() (string, error) {
	img, tmp, admin, env := os.Getenv("I3_VERIFY_MYSQL_IMAGE"), "/var/lib/mysql", "mysql", []string{"MYSQL_ALLOW_EMPTY_PASSWORD=yes", "MYSQL_ROOT_HOST=%"}
	if img == "" {
		img = "mysql:8.0"
	}
	if b.pg {
		img = os.Getenv("I3_VERIFY_PG_IMAGE")
		if img == "" {
			img = "postgres:16-alpine"
		}
		tmp = "/var/lib/postgresql/data"
		admin = "postgres"
		env = []string{"POSTGRES_HOST_AUTH_METHOD=trust", "PGDATA=" + tmp}
	}
	var err error
	b.db, err = b.start(img, "none", env, tmp)
	if err != nil {
		return "", err
	}
	for i := 0; i < 120; i++ {
		version, e := b.query(admin, "SELECT version()")
		if e == nil {
			if b.pg && !regexp.MustCompile(`^PostgreSQL (1[6-9]|[2-9][0-9])\.`).MatchString(version) || !b.pg && !strings.HasPrefix(version, "8.") {
				return "", unavailable
			}
			for _, name := range []string{"verify_empty", "verify_baseline"} {
				if _, e = b.query(admin, "CREATE DATABASE "+name); e != nil {
					return "", unavailable
				}
			}
			b.cli, e = b.start("flyway/flyway:11-alpine", "container:"+b.db, nil, "")
			return version, e
		}
		select {
		case <-b.ctx.Done():
			return "", unavailable
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", unavailable
}

func (b *migrationBox) upload(folder string, files scripts) error {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: folder + "/" + path.Base(name), Mode: 0644, Size: int64(len(body))}); err != nil {
			return unavailable
		}
		if _, err := io.WriteString(w, body); err != nil {
			return unavailable
		}
	}
	if w.Close() != nil {
		return unavailable
	}
	res, err := b.request(b.ctx, "PUT", "/containers/"+b.cli+"/archive?path=/tmp", "application/x-tar", &buf)
	if err != nil {
		return unavailable
	}
	res.Body.Close()
	return nil
}

func (b *migrationBox) migrate(check *store.MigrationDBCheck, folder string, files scripts, repeat bool) error {
	db := check.Database
	url, user := "jdbc:mysql://127.0.0.1:3306/"+db+"?allowPublicKeyRetrieval=true&useSSL=false", "root"
	if b.pg {
		url, user = "jdbc:postgresql://127.0.0.1:5432/"+db, "postgres"
	}
	out, err := b.exec(b.cli, "flyway", "-url="+url, "-user="+user, "-password=", "-locations=filesystem:/tmp/"+folder, "-outputType=json", "migrate")
	var reply struct {
		MigrationsExecuted *int
		Error              *struct{ ErrorCode string }
	}
	if json.Unmarshal([]byte(out), &reply) != nil {
		return unavailable
	}
	if err != nil {
		if reply.Error == nil {
			return unavailable
		}
		return errors.New("Flyway 迁移失败")
	}
	before := len(check.History)
	if reply.MigrationsExecuted == nil || *reply.MigrationsExecuted != len(files)-before {
		return errors.New("Flyway 应用数量不符")
	}
	rows, err := b.query(db, "SELECT version,checksum,success FROM flyway_schema_history ORDER BY installed_rank")
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	for n := range files {
		expected[migrationName.FindStringSubmatch(path.Base(n))[1]] = true
	}
	var hist []store.MigrationHistory
	for _, line := range strings.Split(rows, "\n") {
		f := b.fields(line)
		if len(f) != 3 || !expected[f[0]] || f[2] != "t" && f[2] != "1" {
			return errors.New("迁移历史不完整")
		}
		delete(expected, f[0])
		sum, e := strconv.ParseInt(f[1], 10, 64)
		if e != nil {
			return sqlFailed
		}
		hist = append(hist, store.MigrationHistory{Version: "V" + f[0], Checksum: sum, Success: true})
	}
	if len(expected) > 0 || len(hist) < before || !slices.Equal(check.History, hist[:before]) {
		return errors.New("历史校验和不一致")
	}
	if !repeat {
		check.AppliedVersions = nil
		for _, h := range hist[before:] {
			check.AppliedVersions = append(check.AppliedVersions, h.Version)
		}
	}
	check.History = hist
	return nil
}

func (b *migrationBox) fields(line string) []string {
	if b.pg {
		return strings.Split(line, "|")
	}
	return strings.Split(line, "\t")
}

type migrationTable struct {
	name, quoted          string
	columns, values, keys []string
}

var rowHash = regexp.MustCompile(`^([0-9a-f]{64}:)?[0-9a-f]{64}$`)
var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func (b *migrationBox) tables(db string) ([]migrationTable, error) {
	schema, quote, generated := "DATABASE()", "`", "c.extra LIKE '%GENERATED%' AND c.extra NOT LIKE '%DEFAULT_GENERATED%'"
	if b.pg {
		schema, quote, generated = "'public'", "\"", "c.is_generated='ALWAYS' OR c.is_identity='YES'"
	}
	sql := "SELECT c.table_name,c.column_name,c.data_type, CASE WHEN " + generated + ` THEN 1 ELSE 0 END,
 CASE WHEN EXISTS (
 SELECT 1 FROM information_schema.table_constraints k
 JOIN information_schema.key_column_usage u
 ON k.constraint_schema=u.constraint_schema AND k.table_name=u.table_name AND k.constraint_name=u.constraint_name
 WHERE k.constraint_type='PRIMARY KEY' AND k.table_schema=c.table_schema AND k.table_name=c.table_name AND u.column_name=c.column_name
 ) THEN 1 ELSE 0 END FROM information_schema.columns` + " c JOIN information_schema.tables t ON t.table_schema=c.table_schema AND t.table_name=c.table_name WHERE t.table_type='BASE TABLE' AND c.table_schema=" + schema + " AND c.table_name<>'flyway_schema_history' ORDER BY c.table_name,c.ordinal_position"
	raw, err := b.query(db, sql)
	if err != nil || raw == "" {
		return nil, err
	}
	var tables []migrationTable
	for _, line := range strings.Split(raw, "\n") {
		f := b.fields(line)
		if len(f) != 5 || !identifier.MatchString(f[0]) || !identifier.MatchString(f[1]) {
			return nil, sqlFailed
		}
		if len(tables) == 0 || tables[len(tables)-1].name != f[0] {
			tables = append(tables, migrationTable{name: f[0], quoted: quote + f[0] + quote})
		}
		t := &tables[len(tables)-1]
		t.columns = append(t.columns, quote+f[1]+quote)
		if f[4] == "1" {
			t.keys = append(t.keys, quote+f[1]+quote)
		}
		val := "'1'"
		switch f[2] {
		case "uuid":
			val = "'00000000-0000-4000-8000-000000000001'"
		case "date", "timestamp", "datetime", "timestamp without time zone", "timestamp with time zone":
			val = "'2020-01-01'"
		case "time", "time without time zone":
			val = "'12:00:00'"
		case "boolean":
			val = "true"
		case "json", "jsonb":
			val = "'{}'"
		}
		if f[3] == "1" {
			val = "DEFAULT"
		}
		t.values = append(t.values, val)
	}
	return tables, nil
}

func (b *migrationBox) rowDigest(columns []string) string {
	if b.pg {
		return "encode(sha256(convert_to(row_to_json(row(" + strings.Join(columns, ",") + "))::text,'UTF8')),'hex')"
	}
	// V4 的登录名和范围键为 VARBINARY，先转十六进制，避免 JSON 编码破坏二进制值。
	var encoded []string
	for _, column := range columns {
		encoded = append(encoded, "HEX(CAST("+column+" AS BINARY))")
	}
	return "SHA2(JSON_ARRAY(" + strings.Join(encoded, ",") + "),256)"
}

// 只对旧列（含主键）计算摘要，增量增加列不改变历史行指纹。
func (b *migrationBox) snapshot(db string, tables []migrationTable) ([]string, error) {
	var hashes []string
	for _, t := range tables {
		expr := b.rowDigest(t.columns)
		if len(t.keys) > 0 {
			expr = "concat(" + b.rowDigest(t.keys) + ",':'," + expr + ")"
		}
		rows, err := b.query(db, "SELECT "+expr+" FROM "+t.quoted)
		if err != nil {
			return nil, err
		}
		if rows != "" {
			for _, hash := range strings.Split(rows, "\n") {
				if !rowHash.MatchString(hash) {
					return nil, sqlFailed
				}
				hashes = append(hashes, t.name+":"+hash)
			}
		}
	}
	slices.Sort(hashes)
	return hashes, nil
}

func (b *migrationBox) empty(r *store.MigrationVerifyResult, req MigrationRequest, cur scripts) error {
	db := r.EmptyDB.Database
	if err := b.migrate(&r.EmptyDB, "current", cur, false); err != nil {
		return err
	}
	tables, err := b.tables(db)
	if err != nil {
		return err
	}
	seed := &r.SeedIsolation
	for _, t := range tables {
		// 参考表仍检查联调账号。仅显式声明的表免除零行要求。
		ref := slices.Contains(strings.Fields(req.Files["database/reference/tables.txt"]), t.name)
		_, declared := req.Files["database/reference/"+t.name+".sql"]
		sql := "SELECT count(*) FROM " + t.quoted
		if ref || declared {
			if b.pg {
				sql += " x WHERE row_to_json(x)::text ~* '(pbc_seed|demo_user|case[0-9]+)'"
			} else {
				sql += " WHERE LOWER(CAST(JSON_ARRAY(" + strings.Join(t.columns, ",") + ") AS CHAR)) REGEXP 'pbc_seed|demo_user|case[0-9]+'"
			}
		} else {
			seed.CheckedTables++
		}
		count, e := b.query(db, sql)
		if e != nil {
			return e
		}
		if count != "0" {
			seed.LeakedTables = append(seed.LeakedTables, t.name)
		}
	}
	if len(seed.LeakedTables) > 0 {
		return errors.New("正式库存在业务数据或联调账号")
	}
	seed.Passed = true
	if !b.pg {
		return nil
	}
	pg := &store.PGConstraintCheck{}
	r.PGConstraints = pg
	extensions, e := b.query(db, "SELECT extname FROM pg_extension ORDER BY extname")
	if e != nil {
		return e
	}
	pg.Extensions = strings.Fields(extensions)
	var ddl strings.Builder
	for _, sql := range cur {
		ddl.WriteString(comments.ReplaceAllString(sql, " "))
		ddl.WriteString("\n")
	}
	if strings.Contains(strings.ToLower(ddl.String()), "btree_gist") && !slices.Contains(pg.Extensions, "btree_gist") {
		return errors.New("缺少 btree_gist")
	}
	for _, c := range []struct {
		q, pattern string
		count      *int
	}{
		{"SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexdef LIKE 'CREATE UNIQUE INDEX%WHERE%'", `create\s+unique\s+index[^;]+\bwhere\b`, &pg.PartialIndexes},
		{"SELECT count(*) FROM pg_constraint WHERE connamespace='public'::regnamespace AND contype='x'", `\bexclude\s*(using|\()`, &pg.ExclusionCount},
		{"SELECT count(*) FROM pg_constraint WHERE connamespace='public'::regnamespace AND contype='c' AND convalidated", `\bcheck\s*\(`, &pg.CheckConstraints},
	} {
		raw, e := b.query(db, c.q)
		if e != nil {
			return e
		}
		*c.count, e = strconv.Atoi(raw)
		if e != nil || *c.count == 0 && regexp.MustCompile("(?i)"+c.pattern).MatchString(ddl.String()) {
			return errors.New("PostgreSQL 约束未生效")
		}
	}
	return nil
}

func (b *migrationBox) baseline(c *store.MigrationDBCheck, req MigrationRequest, old, cur scripts) error {
	if err := b.upload("previous", old); err != nil {
		return err
	}
	if err := b.migrate(c, "previous", old, false); err != nil {
		return err
	}
	tables, err := b.tables(c.Database)
	if err != nil {
		return err
	}
	tables = slices.DeleteFunc(tables, func(t migrationTable) bool {
		_, declared := req.Files["database/reference/"+t.name+".sql"]
		return declared || slices.Contains(strings.Fields(req.Files["database/reference/tables.txt"]), t.name)
	})
	fixture := req.Files["database/fixtures/upgrade_baseline.sql"]
	if fixture != "" {
		if _, err = b.query(c.Database, fixture); err != nil {
			return err
		}
	} else {
		inserted := false
		for _, t := range tables {
			_, e := b.query(c.Database, "INSERT INTO "+t.quoted+" ("+strings.Join(t.columns, ",")+") VALUES ("+strings.Join(t.values, ",")+")")
			if e == nil {
				inserted = true
				break
			}
		}
		if !inserted {
			return errors.New("无法生成哨兵，请提供 upgrade_baseline.sql")
		}
	}
	c.SentinelHashes, err = b.snapshot(c.Database, tables)
	if err != nil {
		return err
	}
	if len(c.SentinelHashes) == 0 {
		return errors.New("缺少存量哨兵")
	}
	if err = b.migrate(c, "current", cur, false); err != nil {
		return err
	}
	// 同一版本再次运行 Flyway，历史、成功数和内容必须保持不变。
	if err = b.migrate(c, "current", cur, true); err != nil {
		return err
	}
	after, e := b.snapshot(c.Database, tables)
	if e != nil {
		return e
	}
	for _, hash := range c.SentinelHashes {
		i, found := slices.BinarySearch(after, hash)
		if !found {
			return errors.New("存量行丢失或字段被修改")
		}
		after = after[i+1:]
		c.PreservedRows++
	}
	return nil
}

func VerifyMigration(ctx context.Context, req MigrationRequest) (r store.MigrationVerifyResult) {
	r = store.MigrationVerifyResult{Commit: req.Commit, By: req.By, Dialect: req.Dialect, Status: "unknown", EmptyDB: store.MigrationDBCheck{Database: "verify_empty", Status: "unknown"}, BaselineDB: store.MigrationDBCheck{Database: "verify_baseline", Status: "unknown", BaselineTag: req.BaselineTag, BaselineCommit: req.BaselineCommit}}
	if req.BaselineTag == "" {
		r.BaselineDB.Status = "initial_no_prior_tag"
	}
	check := &r.EmptyDB
	start := time.Now()
	var err error
	defer func() {
		r.At = time.Now().UTC().Format(time.RFC3339)
		check.DurationMS = time.Since(start).Milliseconds()
		if err != nil {
			check.Error = err.Error()
			if errors.Is(err, unavailable) {
				r.Status = "unknown"
			} else {
				r.Status = "failed"
			}
			check.Status = r.Status
		}
	}()
	if req.Dialect == "" || req.Dialect == "auto" {
		req.Dialect = MigrationDialect(req.Files)
		r.Dialect = req.Dialect
	}
	if req.Dialect != "postgres" && req.Dialect != "mysql" {
		err = errors.New("不支持的数据库方言")
		return
	}
	cur, err := collectScripts(req.Files, req.Dialect)
	if err != nil {
		return
	}
	var old scripts
	if req.BaselineTag != "" {
		old, err = collectScripts(req.Baseline, req.Dialect)
		if err == nil {
			err = checkHistory(old, cur)
		}
		if err != nil {
			check = &r.BaselineDB
			return
		}
	}
	if IsJavaVueFiles(req.Files) {
		if len(req.Jar) == 0 {
			err = fmt.Errorf("%w：缺少候选 JAR", unavailable)
			r.SeedIsolation.Detail = "缺少候选 JAR"
			return
		}
		dir, e := os.MkdirTemp("", "migration-check-")
		if e != nil {
			err = unavailable
			return
		}
		defer os.RemoveAll(dir)
		for name, body := range cur {
			if !path.IsAbs(name) && path.Clean(name) == name {
				full := path.Join(dir, name)
				if os.MkdirAll(path.Dir(full), 0700) != nil || os.WriteFile(full, []byte(body), 0600) != nil {
					err = unavailable
					return
				}
			} else {
				err = sqlFailed
				return
			}
		}
		jar := path.Join(dir, "candidate.jar")
		if os.WriteFile(jar, req.Jar, 0600) != nil {
			err = unavailable
			return
		}
		if _, e = verifyMigrationArtifact(ctx, dir, jar, req.Dialect); e != nil {
			err = errors.New("候选 JAR 迁移或资源隔离检查失败")
			return
		}
		r.SeedIsolation.ArtifactClean = true
	}
	engine, e := backlogDockerEngineFor()
	if e != nil {
		err = unavailable
		return
	}
	b := migrationBox{backlogEngine: engine, ctx: ctx, pg: req.Dialect == "postgres"}
	defer func() {
		if e := b.close(); e != nil && err == nil {
			err = e
		}
	}()
	r.EngineVersion, err = b.setup()
	if err != nil {
		return
	}
	if err = b.upload("current", cur); err != nil {
		return
	}
	if err = b.empty(&r, req, cur); err != nil {
		return
	}
	check.Status = "passed"
	check.DurationMS = time.Since(start).Milliseconds()
	if req.BaselineTag != "" {
		check = &r.BaselineDB
		start = time.Now()
		if err = b.baseline(check, req, old, cur); err != nil {
			return
		}
		check.Status = "passed"
	}
	r.Status = "passed"
	return
}
