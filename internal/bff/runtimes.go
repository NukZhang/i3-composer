package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRuntimeGoModCache  = "/app/toolchains/gomod"
	defaultRuntimeJavaM2      = "/app/toolchains/m2"
	defaultRuntimeNodeDir     = "/app/toolchains/node24"
	defaultRuntimeNodeDBDir   = "/app/toolchains/node-db"
	defaultRuntimeVueDir      = "/app/toolchains/vue3"
	runtimeProbeCmdTimeout    = 3 * time.Second
)

// runtimeDriverStatus 描述某语言运行时对单个数据存储驱动的真实就绪状态（#IL2143）。
type runtimeDriverStatus struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Package string `json:"package"`
	Ready   bool   `json:"ready"`
	Mode    string `json:"mode"`
	Version string `json:"version,omitempty"`
}

// runtimeLangStatus 描述单个语言工具链的真实探测结果。
type runtimeLangStatus struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Status      string                `json:"status"`      // enabled | partial | unavailable | planned
	StatusLabel string                `json:"statusLabel"` // 启用 | 部分就绪 | 未就绪 | 待补模板
	Enabled     bool                  `json:"enabled"`
	Version     string                `json:"version,omitempty"`
	Toolchain   map[string]string     `json:"toolchain,omitempty"`
	Drivers     []runtimeDriverStatus `json:"drivers,omitempty"`
	Notes       string                `json:"notes,omitempty"`
}

// runtimeDataStoreStatus 描述本机 Dapr 接线与 SIT 目标存储配置状态（不回传密钥或私密地址）。
type runtimeDataStoreStatus struct {
	DaprChecked      bool     `json:"daprChecked"`
	DaprHTTPReady    bool     `json:"daprHttpReady"`
	DaprDetail       string   `json:"daprDetail,omitempty"`
	SSHSITConfigured bool     `json:"sshSitConfigured"`
	SSHSITDataStore  string   `json:"sshSitDataStore,omitempty"`
	SupportedStores  []string `json:"supportedStores"`
}

type configRuntimesResponse struct {
	ProbedAt  string                 `json:"probedAt"`
	Languages []runtimeLangStatus    `json:"languages"`
	DataStore runtimeDataStoreStatus `json:"dataStore"`
}

// runtimeProbeDeps 把命令执行与文件系统探测抽象为依赖，便于单测确定性覆盖各类容器与宿主机状态。
type runtimeProbeDeps struct {
	getenv   func(string) string
	runCmd   func(ctx context.Context, name string, args ...string) (string, error)
	readFile func(string) ([]byte, error)
	readDir  func(string) ([]os.DirEntry, error)
	stat     func(string) (os.FileInfo, error)
}

func defaultRuntimeProbeDeps() runtimeProbeDeps {
	return runtimeProbeDeps{
		getenv: os.Getenv,
		runCmd: func(ctx context.Context, name string, args ...string) (string, error) {
			cctx, cancel := context.WithTimeout(ctx, runtimeProbeCmdTimeout)
			defer cancel()
			out, err := exec.CommandContext(cctx, name, args...).CombinedOutput()
			return string(out), err
		},
		readFile: os.ReadFile,
		readDir:  os.ReadDir,
		stat:     os.Stat,
	}
}

