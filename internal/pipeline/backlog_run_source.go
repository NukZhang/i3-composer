package pipeline

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

// CheckAndCommitBacklogSource 将固定模板生成的 Go 模块校验并保存为 Git bundle。
// 提交、根树和文件清单都来自同一份经过校验的源码。
func (p *Pipeline) CheckAndCommitBacklogSource(ctx context.Context, runID string, files map[string]string) (store.BacklogCommitArtifact, error) {
	return p.commitBacklogSource(ctx, runID, files, true)
}

// CommitCheckedBacklogSource 由已接受同一工作区检查和测试事实的活动调用。
// 提交仍核对实际落盘文件，复用已完成的源码检查，避免在证据清单之外重复启动 Go。
func (p *Pipeline) CommitCheckedBacklogSource(ctx context.Context, runID string, files map[string]string) (store.BacklogCommitArtifact, error) {
	return p.commitBacklogSource(ctx, runID, files, false)
}

func (p *Pipeline) commitBacklogSource(ctx context.Context, runID string, files map[string]string, check bool) (store.BacklogCommitArtifact, error) {
	if err := ctx.Err(); err != nil {
		return store.BacklogCommitArtifact{}, err
	}
	if p.Store == nil {
		return store.BacklogCommitArtifact{}, errors.New("未配置 Backlog 源码制品仓库")
	}
	source, err := prepareBacklogSource(runID, files)
	if err != nil {
		return store.BacklogCommitArtifact{}, err
	}
	defer os.RemoveAll(source.temp)
	if check {
		if _, _, err := source.check(ctx, false); err != nil {
			return store.BacklogCommitArtifact{}, err
		}
	}

	bundle, artifact, err := backlogGitBundle(source.dir, files)
	if err != nil {
		return store.BacklogCommitArtifact{}, fmt.Errorf("封装 Backlog 源码提交：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return store.BacklogCommitArtifact{}, err
	}
	digest, _, err := p.Store.Put(bundle)
	if err != nil {
		return store.BacklogCommitArtifact{}, fmt.Errorf("保存 Backlog 源码提交：%w", err)
	}
	// Put 会复用已有文件。回读校验防止把仓库里损坏的同名制品登记为成功。
	if _, err := p.Store.Get(digest); err != nil {
		return store.BacklogCommitArtifact{}, fmt.Errorf("校验 Backlog 源码提交：%w", err)
	}
	artifact.BundleDigest = digest
	return artifact, nil
}

// CheckBacklogSource 在独立目录核对依赖、静态规则和编译。任何一步失败后停止检查。
func (p *Pipeline) CheckBacklogSource(ctx context.Context, runID string, files map[string]string) []store.BacklogSourceCheck {
	_, report := p.CheckBacklogSourceReport(ctx, runID, files)
	return report.Steps
}

// CheckBacklogSourceReport 与 CheckBacklogSource 做同一组检查，另外带回每一步
// 实际执行的命令串（ISS-06）。拆成两个导出方法而不是改签名：
// 执行侧已有的接线只看步骤，命令清单是新证据，不该逼着所有调用方一起换形状。
func (p *Pipeline) CheckBacklogSourceReport(ctx context.Context, runID string, files map[string]string) ([]store.BacklogSourceCheck, store.BacklogSourceReport) {
	source, err := prepareBacklogSource(runID, files)
	if err != nil {
		// 连源码都没落盘时没有命令跑过，其余照旧只登记失败的 list 步骤。
		return []store.BacklogSourceCheck{{Command: "list", Error: logsafe.Text(err.Error())}}, store.BacklogSourceReport{}
	}
	defer os.RemoveAll(source.temp)
	steps, commands, _ := source.check(ctx, true)
	// 编译阶段可以启动多条命令，步骤结论仍沿用 list/vet/build 三步。
	return steps, store.BacklogSourceReport{Steps: steps, Commands: commands}
}

// BuildBacklogSource 使用与源码检查相同的受控工具链构建待运行二进制。
func (p *Pipeline) BuildBacklogSource(ctx context.Context, runID string, files map[string]string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p.Store == nil {
		return "", errors.New("未配置 Backlog 二进制制品仓库")
	}
	source, err := prepareBacklogSource(runID, files)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(source.temp)
	binary, err := source.compileService(ctx, nil)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		return "", fmt.Errorf("读取 Backlog 二进制：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest, _, err := p.Store.Put(data)
	if err != nil {
		return "", fmt.Errorf("保存 Backlog 二进制：%w", err)
	}
	return digest, nil
}

type localBacklogSource struct {
	temp string
	dir  string
	env  []string
}

func prepareBacklogSource(runID string, files map[string]string) (localBacklogSource, error) {
	if _, ok := files["go.mod"]; !ok {
		return localBacklogSource{}, errors.New("Backlog Go 源码缺少 go.mod")
	}
	source := toFiles(files)
	for _, f := range source {
		// Materialize 会清理路径。提交前拒绝路径别名，确保落盘、校验与 Git 树看到同一份源码。
		if _, err := filepath.Localize(f.Path); err != nil || f.Path == "." ||
			strings.ContainsAny(f.Path, "\\:\x00\r\n\t") || strings.Contains("/"+strings.ToLower(f.Path)+"/", "/.git/") {
			return localBacklogSource{}, fmt.Errorf("Backlog 源码路径非法：%.256q", logsafe.Text(f.Path))
		}
	}
	name := safeName(runID)
	temp, err := os.MkdirTemp("", "i3-backlog-source-"+name[:min(len(name), 40)]+"-")
	if err != nil {
		return localBacklogSource{}, fmt.Errorf("创建 Backlog 源码临时目录：%w", err)
	}
	dir := filepath.Join(temp, "source")
	if err := builder.Materialize(dir, source); err != nil {
		_ = os.RemoveAll(temp)
		return localBacklogSource{}, fmt.Errorf("写入 Backlog 源码：%w", err)
	}

	home := filepath.Join(temp, "home")
	tmp := filepath.Join(temp, "tmp")
	modcache := filepath.Join(temp, "modcache")
	for _, path := range []string{home, tmp, modcache} {
		if err := os.Mkdir(path, 0o700); err != nil {
			_ = os.RemoveAll(temp)
			return localBacklogSource{}, fmt.Errorf("建立 Backlog Go 隔离目录：%w", err)
		}
	}

	// 只继承 Go 工具链位置和编译目标。生成模块只用标准库，身份、用户配置和模块缓存留在本轮目录。
	env := []string{
		"GOENV=off", "GOFLAGS=", "GO111MODULE=on", "GOWORK=off",
		"GOTOOLCHAIN=local", "GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOVCS=*:off",
		"HOME=" + home, "USERPROFILE=" + home,
		"TMPDIR=" + tmp, "TMP=" + tmp, "TEMP=" + tmp, "GOTMPDIR=" + tmp,
		"GOMODCACHE=" + modcache, "CGO_ENABLED=0",
	}
	for _, key := range []string{
		"PATH", "GOROOT", "GOOS", "GOARCH", "GOEXPERIMENT",
		"GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	// 保留部署配置的 Go 构建缓存或工具链的默认缓存位置，避免每个阶段重编标准库。
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		if root, err := os.UserCacheDir(); err == nil && filepath.IsAbs(root) {
			cache = filepath.Join(root, "go-build")
		} else {
			cache = filepath.Join(temp, "buildcache")
		}
	}
	env = append(env, "GOCACHE="+cache)
	return localBacklogSource{temp: temp, dir: dir, env: env}, nil
}

func (source localBacklogSource) check(ctx context.Context, compile bool) ([]store.BacklogSourceCheck, []store.BacklogCommand, error) {
	steps := []store.BacklogSourceCheck{{Command: "list"}}
	commands := make([]store.BacklogCommand, 0, 4)
	if err := source.checkDependencies(ctx, &commands); err != nil {
		steps[0].Error = logsafe.Text(err.Error())
		return steps, commands, err
	}
	step := store.BacklogSourceCheck{Command: "vet"}
	if _, err := source.runCheck(ctx, &commands, "vet", "vet", "-mod=readonly", "./..."); err != nil {
		step.Error = logsafe.Text(err.Error())
		return append(steps, step), commands, err
	}
	steps = append(steps, step)
	if !compile {
		return steps, commands, nil
	}
	step = store.BacklogSourceCheck{Command: "build"}
	_, err := source.compileService(ctx, &commands)
	if err != nil {
		step.Error = logsafe.Text(err.Error())
	}
	return append(steps, step), commands, err
}

func (source localBacklogSource) compileService(ctx context.Context, commands *[]store.BacklogCommand) (string, error) {
	entry := sourceEntry()
	name, err := source.runCheck(ctx, commands, "build", "list", "-mod=readonly", "-f", "{{.Name}}", entry)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(name) != "main" {
		return "", fmt.Errorf("服务入口 %s 必须是 main 包", domain.GoServiceEntry)
	}
	binary := filepath.Join(source.temp, "service")
	if _, err := source.runCheck(ctx, commands, "build", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", binary, entry); err != nil {
		return "", err
	}
	return binary, nil
}

// sourceEntry 是服务入口包，编译命令与清单共用同一份写法。
func sourceEntry() string { return "./" + filepath.ToSlash(filepath.Dir(domain.GoServiceEntry)) }

func (source localBacklogSource) checkDependencies(ctx context.Context, commands *[]store.BacklogCommand) error {
	const packageKind = `{{if .Module}}{{if .Module.Main}}main{{else}}external {{.ImportPath}}{{end}}{{end}}`
	args := []string{"list", "-mod=readonly", "-deps", "-test", "-f", packageKind, "./..."}
	packages, err := source.runCheck(ctx, commands, "list", args...)
	if err != nil {
		return err
	}
	if external := strings.Index(packages, "external "); external >= 0 {
		pkg, _, _ := strings.Cut(packages[external+len("external "):], "\n")
		return fmt.Errorf("Backlog Go 依赖检查发现外部模块包：%.256s", logsafe.Text(pkg))
	}
	if strings.TrimSpace(packages) == "" {
		return errors.New("Backlog Go 源码没有 Go 包")
	}
	return nil
}

func (source localBacklogSource) runCheck(ctx context.Context, commands *[]store.BacklogCommand, stage string, args ...string) (string, error) {
	cmd := backlogGoCommand(ctx, source.dir, source.env, args...)
	out, err := cmd.Output()
	// Process 只在启动成功后赋值。启动后的非零退出也属于执行证据。
	if commands != nil && cmd.Process != nil {
		argv := slices.Clone(cmd.Args)
		// 保留真实参数，仅遮住本轮临时输出目录。
		for i, arg := range argv {
			if arg == filepath.Join(source.temp, "service") {
				argv[i] = "<本轮临时目录>/service"
			}
		}
		outcome := "passed"
		if err != nil {
			outcome = "failed"
		}
		*commands = append(*commands, store.BacklogCommand{Stage: stage, Command: strings.Join(argv, " "), Outcome: outcome})
	}
	if err == nil {
		return string(out), nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if detail := strings.TrimSpace(logsafe.Text(string(exit.Stderr))); detail != "" {
			return "", fmt.Errorf("Backlog 源码 go %s 失败：%w：%.4000s", args[0], err, detail)
		}
	}
	return "", fmt.Errorf("Backlog 源码 go %s 失败：%w", args[0], err)
}

func backlogGoCommand(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	goTool := builder.GoTool
	if goTool == "" {
		goTool = "go"
	}
	cmd := exec.CommandContext(ctx, goTool, args...)
	cmd.Dir, cmd.Env = dir, env
	return cmd
}

// backlogGoCommandLine 把实际执行的 go 命令拼成可核对的命令串。
//
// 与 runBacklogSourceCheck 的取法一致：可执行文件优先用 builder.GoTool，
// 没配就是 PATH 里的 go。这条串会进账本、进页面，必须和真跑的那一行同源，
// 不能另写一份「大致长这样」的命令表。
func backlogGoCommandLine(args []string) string {
	goTool := builder.GoTool
	if goTool == "" {
		goTool = "go"
	}
	return strings.Join(append([]string{goTool}, args...), " ")
}

// Git pack v2 可以顺序保存完整对象，不需要 Git CLI、增量基线或本地分支。
const (
	backlogGitCommit = 1
	backlogGitTree   = 2
	backlogGitBlob   = 3
)

type backlogGitObject struct {
	kind int
	data []byte
}

func backlogGitBundle(dir string, files map[string]string) ([]byte, store.BacklogCommitArtifact, error) {
	gitObjects := make([]backlogGitObject, 0, len(files)+2)
	seen := make(map[[sha1.Size]byte]bool)
	add := func(kind int, name string, data []byte) [sha1.Size]byte {
		h := sha1.New()
		fmt.Fprintf(h, "%s %d\x00", name, len(data))
		h.Write(data)
		var id [sha1.Size]byte
		copy(id[:], h.Sum(nil))
		if !seen[id] {
			gitObjects = append(gitObjects, backlogGitObject{kind, data})
			seen[id] = true
		}
		return id
	}

	var tree func(string) ([sha1.Size]byte, error)
	manifest := make([]store.BacklogCommitFile, 0, len(files))
	tree = func(rel string) ([sha1.Size]byte, error) {
		entries, err := os.ReadDir(filepath.Join(dir, rel))
		if err != nil {
			return [sha1.Size]byte{}, err
		}
		// Git 比较树条目时视目录名为带尾斜杠，以便与同前缀的普通文件排序。
		sortKey := func(e os.DirEntry) string {
			if e.IsDir() {
				return e.Name() + "/"
			}
			return e.Name()
		}
		sort.Slice(entries, func(i, j int) bool { return sortKey(entries[i]) < sortKey(entries[j]) })
		var data bytes.Buffer
		for _, entry := range entries {
			path := filepath.Join(rel, entry.Name())
			var id [sha1.Size]byte
			if entry.IsDir() {
				id, err = tree(path)
				if err != nil {
					return [sha1.Size]byte{}, err
				}
				fmt.Fprintf(&data, "40000 %s\x00", entry.Name())
			} else {
				contents, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil {
					return [sha1.Size]byte{}, err
				}
				manifestPath := filepath.ToSlash(path)
				want, ok := files[manifestPath]
				if !ok || string(contents) != want {
					return [sha1.Size]byte{}, fmt.Errorf("落盘源码与输入不一致：%.256q", path)
				}
				manifest = append(manifest, store.BacklogCommitFile{Path: manifestPath, Digest: artifacts.DigestOf(contents)})
				id = add(backlogGitBlob, "blob", contents)
				fmt.Fprintf(&data, "100644 %s\x00", entry.Name())
			}
			data.Write(id[:])
		}
		return add(backlogGitTree, "tree", data.Bytes()), nil
	}
	root, err := tree("")
	if err != nil {
		return nil, store.BacklogCommitArtifact{}, err
	}
	if len(manifest) != len(files) {
		return nil, store.BacklogCommitArtifact{}, errors.New("落盘源码文件数与输入不一致")
	}
	sort.Slice(manifest, func(i, j int) bool { return manifest[i].Path < manifest[j].Path })
	// 固定提交者和时间，只让源码树决定提交 ID。执行时间与发起人另由运行事实记录。
	const identity = "i3 Composer <composer@i3.local> 0 +0000"
	commit := fmt.Appendf(nil, "tree %x\nauthor %s\ncommitter %s\n\nBacklog source\n", root, identity, identity)
	head := add(backlogGitCommit, "commit", commit)

	var bundle bytes.Buffer
	fmt.Fprintf(&bundle, "# v2 git bundle\n%x refs/heads/source\n\n", head)
	packStart := bundle.Len()
	bundle.WriteString("PACK")
	bundle.Write(binary.BigEndian.AppendUint32(nil, 2))
	bundle.Write(binary.BigEndian.AppendUint32(nil, uint32(len(gitObjects))))
	zip := zlib.NewWriter(&bundle)
	for _, object := range gitObjects {
		size := len(object.data)
		// 首字节编码对象类型及长度低四位，其余长度按七位一组存放。
		header := byte(object.kind<<4 | size&0x0f)
		for size >>= 4; size != 0; size >>= 7 {
			bundle.WriteByte(header | 0x80)
			header = byte(size & 0x7f)
		}
		bundle.WriteByte(header)
		zip.Reset(&bundle)
		if _, err := zip.Write(object.data); err != nil {
			return nil, store.BacklogCommitArtifact{}, err
		}
		if err := zip.Close(); err != nil {
			return nil, store.BacklogCommitArtifact{}, err
		}
	}
	checksum := sha1.Sum(bundle.Bytes()[packStart:])
	bundle.Write(checksum[:])
	return bundle.Bytes(), store.BacklogCommitArtifact{
		CommitID:    fmt.Sprintf("%x", head),
		CodeTreeSHA: fmt.Sprintf("%x", root),
		Files:       manifest,
	}, nil
}
