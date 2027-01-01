package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type MigrationPreflightRunner struct {
	Runner CommandRunner
	Volume string
	Keep   int
}
type MigrationEvidence struct {
	Checked, Destructive []string
	Snapshots            map[string]string
}

var versionSQL = regexp.MustCompile(`^V([0-9]+)__[a-zA-Z0-9_]+\.sql$`)
var sqlComments = regexp.MustCompile(`(?s)/\*.*?\*/|--[^\n]*`)
var destructive = regexp.MustCompile(`(?i)\b(drop|truncate|rename|alter\s+type|alter\s+(column\s+)?[^;]+?\s+type|modify\s+column|change\s+column)\b`)

// 与生成器一致，common 使用裸文件名，专属目录保留 vendor 前缀。只把核过摘要的 SQL 交给 Flyway。
func lockedSQL(u JointUnit) (map[string]string, error) {
	var lock map[string]string
	raw, has := u.Files["database/migrations.lock.json"]
	bad := errors.New("迁移锁与 SQL 不一致")
	if has && (json.Unmarshal([]byte(raw), &lock) != nil || len(lock) == 0) {
		return nil, bad
	}
	vendor := "postgresql"
	if u.MySQL {
		vendor = "mysql"
	}
	sql := map[string]string{}
	versions := map[string]bool{}
	for path, body := range u.Files {
		if !strings.HasPrefix(path, "database/migrations/") || !strings.HasSuffix(path, ".sql") {
			continue
		}
		dir, file, _ := strings.Cut(strings.TrimPrefix(path, "database/migrations/"), "/")
		if dir != "common" && dir != vendor {
			return nil, bad
		}
		key := file
		if dir == vendor {
			key = dir + "/" + file
		}
		m := versionSQL.FindStringSubmatch(file)
		if m == nil || lock[key] != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
			return nil, bad
		}
		v := strings.TrimLeft(m[1], "0")
		if v == "" || versions[v] {
			return nil, bad
		}
		versions[v] = true
		sql[file] = body
	}
	if len(sql) != len(lock) {
		return nil, bad
	}
	return sql, nil
}
func digestFile(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil || n == 0 {
		return "", errors.New("快照为空或读取失败")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func (m MigrationPreflightRunner) snapshot(ctx context.Context, s JointDeploySpec, u JointUnit) (string, error) {
	if m.Volume == "" {
		return "", errors.New("未配置快照卷")
	}
	dir := filepath.Join(m.Volume, s.Name, u.ID)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	f, e := os.CreateTemp(dir, ".dump-")
	if e != nil {
		return "", e
	}
	f.Close()
	defer os.Remove(f.Name())
	if u.MySQL {
		_, e = run(ctx, m.Runner, "mysqldump", "--single-transaction", "--host="+s.Middleware.MySQLHost, "--result-file="+f.Name(), u.Schema)
	} else {
		_, e = run(ctx, m.Runner, "pg_dump", "--format=custom", "--schema="+u.Schema, "--host="+s.Middleware.PostgresHost, "--dbname=postgres", "--file="+f.Name())
	}
	if e != nil {
		return "", e
	}
	hash, e := digestFile(f.Name())
	if e != nil {
		return "", e
	}
	ref := s.Batch + "-" + hash
	if e = os.Rename(f.Name(), filepath.Join(dir, ref+".dump")); e != nil {
		return "", e
	}
	keep := m.Keep
	if keep <= 0 {
		keep = 5
	}
	paths, e := filepath.Glob(filepath.Join(dir, "*.dump"))
	if e != nil {
		return "", e
	}
	sort.Slice(paths, func(i, j int) bool {
		a, x := os.Stat(paths[i])
		b, y := os.Stat(paths[j])
		return x == nil && y == nil && a.ModTime().Before(b.ModTime())
	})
	for len(paths) > keep {
		if e = os.Remove(paths[0]); e != nil {
			return "", e
		}
		paths = paths[1:]
	}
	return ref, nil
}
func (m MigrationPreflightRunner) Restore(ctx context.Context, s JointDeploySpec, refs map[string]string) error {
	if e := s.Validate(); e != nil {
		return e
	}
	verified := 0
	for _, u := range s.Units {
		ref, ok := refs[u.ID]
		if !ok {
			continue
		}
		if !regexp.MustCompile(`^[A-Za-z0-9-]+-[0-9a-f]{64}$`).MatchString(ref) || m.Volume == "" {
			return errors.New("快照引用无效")
		}
		path := filepath.Join(m.Volume, s.Name, u.ID, ref+".dump")
		verified++
		hash, e := digestFile(path)
		if e != nil || ref != s.Batch+"-"+hash {
			return errors.New("快照缺失或摘要不符")
		}
	}
	if verified == 0 || verified != len(refs) {
		return errors.New("快照不属于当前批次")
	}
	for i := len(s.Units) - 1; i >= 0; i-- {
		u := s.Units[i]
		ref, ok := refs[u.ID]
		if !ok {
			continue
		}
		path := filepath.Join(m.Volume, s.Name, u.ID, ref+".dump")
		if u.MySQL {
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			_, e = m.Runner.Run(ctx, Command{Name: "mysql", Args: []string{"--host=" + s.Middleware.MySQLHost, u.Schema}, Stdin: f})
			f.Close()
			if e != nil {
				return errors.New("MySQL 快照恢复失败")
			}
		} else if _, e := run(ctx, m.Runner, "pg_restore", "--clean", "--if-exists", "--single-transaction", "--host="+s.Middleware.PostgresHost, "--dbname=postgres", path); e != nil {
			return e
		}
	}
	return nil
}
func (m MigrationPreflightRunner) Run(ctx context.Context, s JointDeploySpec, mode string, record func(MigrationEvidence) error) (MigrationEvidence, error) {
	ev := MigrationEvidence{Snapshots: map[string]string{}}
	if mode != "compose" && mode != "helm" {
		return ev, errors.New("未知迁移模式")
	}
	if e := s.Validate(); e != nil {
		return ev, e
	}
	// 先全量 validate，任何单元漂移均不得启动迁移。info 只扫描尚未执行的版本。
	for i := range s.Units {
		u := &s.Units[i]
		u.HasMigrations = false
		u.SQL = nil
		sql, e := lockedSQL(*u)
		if e != nil {
			return ev, e
		}
		if len(sql) == 0 {
			continue
		}
		dir := filepath.Join(s.Dir, u.ID)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return ev, e
		}
		for file, body := range sql {
			if e = os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); e != nil {
				return ev, e
			}
		}
		args := []string{"-url=" + u.Env["PBC_JDBC_URL"], "-schemas=" + u.Schema, "-locations=filesystem:" + dir, "-outputType=json"}
		if _, e = run(ctx, m.Runner, "flyway", append(args, "-ignoreMigrationPatterns=*:pending", "validate")...); e != nil {
			return ev, e
		}
		raw, e := run(ctx, m.Runner, "flyway", append(args, "info")...)
		var info struct {
			Migrations []struct{ State, Version string }
		}
		if e != nil || json.Unmarshal([]byte(raw), &info) != nil || len(info.Migrations) == 0 {
			return ev, errors.New("无法确认待迁移版本")
		}
		destructiveUnit := false
		for _, v := range info.Migrations {
			if strings.EqualFold(v.State, "Success") || strings.EqualFold(v.State, "Baseline") {
				continue
			}
			if !strings.EqualFold(v.State, "pending") {
				return ev, errors.New("Flyway 迁移状态异常")
			}
			found := false
			for file, body := range sql {
				if strings.TrimLeft(versionSQL.FindStringSubmatch(file)[1], "0") == strings.TrimLeft(v.Version, "0") {
					found = true
					u.HasMigrations = true
					destructiveUnit = destructiveUnit || destructive.MatchString(sqlComments.ReplaceAllString(body, " "))
				}
			}
			if !found {
				return ev, errors.New("待迁移版本未锁定")
			}
		}
		if destructiveUnit {
			ev.Destructive = append(ev.Destructive, u.ID)
		}
		if u.HasMigrations {
			u.SQL = sql
		}
		ev.Checked = append(ev.Checked, u.ID)
	}
	for _, u := range s.Units {
		if !u.HasMigrations {
			continue
		}
		ref, e := m.snapshot(ctx, s, u)
		if e != nil {
			return ev, e
		}
		ev.Snapshots[u.ID] = ref
		if e = record(ev); e != nil {
			return ev, e
		}
	}
	if len(ev.Snapshots) == 0 {
		return ev, nil
	}
	if mode == "helm" {
		_, e := (HelmJointDeployer{m.Runner}).upgrade(ctx, s, true)
		return ev, e
	}
	for _, u := range s.Units {
		if !u.HasMigrations {
			continue
		}
		_, e := run(ctx, m.Runner, "docker", "run", "--rm", "--network", s.Middleware.Network, "-v", filepath.Join(s.Dir, u.ID)+":/flyway/sql:ro", "-e", "FLYWAY_USER", "-e", "FLYWAY_PASSWORD", "flyway/flyway:10.22.0", "-url="+u.Env["PBC_JDBC_URL"], "-schemas="+u.Schema, "migrate")
		if e != nil {
			return ev, e
		}
	}
	return ev, nil
}