// configRuntimes 是只读探针接口：实时探测容器/宿主机内 Go、Java/Maven、Node/TypeScript/Vue3
// 工具链版本、离线数据库驱动缓存以及 Dapr/SIT 存储配置，拒绝静态硬编码（#IL2143）。
func (s *Server) configRuntimes(w http.ResponseWriter, r *http.Request, _ reqCtx) error {
	resp := s.probeConfigRuntimes(r.Context(), defaultRuntimeProbeDeps())
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) probeConfigRuntimes(ctx context.Context, deps runtimeProbeDeps) configRuntimesResponse {
	langs := []runtimeLangStatus{
		probeGoRuntime(ctx, deps),
		probeJavaRuntime(ctx, deps),
		probeTypeScriptRuntime(ctx, deps),
		{
			ID:          "python",
			Name:        "Python",
			Status:      "planned",
			StatusLabel: "待补模板",
			Enabled:     false,
			Notes:       "尚未提供离线工具链与交付模板，当前不参与自动构建发布",
		},
	}

	daprInfo := s.checkDapr(ctx)
	daprChecked, _ := daprInfo["checked"].(bool)
	daprOK, _ := daprInfo["ok"].(bool)
	daprDetail, _ := daprInfo["detail"].(string)

	// 这一项问的是「SIT 这一档有没有远端目标」，所以只看 SIT 那一张；
	// 别的环境配了远端不代表 SIT 配了（#IL2RJ0）。
	sitConfigured := s.sshTarget("SIT") != nil || strings.TrimSpace(deps.getenv("I3_SSH_SIT_HOST")) != ""
	sitDataStore := strings.ToLower(strings.TrimSpace(deps.getenv("I3_SSH_SIT_DATA_STORE")))

	return configRuntimesResponse{
		ProbedAt:  time.Now().UTC().Format(time.RFC3339),
		Languages: langs,
		DataStore: runtimeDataStoreStatus{
			DaprChecked:      daprChecked,
			DaprHTTPReady:    daprChecked && daprOK,
			DaprDetail:       daprDetail,
			SSHSITConfigured: sitConfigured,
			SSHSITDataStore:  sitDataStore,
			SupportedStores:  []string{"mysql", "redis", "postgres", "sqlite"},
		},
	}
}

func resolveToolchainDir(deps runtimeProbeDeps, envKey, fallback string) string {
	if v := strings.TrimSpace(deps.getenv(envKey)); v != "" {
		if isExistingDir(deps, v) {
			return v
		}
		return ""
	}
	if isExistingDir(deps, fallback) {
		return fallback
	}
	return ""
}

func isExistingDir(deps runtimeProbeDeps, p string) bool {
	if p == "" {
		return false
	}
	info, err := deps.stat(p)
	return err == nil && info.IsDir()
}

func probeGoRuntime(ctx context.Context, deps runtimeProbeDeps) runtimeLangStatus {
	st := runtimeLangStatus{
		ID:          "go",
		Name:        "Go",
		Status:      "unavailable",
		StatusLabel: "未就绪",
		Toolchain:   map[string]string{},
	}
	if out, err := deps.runCmd(ctx, "go", "version"); err == nil {
		if ver := parseGoVersion(out); ver != "" {
			st.Version = ver
			st.Toolchain["go"] = ver
			st.Enabled = true
			st.Status = "enabled"
			st.StatusLabel = "启用"
		}
	}

	modCache := resolveToolchainDir(deps, "I3_GO_MODCACHE", defaultRuntimeGoModCache)
	if modCache != "" {
		st.Toolchain["gomod"] = modCache
	}

	type goDriverSpec struct {
		id, label, modPath string
	}
	specs := []goDriverSpec{
		{id: "mysql", label: "MySQL", modPath: "github.com/go-sql-driver/mysql"},
		{id: "redis", label: "Redis", modPath: "github.com/redis/go-redis/v9"},
		{id: "postgres", label: "PostgreSQL", modPath: "github.com/jackc/pgx/v5"},
		{id: "sqlite", label: "SQLite", modPath: "modernc.org/sqlite"},
	}
	readyCount := 0
	for _, sp := range specs {
		ver, ok := probeGoCachedModule(deps, modCache, sp.modPath)
		mode := "missing"
		if ok {
			mode = "offline-cache"
			readyCount++
		}
		st.Drivers = append(st.Drivers, runtimeDriverStatus{
			ID:      sp.id,
			Label:   sp.label,
			Package: sp.modPath,
			Ready:   ok,
			Mode:    mode,
			Version: ver,
		})
	}

	switch {
	case !st.Enabled:
		st.Notes = "未探测到 go 命令"
	case readyCount == len(specs):
		st.Notes = "离线驱动缓存齐全（CGO_ENABLED=0），支持静态构建与跨架构交叉编译"
	case readyCount > 0:
		st.Notes = "Go 工具链可用，部分离线数据库驱动已缓存"
	default:
		st.Notes = "Go 工具链可用（当前未挂载离线驱动缓存，仅标准库离线可用）"
	}
	return st
}

