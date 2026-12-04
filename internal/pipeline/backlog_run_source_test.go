package pipeline

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/specgen"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestCheckAndCommitBacklogSource(t *testing.T) {
	t.Setenv("GOFLAGS", "-toolexec=/does-not-exist")
	t.Setenv("GOWORK", "/does-not-exist")
	p := &Pipeline{Store: artifacts.New(t.TempDir()), Work: filepath.Join(t.TempDir(), "pbc-work")}
	files, err := specgen.Files(domain.ServiceSpec{}, domain.GoLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	files["internal/httpapi/check_only_test.go"] = "package httpapi\nfunc init() { panic(\"source checks ran generated code\") }\n"
	files["docs/a-b.md"] = "before nested folder"
	files["docs/a/example.md"] = "nested file\x00\xff\n"
	ctx := context.Background()

	artifact, err := p.CheckAndCommitBacklogSource(ctx, "../run", files)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := p.CheckAndCommitBacklogSource(ctx, "retry", maps.Clone(files)); err != nil || !reflect.DeepEqual(retry, artifact) {
		t.Fatalf("retry = %+v, %v, want %+v", retry, err, artifact)
	}
	bundle, err := p.Store.Get(artifact.BundleDigest)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.BundleDigest != artifacts.DigestOf(bundle) {
		t.Fatal("bundle digest does not match the stored bytes")
	}
	wantPaths := make([]string, 0, len(files))
	for path := range files {
		wantPaths = append(wantPaths, path)
	}
	sort.Strings(wantPaths)
	wantManifest := make([]store.BacklogCommitFile, 0, len(wantPaths))
	for _, path := range wantPaths {
		wantManifest = append(wantManifest, store.BacklogCommitFile{Path: path, Digest: artifacts.DigestOf([]byte(files[path]))})
	}
	if !slices.Equal(artifact.Files, wantManifest) {
		t.Fatalf("source manifest = %+v, want %+v", artifact.Files, wantManifest)
	}
	if _, err := os.Stat(p.Work); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("PBC workspace was accessed: stat error = %v", err)
	}
	updated := maps.Clone(files)
	updated["docs/a/example.md"] += "changed"
	if changed, err := p.CheckAndCommitBacklogSource(ctx, "retry", updated); err != nil ||
		changed.BundleDigest == artifact.BundleDigest || changed.CommitID == artifact.CommitID || changed.CodeTreeSHA == artifact.CodeTreeSHA {
		t.Fatalf("updated source must change the bundle, commit and tree IDs: %+v, %v", changed, err)
	}
	t.Run("Git can recover the entire tree", func(t *testing.T) {
		git, err := exec.LookPath("git")
		if err != nil {
			t.Skip("Git CLI is only needed to verify bundle interoperability")
		}
		tmp := t.TempDir()
		bundlePath := filepath.Join(tmp, "source.bundle")
		if err := os.WriteFile(bundlePath, bundle, 0o600); err != nil {
			t.Fatal(err)
		}
		runGit := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(ctx, git, args...)
			cmd.Dir = tmp
			cmd.Env = append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
				return strings.HasPrefix(entry, "GIT_")
			}), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
			return string(out)
		}
		runGit("init", "--bare", "--object-format=sha1")
		commit := strings.Fields(runGit("bundle", "unbundle", bundlePath))[0]
		runGit("fsck", "--strict", commit)
		if got := strings.TrimSpace(runGit("rev-parse", commit+"^{commit}")); got != artifact.CommitID {
			t.Fatalf("Git commit ID = %s, artifact = %s", got, artifact.CommitID)
		}
		if got := strings.TrimSpace(runGit("rev-parse", commit+"^{tree}")); got != artifact.CodeTreeSHA {
			t.Fatalf("Git root tree ID = %s, artifact = %s", got, artifact.CodeTreeSHA)
		}
		gotPaths := strings.Split(strings.TrimSuffix(runGit("ls-tree", "-r", "--name-only", "-z", commit), "\x00"), "\x00")
		sort.Strings(gotPaths)
		for _, entry := range artifact.Files {
			got := runGit("cat-file", "blob", commit+":"+entry.Path)
			if got != files[entry.Path] || artifacts.DigestOf([]byte(got)) != entry.Digest {
				t.Errorf("recovered bytes or manifest digest differ for %s", entry.Path)
			}
		}
		if !slices.Equal(gotPaths, wantPaths) {
			t.Fatalf("recovered paths = %v, want %v", gotPaths, wantPaths)
		}
	})
	t.Run("retry detects corrupted artifact", func(t *testing.T) {
		blob := filepath.Join(p.Store.Root(), "blobs", "sha256", strings.TrimPrefix(artifact.BundleDigest, "sha256:"))
		if err := os.WriteFile(blob, []byte("corrupted"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := p.CheckAndCommitBacklogSource(ctx, "retry", files)
		if !reflect.DeepEqual(got, store.BacklogCommitArtifact{}) || !errors.Is(err, artifacts.ErrDigestMismatch) {
			t.Fatalf("corrupted artifact = %+v, %v, want digest mismatch and no provenance", got, err)
		}
	})
}

func TestCheckAndCommitBacklogSourceRejectsBeforePublishing(t *testing.T) {
	for _, tc := range []struct {
		name, path, source, diagnostic string
	}{
		{"dependency", "main.go", "package main\nimport _ \"example.invalid/unknown/module\"\nfunc main() {}\n", "go list"},
		{"static", "main.go", "package main\nimport \"fmt\"\nfunc main() { fmt.Printf(\"%d\", \"wrong\") }\n", "go vet"},
		{"no Go packages", "README.md", "no code", "没有 Go 包"},
		{"parent traversal", "dir/../main.go", "package main\n", "路径"},
		{"absolute path", "/main.go", "package main\n", "路径"},
		{"Git directory", "dir/.GIT/config", "", "路径"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Pipeline{Store: artifacts.New(t.TempDir())}
			files := map[string]string{"go.mod": "module example.com/source\n\ngo 1.22\n", tc.path: tc.source}
			artifact, err := p.CheckAndCommitBacklogSource(context.Background(), "run", files)
			if !reflect.DeepEqual(artifact, store.BacklogCommitArtifact{}) || err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("artifact = %+v, error = %v, want %q", artifact, err, tc.diagnostic)
			}
			if stored, err := p.Store.List(); err != nil || len(stored) != 0 {
				t.Fatalf("failed check published artifacts: %v, %v", stored, err)
			}
		})
	}
}

func TestCheckAndCommitBacklogSourceCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	artifact, err := p.CheckAndCommitBacklogSource(ctx, "run", map[string]string{
		"go.mod": "module example.com/source\n\ngo 1.22\n",
		"x.go":   "package source\n",
	})
	if !reflect.DeepEqual(artifact, store.BacklogCommitArtifact{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("artifact = %+v, error = %v, want context cancellation", artifact, err)
	}
}

func TestBacklogGitBundleRejectsMismatchedMaterializedFile(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"a.txt": "same", "b.txt": "expected"}
	for path, content := range map[string]string{"a.txt": "same", "b.txt": "changed"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bundle, artifact, err := backlogGitBundle(dir, files)
	if err == nil || len(bundle) != 0 || !reflect.DeepEqual(artifact, store.BacklogCommitArtifact{}) {
		t.Fatalf("mismatched materialized file returned provenance: %+v, error %v", artifact, err)
	}
}

func TestCheckBacklogSourceCompilesWithoutExecuting(t *testing.T) {
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	const module = "module example.com/source\n\ngo 1.22\n"
	for _, tc := range []struct {
		name, main, failedCommand, diagnostic string
	}{
		{"pass", "package main\nfunc init() { panic(\"静态检查不能执行应用\") }\nfunc main() {}\n", "", ""},
		{"dependencies", "package main\nimport _ \"example.invalid/unavailable\"\nfunc main() {}\n", "list", "example.invalid/unavailable"},
		{"static", "package main\nimport \"fmt\"\nfunc main() { fmt.Printf(\"%d\", \"wrong\") }\n", "vet", "main.go:3"},
		{"compile", "package main\nconst Name = \"缺少 main 入口\"\n", "build", "function main"},
		{"excluded service", "//go:build excluded\n\npackage main\nfunc main() {}\n", "build", "build constraints exclude all Go files"},
		{"non-executable service", "package service\n", "build", "main 包"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := p.CheckBacklogSource(t.Context(), "run", map[string]string{
				"go.mod":              module,
				domain.GoServiceEntry: tc.main,
				"internal/other.go":   "package internal\n",
			})
			for i, command := range []string{"list", "vet", "build"} {
				if len(steps) <= i || steps[i].Command != command {
					t.Fatalf("检查的命令顺序不完整：%+v", steps)
				}
				if command == tc.failedCommand {
					if len(steps) != i+1 || !strings.Contains(steps[i].Error, tc.diagnostic) {
						t.Fatalf("失败后应保留诊断并停止后续检查：%+v", steps)
					}
					return
				}
				if steps[i].Error != "" {
					t.Fatalf("检查意外失败：%+v", steps)
				}
			}
		})
	}
	if stored, err := p.Store.List(); err != nil || len(stored) != 0 {
		t.Fatalf("静态检查不应发布提交或镜像：%v, %v", stored, err)
	}
}

func TestBacklogSourceCheckScrubsCommandDiagnostic(t *testing.T) {
	p := &Pipeline{}
	steps := p.CheckBacklogSource(t.Context(), "redaction", map[string]string{
		"go.mod": "module example.invalid/source\n\ngo 1.22\nfixture@example.invalid\n",
		"x.go":   "package source\n",
	})
	if len(steps) != 1 || steps[0].Command != "list" || !strings.Contains(steps[0].Error, "unknown directive") {
		t.Fatal("expected the Go list diagnostic")
	}
	if strings.Contains(steps[0].Error, "fixture@example.invalid") {
		t.Error("a synthetic email leaked into the source check")
	}
}

