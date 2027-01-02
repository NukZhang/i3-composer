package pipeline

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 本文件实现 AD 架构声明为 Vue 3 + Java Spring Boot 3 时的真实离线测试、构建与进程部署（#IL1PPO）。
// 所有测试条数来自 Surefire XML 真实报告，所有 digest 来自 Spring Boot 可执行 JAR 真实字节。

func javaM2Dir() string {
	if v := strings.TrimSpace(os.Getenv("I3_JAVA_M2")); v != "" {
		return v
	}
	return "/app/toolchains/m2"
}

func vueToolchainDir() string {
	if v := strings.TrimSpace(os.Getenv("I3_VUE_TOOLCHAIN")); v != "" {
		return v
	}
	return "/app/toolchains/vue3"
}

// JavaVueToolchainMissing 返回当前运行环境缺失的 Java Spring Boot / Vue 3 离线工具链项。
// 空切片表示已完整就绪；非空时调用方必须显式报错，不得静默降级为 Go 脚手架覆盖已有代码。
func JavaVueToolchainMissing() []string {
	var missing []string
	if _, err := exec.LookPath("java"); err != nil {
		missing = append(missing, "JDK 21 (java)")
	}
	if _, err := exec.LookPath("mvn"); err != nil {
		missing = append(missing, "Maven (mvn)")
	}
	if info, err := os.Stat(filepath.Join(javaM2Dir(), "org", "springframework", "boot")); err != nil || !info.IsDir() {
		missing = append(missing, "Maven 离线仓库 ("+javaM2Dir()+")")
	}
	if _, err := os.Stat(filepath.Join(vueToolchainDir(), "node_modules", "vite", "package.json")); err != nil {
		missing = append(missing, "Vue 3 / Vite 离线工具链 ("+vueToolchainDir()+")")
	}
	return missing
}

// JavaVueToolchainReady 检查当前运行容器是否已就绪 JDK 21 + Maven 离线仓库 + Vue 3 / Vite 工具链。
func JavaVueToolchainReady() bool {
	return len(JavaVueToolchainMissing()) == 0
}

// IsJavaVueFiles 判断代码树是否为 Java Spring Boot（可选含 Vue 3 前端）工程。
// 优先支持标准双目录 backend/pom.xml，同时兼容手工导入的根目录 pom.xml 单体工程。
func IsJavaVueFiles(files map[string]string) bool {
	return strings.TrimSpace(files["backend/pom.xml"]) != "" || strings.TrimSpace(files["pom.xml"]) != ""
}

func javaBackendDir(rootDir string, files map[string]string) string {
	if strings.TrimSpace(files["backend/pom.xml"]) != "" {
		return filepath.Join(rootDir, "backend")
	}
	return rootDir
}

func isZipMagic(data []byte) bool {
	return len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 0x03 && data[3] == 0x04
}

func (p *Pipeline) buildVueFrontend(ctx context.Context, rootDir string) (string, error) {
	frontDir := filepath.Join(rootDir, "frontend")
	if _, err := os.Stat(filepath.Join(frontDir, "package.json")); err != nil {
		return "", nil
	}
	tcDir, err := filepath.Abs(vueToolchainDir())
	if err != nil {
		return "", err
	}
	viteBin := filepath.Join(tcDir, "node_modules", "vite", "bin", "vite.js")
	if _, err := os.Stat(viteBin); err != nil {
		return "", fmt.Errorf("未找到 Vue 3 / Vite 离线工具链（%s）：%w", viteBin, err)
	}
	linkPath := filepath.Join(frontDir, "node_modules")
	_ = os.Remove(linkPath)
	tmp, err := os.MkdirTemp("", "vue-deps-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	packages, err := p.overlay(ctx, "npm", filepath.Join(frontDir, "package.json"), tmp)
	if err != nil {
		return "", err
	}
	if err := attachModules(ctx, filepath.Join(tcDir, "node_modules"), linkPath, tmp, packages); err != nil {
		return "", fmt.Errorf("挂载 Vue 3 node_modules 失败：%w", err)
	}
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		return "", fmt.Errorf("未找到 node 运行时：%w", err)
	}
	cmd := exec.CommandContext(ctx, nodeBin, viteBin, "build")
	cmd.Dir = frontDir
	cmd.Env = append(nodeEnv(), "HOME=/tmp", "npm_config_offline=true")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("Vue 3 前端构建失败（vite build）：%s", trimTail(out.String(), 2000))
	}
	return filepath.Join(frontDir, "dist"), nil
}

