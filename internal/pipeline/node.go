package pipeline

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const (
	nodeEntry       = "src/main.js"
	nodeManifest    = "{\"type\":\"module\"}\n"
	nodeBundleLimit = 32 << 20
)

// 报告器由平台提供，按 runner 的用例事件计数，忽略用例写入 stdout 的文本。
const nodeReporter = `export default async function* (events) {
  for await (const { type, data } of events) {
    if (type === 'test:pass' || type === 'test:fail') {
      yield JSON.stringify({
        name: data.name,
        isCase: !!data.entryFile && data.details?.type === 'test',
        pass: type === 'test:pass' && !data.skip && !data.todo,
        message: data.details?.error?.cause?.message || data.details?.error?.message
      }) + '\n';
    }
  }
}`

func nodeEnv() []string {
	var env []string
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "NODE_OPTIONS=") && !strings.HasPrefix(pair, "NODE_PATH=") {
			env = append(env, pair)
		}
	}
	return env
}

func nodeRuntime(ctx context.Context, plan *domain.ExecutionPlan) (string, error) {
	if err := plan.ValidateNode(); err != nil {
		return "", err
	}
	bin := os.Getenv("I3_NODE24")
	if bin == "" {
		bin = "node"
	}
	bin, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("找不到方案锁定的 Node.js %s：%w", plan.Runtime, err)
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = nodeEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("核对 Node.js 版本：%w", err)
	}
	if found := strings.TrimSpace(string(out)); found != plan.Runtime {
		return "", fmt.Errorf("Node.js 实际版本 %q 与方案锁定的 %s 不符", found, plan.Runtime)
	}
	return bin, nil
}

func nodeToolchain(plan *domain.ExecutionPlan) (string, error) {
	root := os.Getenv("I3_NODE_TOOLCHAIN")
	if root == "" {
		root = "toolchains/node24"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	lock, err := os.ReadFile(filepath.Join(root, "package-lock.json"))
	if err != nil {
		return "", fmt.Errorf("读取 TypeScript 工具链锁文件（I3_NODE_TOOLCHAIN）：%w", err)
	}
	if artifacts.DigestOf(lock) != plan.LockSHA {
		return "", fmt.Errorf("TypeScript 工具链锁文件摘要与方案不符")
	}
	for _, dep := range []struct{ name, version string }{
		{"typescript", plan.Compiler}, {"@types/node", plan.Types},
	} {
		body, err := os.ReadFile(filepath.Join(root, "node_modules", dep.name, "package.json"))
		if err != nil {
			return "", fmt.Errorf("读取工具链依赖 %s：%w", dep.name, err)
		}
		var metadata struct{ Version string }
		if err := json.Unmarshal(body, &metadata); err != nil || metadata.Version != dep.version {
			return "", fmt.Errorf("工具链依赖 %s 的版本与方案锁定的 %s 不符", dep.name, dep.version)
		}
	}
	return filepath.Join(root, "node_modules"), nil
}

func (p *Pipeline) compileNode(ctx context.Context, files map[string]string, plan *domain.ExecutionPlan) (dir, bin string, err error) {
	bin, err = nodeRuntime(ctx, plan)
	if err != nil {
		return "", "", err
	}
	modules, err := nodeToolchain(plan)
	if err != nil {
		return "", "", err
	}
	root, err := filepath.Abs(p.Work)
	if err != nil {
		return "", "", err
	}
	dir, err = os.MkdirTemp(root, ".node-build-")
	if err != nil {
		return "", "", err
	}
	work := dir
	defer func() {
		if err != nil {
			os.RemoveAll(work)
		}
	}()
	source := filepath.Join(work, "source")
	for name := range files {
		if !fs.ValidPath(name) || strings.Contains(name, "\\") {
			return "", "", fmt.Errorf("TypeScript 制品路径无效：%q", name)
		}
	}
	if err = builder.Materialize(source, toFiles(files)); err != nil {
		return "", "", err
	}
	if files["tsconfig.json"] == "" || files["src/main.ts"] == "" {
		return "", "", fmt.Errorf("TypeScript 制品缺少 tsconfig.json 或 src/main.ts")
	}
	cmd := exec.CommandContext(ctx, bin, filepath.Join(modules, "typescript", "lib", "tsc.js"),
		"-p", "tsconfig.json", "--typeRoots", filepath.Join(modules, "@types"),
		"--noEmitOnError", "--rootDir", ".", "--outDir", filepath.Join(work, "dist"))
	cmd.Dir, cmd.Env = source, nodeEnv()
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		return "", "", fmt.Errorf("tsc 编译失败：%w\n%s", runErr, out)
	}
	if _, err = os.Stat(filepath.Join(work, "dist", nodeEntry)); err != nil {
		return "", "", fmt.Errorf("tsc 没有生成服务入口：%w", err)
	}
	return dir, bin, nil
}