func TestBacklogSourceCheckScrubsBeforeTruncatingCommandDiagnostic(t *testing.T) {
	p := &Pipeline{}
	const goMod = "module example.invalid/source\n\ngo 1.22\n"
	// 保留错误头的工具诊断，并让测试值跨过展示截断边界。
	input := goMod + strings.Repeat("unknownDirective\n", 65) + "ghp_" + strings.Repeat("x", 1800) + "\n" +
		strings.Repeat("unknownDirective\n", 200)
	steps := p.CheckBacklogSource(t.Context(), "redaction-cap", map[string]string{
		"go.mod": input,
		"x.go":   "package source\n",
	})
	if len(steps) != 1 || !strings.Contains(steps[0].Error, "unknown directive") ||
		!strings.Contains(steps[0].Error, "[REDACTED]") || strings.Contains(steps[0].Error, "ghp_") ||
		len(steps[0].Error) < 4000 || len(steps[0].Error) > 4200 {
		t.Fatal("expected retained bounded Go diagnostic with the synthetic value scrubbed")
	}
}

func TestBacklogGoTestIsolatesChildEnvironment(t *testing.T) {
	host := t.TempDir()
	t.Setenv("HOME", host)
	t.Setenv("TMPDIR", host)
	t.Setenv("GOMODCACHE", host)
	t.Setenv("GOCACHE", filepath.Join(host, "go-build"))
	t.Setenv("GOROOT", runtime.GOROOT())
	t.Setenv("GOOS", runtime.GOOS)
	t.Setenv("GOARCH", runtime.GOARCH)
	t.Setenv("I3_SYNTHETIC_WORKBENCH_SECRET", "workbench-canary")
	t.Setenv("I3_SYNTHETIC_PROJECT_SECRET", "project-canary")
	t.Setenv("GOAUTH", "synthetic-auth-canary")
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	// 使用仓库自带的良性夹具核对宿主工具链的子进程环境。
	report, err := p.testBacklogSource(t.Context(), "run", map[string]string{
		"go.mod": "module example.com/childenv\n\ngo 1.22\n",
		"env_test.go": `package childenv

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestChildEnvironment(t *testing.T) {
	for _, key := range []string{"I3_SYNTHETIC_WORKBENCH_SECRET", "I3_SYNTHETIC_PROJECT_SECRET", "GOAUTH"} {
		if _, exists := os.LookupEnv(key); exists {
			t.Errorf("unexpected inherited variable: %s", key)
		}
	}
	work, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	work, err = filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Dir(work)
	seen := map[string]bool{}
	for _, key := range []string{"HOME", "TMPDIR", "GOMODCACHE"} {
		dir := os.Getenv(key)
		resolved, err := filepath.EvalSymlinks(dir)
		if !filepath.IsAbs(dir) || err != nil || filepath.Dir(resolved) != private || seen[resolved] {
			t.Errorf("%s must be a separate directory under the run root", key)
		}
		seen[resolved] = true
	}
	tmp, err := os.CreateTemp(os.TempDir(), "canary-")
	if err != nil {
		t.Fatal(err)
	}
	tmp.Close()
	if filepath.Dir(tmp.Name()) != os.Getenv("TMPDIR") {
		t.Error("child temporary file escaped TMPDIR")
	}
	if os.Getenv("PATH") == "" || os.Getenv("GOROOT") == "" ||
		os.Getenv("GOOS") != runtime.GOOS || os.Getenv("GOARCH") != runtime.GOARCH ||
		filepath.Base(os.Getenv("GOCACHE")) != "go-build" {
		t.Error("required toolchain configuration was lost")
	}
}
`,
	}, runBacklogTestOnHost)
	if err != nil {
		t.Fatal(err)
	}
	if report.Error != "" || len(report.Cases) != 1 || report.Cases[0].Status != "passed" {
		t.Fatalf("synthetic child environment test failed: %s (%+v)", report.Error, report.Cases)
	}
}

func TestBuildBacklogSourceRegistersReproducibleLinuxBinary(t *testing.T) {
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "arm64")
	t.Setenv("GOCACHEPROG", filepath.Join(t.TempDir(), "cache-program-canary"))
	p := &Pipeline{Store: artifacts.New(t.TempDir())}
	files := map[string]string{
		"go.mod":              "module example.com/buildenv\n\ngo 1.22\n",
		domain.GoServiceEntry: "package main\nfunc main() {}\n",
	}
	digest, err := p.BuildBacklogSource(t.Context(), "first-run", files)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := p.Store.Get(digest)
	if err != nil {
		t.Fatal(err)
	}
	if arch, err := backlogBinaryArch(binary); err != nil || arch != "arm64" {
		t.Fatalf("stored binary target = %q, %v, want Linux arm64", arch, err)
	}
	if retry, err := p.BuildBacklogSource(t.Context(), "another-run", files); err != nil || retry != digest {
		t.Fatalf("rebuilt digest = %q, %v, want %q", retry, err, digest)
	}
}