func copyDirRecursive(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

// Flyway 失败和 Surefire 诊断可能携带连接参数，先脱敏再截断或落账。
func javaDiagnostics(output string) string {
	for _, key := range []string{"PBC_PG_TEST_JDBC_URL", "PBC_JDBC_URL", "DM_JDBC_URL", "SPRING_DATASOURCE_URL", "DM_PASSWORD"} {
		if value := os.Getenv(key); value != "" {
			output = strings.ReplaceAll(output, value, "[REDACTED]")
		}
	}
	return logsafe.Text(output)
}

func (p *Pipeline) runMaven(ctx context.Context, backendDir string, args ...string) (string, error) {
	mvnBin, err := exec.LookPath("mvn")
	if err != nil {
		return "", fmt.Errorf("容器未安装 Maven：%w", err)
	}
	m2 := javaM2Dir()
	tmp, err := os.MkdirTemp("", "m2-deps-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	paths, err := p.overlay(ctx, "maven", filepath.Join(backendDir, "pom.xml"), tmp)
	if err != nil {
		return "", err
	}
	if len(paths) > 0 {
		if err := os.CopyFS(tmp, os.DirFS(m2)); err != nil {
			return "", fmt.Errorf("合并 Maven 离线仓库失败：%w", err)
		}
		m2 = tmp
	}
	fullArgs := append([]string{"-o", "-B", "-Dmaven.repo.local=" + m2}, args...)
	cmd := exec.CommandContext(ctx, mvnBin, fullArgs...)
	cmd.Dir = backendDir
	cmd.Env = append(os.Environ(), "HOME=/tmp", "MAVEN_OPTS=-Xmx384m")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return javaDiagnostics(out.String()), err
}

type surefireTestSuite struct {
	Cases []surefireTestCase `xml:"testcase"`
}

type surefireTestCase struct {
	ClassName string          `xml:"classname,attr"`
	Name      string          `xml:"name,attr"`
	Failure   *surefireDetail `xml:"failure"`
	Error     *surefireDetail `xml:"error"`
	Skipped   *surefireDetail `xml:"skipped"`
}

type surefireDetail struct {
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

func parseSurefireReports(reportsDir string) (passed, failures []string, err error) {
	return readSurefireReports(reportsDir, false)
}

func readSurefireReports(reportsDir string, qualified bool) (passed, failures []string, err error) {
	matches, err := filepath.Glob(filepath.Join(reportsDir, "TEST-*.xml"))
	if err != nil {
		return nil, nil, err
	}
	for _, file := range matches {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, nil, err
		}
		var suite surefireTestSuite
		if err := xml.Unmarshal(data, &suite); err != nil {
			return nil, nil, fmt.Errorf("解析 Surefire 报告 %s 失败：%w", filepath.Base(file), err)
		}
		for _, tc := range suite.Cases {
			if tc.Skipped != nil {
				continue
			}
			name := strings.TrimSuffix(tc.Name, "()")
			if qualified {
				name = tc.ClassName + "." + name
			}
			if tc.Failure != nil || tc.Error != nil {
				failures = append(failures, name)
			} else {
				passed = append(passed, name)
			}
		}
	}
	return passed, failures, nil
}

// extractRootCauses 从完整的 Maven 输出与 Surefire XML 报告中提取去重后的根因（Caused by / 失败断言 / 异常消息），
// 防止 10+ 个用例连环报错时末尾截断把第 1 个用例的真正启动根因切掉。
func extractSurefireDiagnostics(reportsDir, fullOutput string) string {
	seen := map[string]bool{}
	var lines []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || len(lines) >= 16 {
			return
		}
		if strings.Contains(s, "ApplicationContext failure threshold") {
			return
		}
		if len(s) > 360 {
			s = s[:360] + "…"
		}
		if !seen[s] {
			seen[s] = true
			lines = append(lines, s)
		}
	}

	if matches, err := filepath.Glob(filepath.Join(reportsDir, "TEST-*.xml")); err == nil {
		for _, file := range matches {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			var suite surefireTestSuite
			if xml.Unmarshal(data, &suite) != nil {
				continue
			}
			for _, tc := range suite.Cases {
				detail := tc.Failure
				if detail == nil {
					detail = tc.Error
				}
				if detail == nil {
					continue
				}
				name := strings.TrimSuffix(tc.Name, "()")
				if msg := strings.TrimSpace(detail.Message); msg != "" && !strings.Contains(msg, "ApplicationContext failure threshold") {
					add(fmt.Sprintf("[ERROR] %s: %s", name, msg))
				}
				for _, rawLine := range strings.Split(detail.Body, "\n") {
					t := strings.TrimSpace(rawLine)
					if strings.HasPrefix(t, "Caused by:") ||
						strings.Contains(t, "AssertionError") ||
						strings.Contains(t, "JdbcSQL") ||
						strings.Contains(t, "BadSqlGrammarException") ||
						strings.Contains(t, "BeanCreationException") ||
						strings.Contains(t, "NoSuchBeanDefinitionException") ||
						strings.Contains(t, "Status expected:") ||
						strings.Contains(t, "JSON path") {
						add(t)
					}
				}
			}
		}
	}

	for _, rawLine := range strings.Split(fullOutput, "\n") {
		t := strings.TrimSpace(rawLine)
		if strings.HasPrefix(t, "Caused by:") {
			add(t)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "=== Surefire / Root Cause ===\n" + strings.Join(lines, "\n") + "\n"
}

func (p *Pipeline) testJavaVue(ctx context.Context, files map[string]string) (wf.TestOut, error) {
	expected, err := codegen.JavaStoryTests(files)
	if err != nil {
		return wf.TestOut{}, err
	}
	dir, err := os.MkdirTemp(p.Work, "java-vue-test-*")
	if err != nil {
		return wf.TestOut{}, err
	}
	defer os.RemoveAll(dir)

	if err := builder.Materialize(dir, toFiles(files)); err != nil {
		return wf.TestOut{}, err
	}
	if _, err := p.buildVueFrontend(ctx, dir); err != nil {
		return wf.TestOut{}, err
	}

	backendDir := javaBackendDir(dir, files)
	output, runErr := p.runMaven(ctx, backendDir, "test")
	reportsDir := filepath.Join(backendDir, "target", "surefire-reports")
	passed, failures, parseErr := readSurefireReports(reportsDir, len(expected) > 0)
	combinedOut := trimTail(output, 8000)
	if runErr != nil || len(failures) > 0 {
		if diag := extractSurefireDiagnostics(reportsDir, output); diag != "" {
			combinedOut = javaDiagnostics(diag) + "\n" + trimTail(output, 6000)
		}
	}
	out := wf.TestOut{
		Pass:     len(passed),
		Total:    len(passed) + len(failures),
		Passed:   passed,
		Failures: failures,
		Output:   combinedOut,
		Sandbox:  "jdk21-maven-offline",
	}
	if parseErr != nil {
		return out, parseErr
	}
	if runErr != nil {
		return out, fmt.Errorf("mvn test 失败：%s", trimTail(combinedOut, 2000))
	}
	if out.Total == 0 || out.Pass != out.Total {
		return out, fmt.Errorf("mvn test 未产出全部通过的有效用例（%d/%d）", out.Pass, out.Total)
	}
	for _, test := range expected {
		if !slices.Contains(passed, test) {
			return wf.TestOut{Sandbox: out.Sandbox, Output: out.Output}, fmt.Errorf("Surefire 缺少当前 Story 业务用例结果：%s", test)
		}
	}
	if len(expected) == 0 && isOnlyJavaScaffoldTests(passed) {
		out.Scope = domain.TestScopeScaffold
	}
	return out, nil
}

// isOnlyJavaScaffoldTests 判断本轮执行的 JUnit 用例是否全部属于默认脚手架工程基线检查。
// 只要存在 DddContractTest 或任何人工/AI 补充的业务测试，就不标为 scaffold，保证诚实口径。
func isOnlyJavaScaffoldTests(passed []string) bool {
	if len(passed) == 0 {
		return false
	}
	for _, name := range passed {
		switch name {
		case "scaffoldHealth", "mybatisPlusAndFlywayReady", "checksCompiledDependencies", "trustedGateway":
			continue
		default:
			return false
		}
	}
	return true
}

func (p *Pipeline) buildJavaVue(ctx context.Context, pbc, commit string, files map[string]string) (wf.BuildOut, error) {
	if _, err := codegen.JavaStoryTests(files); err != nil {
		return wf.BuildOut{}, err
	}
	dir, err := p.workspace(pbc, commit)
	if err != nil {
		return wf.BuildOut{}, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return wf.BuildOut{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return wf.BuildOut{}, err
	}
	if err := builder.Materialize(dir, toFiles(files)); err != nil {
		return wf.BuildOut{}, err
	}

	backendDir := javaBackendDir(dir, files)
	if distDir, err := p.buildVueFrontend(ctx, dir); err != nil {
		return wf.BuildOut{}, err
	} else if distDir != "" {
		staticDir := filepath.Join(backendDir, "src", "main", "resources", "static")
		if err := copyDirRecursive(distDir, staticDir); err != nil {
			return wf.BuildOut{}, fmt.Errorf("合并 Vue 3 静态产物到 Spring Boot 失败：%w", err)
		}
	}

	output, err := p.runMaven(ctx, backendDir, "package", "-DskipTests")
	if err != nil {
		return wf.BuildOut{}, fmt.Errorf("mvn package 失败：%s", trimTail(output, 2000))
	}
	jars, err := filepath.Glob(filepath.Join(backendDir, "target", "*.jar"))
	if err != nil {
		return wf.BuildOut{}, err
	}
	var jarPath string
	for _, j := range jars {
		if !strings.HasSuffix(j, ".jar.original") {
			jarPath = j
			break
		}
	}
	if jarPath == "" {
		return wf.BuildOut{}, fmt.Errorf("mvn package 完成但未找到可执行 JAR 产物")
	}
	if files[codegen.V4Receipt] != "" || hasFlywayMigrations(files) {
		if _, err := verifyMigrationArtifact(ctx, dir, jarPath, MigrationDialect(files)); err != nil {
			return wf.BuildOut{}, err
		}
	}
	raw, err := os.ReadFile(jarPath)
	if err != nil {
		return wf.BuildOut{}, err
	}
	d, size, err := p.Store.Put(raw)
	if err != nil {
		return wf.BuildOut{}, err
	}
	return wf.BuildOut{
		Digest: d,
		Size:   size,
		Binary: true,
		Detail: fmt.Sprintf("mvn package (Vue 3 + Spring Boot 3) · %d 字节 · JDK 21", size),
	}, nil
}

func envValue(envList []string, key string) string {
	prefix := key + "="
	val := ""
	for _, entry := range envList {
		if strings.HasPrefix(entry, prefix) {
			val = strings.TrimSpace(strings.TrimPrefix(entry, prefix))
		}
	}
	return val
}

func setOrReplaceEnv(envList []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(envList)+1)
	replaced := false
	for _, entry := range envList {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

func pgManifest(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && bytes.Contains(b, []byte("provider: postgresql16"))
}

// jarDBDialect 读取随 JAR 固化的 pbc.yaml 判定数据库方言（默认 postgresql，显式声明 mysql 时切 mysql）。
func jarDBDialect(path string) string {
	inspect := func(b []byte) string {
		low := strings.ToLower(string(b))
		if strings.Contains(low, "provider: postgresql16") || strings.Contains(low, "database: postgresql") {
			return domain.DBDialectPostgreSQL
		}
		if strings.Contains(low, "provider: mysql8") || strings.Contains(low, "database: mysql") {
			return domain.DBDialectMySQL
		}
		return ""
	}
	jar, err := zip.OpenReader(path)
	if err == nil {
		defer jar.Close()
		if f, err := jar.Open("BOOT-INF/classes/pbc.yaml"); err == nil {
			defer f.Close()
			if b, err := io.ReadAll(io.LimitReader(f, 64<<10)); err == nil {
				if d := inspect(b); d != "" {
					return d
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "pbc.yaml")); err == nil {
		if d := inspect(b); d != "" {
			return d
		}
	}
	return domain.DBDialectPostgreSQL
}

// buildJavaJarCommand 为 Java Spring Boot 3 可执行 JAR 构造带持久化数据目录与隔离 JDBC URL 的启动命令（#IL29WL / #IL7NPK）。
// 统一落盘至 spec-data/<hash>/h2/app 文件型 H2，默认 MODE=PostgreSQL;DATABASE_TO_LOWER=TRUE
//（显式 MySQL 工程为 MODE=MySQL;DATABASE_TO_LOWER=TRUE），彻底移除易失 h2:mem 与硬编码 MODE=Oracle；
// 若外部已显式提供 PBC_JDBC_URL / DM_JDBC_URL / SPRING_DATASOURCE_URL，则尊重外部数据库配置不覆盖。
func (p *Pipeline) buildJavaJarCommand(javaBin, jarPath, pbc, env string, baseEnv []string) (*exec.Cmd, error) {
	dataDir, err := p.specDataDir(pbc, env)
	if err != nil {
		return nil, fmt.Errorf("解析 Java 持久化数据目录失败：%w", err)
	}
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return nil, fmt.Errorf("Java 持久化数据目录为空")
	}
	h2Dir := filepath.Join(dataDir, "h2")
	tmpDir := filepath.Join(dataDir, "tmp")
	if err := os.MkdirAll(h2Dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 H2 数据目录失败（%s）：%w", h2Dir, err)
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建 Java 临时目录失败（%s）：%w", tmpDir, err)
	}

	cmd := exec.Command(javaBin, "-Xmx256m", "-Djava.io.tmpdir="+tmpDir, "-jar", jarPath)
	cmdEnv := append([]string(nil), baseEnv...)
	cmdEnv = setOrReplaceEnv(cmdEnv, "HOME", "/tmp")
	cmdEnv = setOrReplaceEnv(cmdEnv, "I3_SPEC_DATA_DIR", dataDir)
	cmdEnv = setOrReplaceEnv(cmdEnv, "I3_DATA_DIR", dataDir)
	cmdEnv = setOrReplaceEnv(cmdEnv, "I3_UNIT_ID", pbc)

	if url := envValue(baseEnv, "PBC_JDBC_URL"); url != "" && envValue(baseEnv, "SPRING_DATASOURCE_URL") == "" {
		cmdEnv = setOrReplaceEnv(cmdEnv, "SPRING_DATASOURCE_URL", url)
	} else if envValue(baseEnv, "DM_JDBC_URL") == "" && envValue(baseEnv, "SPRING_DATASOURCE_URL") == "" {
		h2Mode := "PostgreSQL"
		if jarDBDialect(jarPath) == domain.DBDialectMySQL {
			h2Mode = "MySQL"
		}
		h2URL := "jdbc:h2:file:" + filepath.ToSlash(filepath.Join(h2Dir, "app")) + ";MODE=" + h2Mode + ";DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE"
		cmdEnv = setOrReplaceEnv(cmdEnv, "SPRING_DATASOURCE_DRIVER_CLASS_NAME", "org.h2.Driver")
		cmdEnv = setOrReplaceEnv(cmdEnv, "SPRING_FLYWAY_LOCATIONS", "classpath:db/migration/common")
		cmdEnv = setOrReplaceEnv(cmdEnv, "PBC_JDBC_URL", h2URL)
		cmdEnv = setOrReplaceEnv(cmdEnv, "DM_JDBC_URL", h2URL)
		cmdEnv = setOrReplaceEnv(cmdEnv, "SPRING_DATASOURCE_URL", h2URL)
	}
	cmd.Env = cmdEnv
	return cmd, nil
}

func (p *Pipeline) deployJavaJar(ctx context.Context, pbc, env, commit, digest string, jarBytes []byte) (wf.DeployResult, error) {
	javaBin, err := exec.LookPath("java")
	if err != nil {
		return wf.DeployResult{}, fmt.Errorf("容器未安装 java 运行时：%w", err)
	}
	basePath, err := p.binPath(pbc, env, commit, digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	jarPath := strings.TrimSuffix(basePath, ".bin") + ".jar"
	tmp, err := os.CreateTemp(filepath.Dir(jarPath), ".app-*.jar.tmp")
	if err != nil {
		return wf.DeployResult{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(jarBytes); err != nil {
		_ = tmp.Close()
		return wf.DeployResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return wf.DeployResult{}, err
	}
	if err := os.Rename(tmp.Name(), jarPath); err != nil {
		return wf.DeployResult{}, err
	}
	cmd, err := p.buildJavaJarCommand(javaBin, jarPath, pbc, env, os.Environ())
	if err != nil {
		return wf.DeployResult{}, err
	}
	inst, err := p.Dep.DeployCommand(ctx, pbc, env, commit, digest, cmd, nil)
	if err != nil {
		return wf.DeployResult{}, err
	}
	return wf.DeployResult{RuntimeID: inst.RuntimeID, URL: inst.URL, PID: inst.PID, Health: inst.Health}, nil
}

func trimTail(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-max:], "…")
}