func (p *Pipeline) testNode(ctx context.Context, files map[string]string, plan *domain.ExecutionPlan) (wf.TestOut, error) {
	dir, bin, err := p.compileNode(ctx, files, plan)
	if err != nil {
		return wf.TestOut{}, err
	}
	defer os.RemoveAll(dir)
	tests, err := filepath.Glob(filepath.Join(dir, "dist", "test", "*.test.js"))
	if err != nil {
		return wf.TestOut{}, err
	}
	if len(tests) == 0 {
		return wf.TestOut{}, fmt.Errorf("tsc 没有生成可执行的 TypeScript 测试")
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(nodeManifest), 0o600); err != nil {
		return wf.TestOut{}, err
	}
	reporter := filepath.Join(dir, "reporter.mjs")
	if err := os.WriteFile(reporter, []byte(nodeReporter), 0o600); err != nil {
		return wf.TestOut{}, err
	}
	cmd := exec.CommandContext(ctx, bin, append([]string{"--test", "--test-reporter", reporter}, tests...)...)
	cmd.Dir, cmd.Env = dir, nodeEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, runErr := cmd.Output()
	out := wf.TestOut{Output: stderr.String()}
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var result struct {
			Name, Message string
			IsCase, Pass  bool
		}
		err := dec.Decode(&result)
		if err == io.EOF {
			break
		}
		if err != nil || result.Name == "" {
			return wf.TestOut{}, fmt.Errorf("Node 测试报告格式无效：%s", raw)
		}
		// runner 还会为没有用例的文件以及加载失败的文件发事件。
		// 加载失败保留诊断，但文件自身不计作业务用例。
		if !result.IsCase {
			if !result.Pass {
				out.Failures = append(out.Failures, strings.TrimSuffix(result.Name+" "+result.Message, " "))
			}
			continue
		}
		out.Total++
		if result.Pass {
			out.Pass++
			out.Passed = append(out.Passed, result.Name)
		} else {
			out.Failures = append(out.Failures, strings.TrimSuffix(result.Name+" "+result.Message, " "))
		}
	}
	if runErr != nil {
		return out, fmt.Errorf("node:test 运行失败：%w\n%s", runErr, out.Output)
	}
	if out.Total == 0 || out.Total != out.Pass {
		return out, fmt.Errorf("node:test 没有全部通过的有效用例")
	}
	return out, nil
}

func nodeRuntimeFile(name string) bool {
	switch path.Ext(name) {
	case ".js", ".mjs", ".cjs":
		return true
	default:
		return false
	}
}