// probeGoCachedModule 检查 GOMODCACHE 中是否存在指定模块，优先读取 cache/download/<mod>/@v，
// 兼容仅存在解包目录 <mod>@<version> 的缓存布局。
func probeGoCachedModule(deps runtimeProbeDeps, modCache, modPath string) (string, bool) {
	if modCache == "" {
		return "", false
	}
	vDir := filepath.Join(modCache, "cache", "download", filepath.FromSlash(modPath), "@v")
	if entries, err := deps.readDir(vDir); err == nil {
		var versions []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasSuffix(name, ".mod") {
				versions = append(versions, strings.TrimSuffix(name, ".mod"))
			}
		}
		if len(versions) > 0 {
			sort.Strings(versions)
			return versions[len(versions)-1], true
		}
	}
	parent := filepath.Join(modCache, filepath.FromSlash(filepath.Dir(modPath)))
	prefix := filepath.Base(modPath) + "@"
	if entries, err := deps.readDir(parent); err == nil {
		var versions []string
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
				versions = append(versions, strings.TrimPrefix(e.Name(), prefix))
			}
		}
		if len(versions) > 0 {
			sort.Strings(versions)
			return versions[len(versions)-1], true
		}
	}
	return "", false
}

func probeJavaRuntime(ctx context.Context, deps runtimeProbeDeps) runtimeLangStatus {
	st := runtimeLangStatus{
		ID:          "java",
		Name:        "Java",
		Status:      "unavailable",
		StatusLabel: "未就绪",
		Toolchain:   map[string]string{},
	}
	var javaVer, mvnVer string
	if out, err := deps.runCmd(ctx, "java", "-version"); err == nil {
		javaVer = parseJavaVersion(out)
		if javaVer != "" {
			st.Toolchain["jdk"] = javaVer
		}
	}
	if out, err := deps.runCmd(ctx, "mvn", "--version"); err == nil {
		mvnVer = parseMavenVersion(out)
		if mvnVer != "" {
			st.Toolchain["maven"] = mvnVer
		}
	}

	m2Dir := resolveToolchainDir(deps, "I3_JAVA_M2", defaultRuntimeJavaM2)
	if m2Dir != "" {
		st.Toolchain["m2"] = m2Dir
	}

	switch {
	case javaVer != "" && mvnVer != "":
		st.Enabled = true
		st.Status = "enabled"
		st.StatusLabel = "启用"
		st.Version = "JDK " + javaVer + " / Maven " + mvnVer
	case javaVer != "" || mvnVer != "":
		st.Status = "partial"
		st.StatusLabel = "部分就绪"
		if javaVer != "" {
			st.Version = "JDK " + javaVer
		} else {
			st.Version = "Maven " + mvnVer
		}
	}

	type mavenDriverSpec struct {
		id, label, coord, relPath string
	}
	specs := []mavenDriverSpec{
		{id: "mysql", label: "MySQL", coord: "com.mysql:mysql-connector-j", relPath: "com/mysql/mysql-connector-j"},
		{id: "redis", label: "Redis", coord: "org.springframework.boot:spring-boot-starter-data-redis", relPath: "org/springframework/boot/spring-boot-starter-data-redis"},
		{id: "postgres", label: "PostgreSQL", coord: "org.postgresql:postgresql", relPath: "org/postgresql/postgresql"},
		{id: "sqlite", label: "SQLite", coord: "org.xerial:sqlite-jdbc", relPath: "org/xerial/sqlite-jdbc"},
		{id: "h2", label: "H2", coord: "com.h2database:h2", relPath: "com/h2database/h2"},
	}
	readyDB := 0
	for _, sp := range specs {
		ver, ok := probeMavenArtifact(deps, m2Dir, sp.relPath)
		mode := "missing"
		if ok {
			mode = "offline-cache"
			if sp.id != "h2" {
				readyDB++
			}
		}
		st.Drivers = append(st.Drivers, runtimeDriverStatus{
			ID:      sp.id,
			Label:   sp.label,
			Package: sp.coord,
			Ready:   ok,
			Mode:    mode,
			Version: ver,
		})
	}

	hasSpringBoot := isExistingDir(deps, filepath.Join(m2Dir, "org", "springframework", "boot"))
	switch {
	case !st.Enabled && st.Status == "unavailable":
		st.Notes = "未探测到 JDK 与 Maven"
	case !st.Enabled:
		st.Notes = "JDK 或 Maven 缺失，暂无法离线构建 Spring Boot 工程"
	case hasSpringBoot && readyDB == 4:
		st.Notes = "Spring Boot 3 + Maven 离线仓库与四类存储驱动齐全（含 H2 内存单测）"
	case m2Dir != "":
		st.Notes = "JDK 与 Maven 可用，部分离线存储驱动待预热"
	default:
		st.Notes = "JDK 与 Maven 可用（当前未挂载离线 m2 仓库）"
	}
	return st
}

func probeMavenArtifact(deps runtimeProbeDeps, m2Dir, relPath string) (string, bool) {
	if m2Dir == "" {
		return "", false
	}
	dir := filepath.Join(m2Dir, filepath.FromSlash(relPath))
	entries, err := deps.readDir(dir)
	if err != nil {
		return "", false
	}
	var versions []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			versions = append(versions, e.Name())
		}
	}
	if len(versions) == 0 {
		return "", false
	}
	sort.Strings(versions)
	return versions[len(versions)-1], true
}

func probeTypeScriptRuntime(ctx context.Context, deps runtimeProbeDeps) runtimeLangStatus {
	st := runtimeLangStatus{
		ID:          "typescript",
		Name:        "TypeScript",
		Status:      "unavailable",
		StatusLabel: "未就绪",
		Toolchain:   map[string]string{},
	}
	var nodeVer string
	if out, err := deps.runCmd(ctx, "node", "--version"); err == nil {
		nodeVer = strings.TrimSpace(out)
		if nodeVer != "" {
			st.Toolchain["node"] = nodeVer
		}
	}

	nodeDir := resolveToolchainDir(deps, "I3_NODE_TOOLCHAIN", defaultRuntimeNodeDir)
	vueDir := resolveToolchainDir(deps, "I3_VUE_TOOLCHAIN", defaultRuntimeVueDir)
	nodeDBDir := resolveToolchainDir(deps, "I3_NODE_DB_TOOLCHAIN", defaultRuntimeNodeDBDir)

	var tscVer string
	if nodeDir != "" {
		st.Toolchain["nodeToolchain"] = nodeDir
		tscVer = readNPMVersion(deps, filepath.Join(nodeDir, "node_modules", "typescript", "package.json"))
		if typesVer := readNPMVersion(deps, filepath.Join(nodeDir, "node_modules", "@types", "node", "package.json")); typesVer != "" {
			st.Toolchain["typesNode"] = typesVer
		}
	}
	if tscVer == "" {
		if out, err := deps.runCmd(ctx, "tsc", "--version"); err == nil {
			tscVer = parseTSCVersion(out)
		}
	}
	if tscVer != "" {
		st.Toolchain["tsc"] = tscVer
	}

	if vueDir != "" {
		if vueVer := readNPMVersion(deps, filepath.Join(vueDir, "node_modules", "vue", "package.json")); vueVer != "" {
			st.Toolchain["vue"] = vueVer
		}
		if viteVer := readNPMVersion(deps, filepath.Join(vueDir, "node_modules", "vite", "package.json")); viteVer != "" {
			st.Toolchain["vite"] = viteVer
		}
	}
	if nodeDBDir != "" {
		st.Toolchain["nodeDbToolchain"] = nodeDBDir
	}

	switch {
	case nodeVer != "" && tscVer != "":
		st.Enabled = true
		st.Status = "enabled"
		st.StatusLabel = "启用"
		st.Version = "Node " + nodeVer + " / tsc " + tscVer
	case nodeVer != "":
		st.Status = "partial"
		st.StatusLabel = "部分就绪"
		st.Version = "Node " + nodeVer
	}

	type npmDriverSpec struct {
		id, label, pkg string
	}
	npmDrivers := []npmDriverSpec{
		{id: "mysql", label: "MySQL", pkg: "mysql2"},
		{id: "redis", label: "Redis", pkg: "ioredis"},
		{id: "postgres", label: "PostgreSQL", pkg: "pg"},
	}
	readyCount := 0
	for _, sp := range npmDrivers {
		var ver string
		if nodeDBDir != "" {
			ver = readNPMVersion(deps, filepath.Join(nodeDBDir, "node_modules", sp.pkg, "package.json"))
		}
		ok := ver != ""
		mode := "missing"
		if ok {
			mode = "offline-cache"
			readyCount++
		}
		st.Drivers = append(st.Drivers, runtimeDriverStatus{
			ID:      sp.id,
			Label:   sp.label,
			Package: sp.pkg,
			Ready:   ok,
			Mode:    mode,
			Version: ver,
		})
	}
	// Node 22.5+ / Node 24 原生内置 node:sqlite 与 fetch，不额外占用第三方锁文件。
	sqliteBuiltin := parseNodeMajorVersion(nodeVer) >= 22
	sqliteMode := "missing"
	sqliteVer := ""
	if sqliteBuiltin {
		sqliteMode = "builtin"
		sqliteVer = nodeVer
		readyCount++
	}
	st.Drivers = append(st.Drivers, runtimeDriverStatus{
		ID:      "sqlite",
		Label:   "SQLite",
		Package: "node:sqlite",
		Ready:   sqliteBuiltin,
		Mode:    sqliteMode,
		Version: sqliteVer,
	})

	switch {
	case !st.Enabled && st.Status == "unavailable":
		st.Notes = "未探测到 Node.js 与 TypeScript 工具链"
	case !st.Enabled:
		st.Notes = "Node.js 可用，但未探测到 TypeScript 编译器（tsc）"
	case readyCount == 4:
		st.Notes = "Node 24 + tsc + Vue 3/Vite 与四类离线存储驱动齐全（SQLite 走内置 node:sqlite）"
	default:
		st.Notes = "Node + tsc 可用，部分离线数据库驱动未挂载"
	}
	return st
}

func readNPMVersion(deps runtimeProbeDeps, pkgJSONPath string) string {
	raw, err := deps.readFile(pkgJSONPath)
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

func parseGoVersion(out string) string {
	fields := strings.Fields(out)
	if len(fields) >= 3 && strings.HasPrefix(fields[2], "go") {
		return fields[2]
	}
	return ""
}

var (
	javaVersionRe  = regexp.MustCompile(`version "([^"]+)"`)
	mavenVersionRe = regexp.MustCompile(`Apache Maven\s+([0-9][^\s]*)`)
	tscVersionRe   = regexp.MustCompile(`Version\s+([0-9][^\s]*)`)
)

func parseJavaVersion(out string) string {
	if m := javaVersionRe.FindStringSubmatch(out); len(m) == 2 {
		return m[1]
	}
	return ""
}

func parseMavenVersion(out string) string {
	if m := mavenVersionRe.FindStringSubmatch(out); len(m) == 2 {
		return m[1]
	}
	return ""
}

func parseTSCVersion(out string) string {
	if m := tscVersionRe.FindStringSubmatch(out); len(m) == 2 {
		return m[1]
	}
	return ""
}

func parseNodeMajorVersion(v string) int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	major, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}
	return n
}