func (p *Pipeline) buildNode(ctx context.Context, files map[string]string, plan *domain.ExecutionPlan) (wf.BuildOut, error) {
	dir, _, err := p.compileNode(ctx, files, plan)
	if err != nil {
		return wf.BuildOut{}, err
	}
	defer os.RemoveAll(dir)
	var buf bytes.Buffer
	bundle := zip.NewWriter(&buf)
	write := func(name string, body []byte) error {
		// 固定顺序和 ZIP 元数据，同一份编译输出在不同工作区得到同一摘要。
		w, err := bundle.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}
	if err := write("package.json", []byte(nodeManifest)); err != nil {
		return wf.BuildOut{}, err
	}
	dist := os.DirFS(filepath.Join(dir, "dist"))
	if err := fs.WalkDir(dist, ".", func(name string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "test" && ent.IsDir() {
			return fs.SkipDir
		}
		if !nodeRuntimeFile(name) {
			return nil
		}
		body, err := fs.ReadFile(dist, name)
		if err != nil {
			return err
		}
		return write(name, body)
	}); err != nil {
		return wf.BuildOut{}, err
	}
	if err := bundle.Close(); err != nil {
		return wf.BuildOut{}, err
	}
	if buf.Len() > nodeBundleLimit {
		return wf.BuildOut{}, fmt.Errorf("Node 部署包超过 %d 字节", nodeBundleLimit)
	}
	digest, size, err := p.Store.Put(buf.Bytes())
	return wf.BuildOut{Digest: digest, Size: size, Binary: true,
		Detail: fmt.Sprintf("TypeScript %s · Node.js %s · %s · %d 字节", plan.Compiler, plan.Runtime, plan.Format, size)}, err
}

func unpackNodeBundle(dir string, body []byte) error {
	if len(body) > nodeBundleLimit {
		return fmt.Errorf("Node 部署包过大")
	}
	bundle, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return fmt.Errorf("读取 Node 部署包：%w", err)
	}
	seen := map[string]bool{}
	var size uint64
	for _, entry := range bundle.File {
		name := entry.Name
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || !entry.Mode().IsRegular() || seen[name] ||
			(name != "package.json" && !nodeRuntimeFile(name)) {
			return fmt.Errorf("Node 部署包含无效文件 %q", name)
		}
		if entry.UncompressedSize64 > nodeBundleLimit-size {
			return fmt.Errorf("Node 部署包解压后过大")
		}
		size += entry.UncompressedSize64
		seen[name] = true
		b, err := fs.ReadFile(bundle, name)
		if err != nil {
			return err
		}
		if name == "package.json" && string(b) != nodeManifest {
			return fmt.Errorf("Node 部署包启动配置与方案不符")
		}
		f := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(f, b, 0o600); err != nil {
			return err
		}
	}
	if !seen["package.json"] || !seen[nodeEntry] {
		return fmt.Errorf("Node 部署包缺少启动配置或编译后的服务入口")
	}
	return nil
}

func (p *Pipeline) deployNode(ctx context.Context, pbc, env, commit, digest string, plan *domain.ExecutionPlan) (wf.DeployResult, error) {
	node, err := nodeRuntime(ctx, plan)
	if err != nil {
		return wf.DeployResult{}, err
	}
	body, err := p.Store.Get(digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	dataEnv, err := p.specDataEnv(pbc, env)
	if err != nil {
		return wf.DeployResult{}, err
	}
	dir, err := os.MkdirTemp(p.Work, ".node-run-")
	if err != nil {
		return wf.DeployResult{}, err
	}
	if err := unpackNodeBundle(dir, body); err != nil {
		os.RemoveAll(dir)
		return wf.DeployResult{}, err
	}
	cmd := exec.Command(node, nodeEntry)
	cmd.Dir, cmd.Env = dir, append(nodeEnv(), dataEnv, "I3_UNIT_ID="+pbc)
	inst, err := p.Dep.DeployCommand(ctx, pbc, env, commit, digest, cmd, func() { os.RemoveAll(dir) })
	if err != nil {
		return wf.DeployResult{}, err
	}
	return wf.DeployResult{RuntimeID: inst.RuntimeID, URL: inst.URL, PID: inst.PID, Health: inst.Health}, nil
}
