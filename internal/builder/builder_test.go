package builder

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildPackageForTargetELFArch(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}

	files := []File{
		{Path: "go.mod", Content: "module example.com/crossdemo\n\ngo 1.22\n"},
		{Path: "main.go", Content: "package main\nfunc main() {}\n"},
	}

	cases := []struct {
		name        string
		goarch      string
		wantMachine uint16
	}{
		{name: "linux_amd64", goarch: "amd64", wantMachine: 0x003e},
		{name: "linux_arm64", goarch: "arm64", wantMachine: 0x00b7},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Materialize(dir, files); err != nil {
				t.Fatalf("Materialize failed: %v", err)
			}
			res, err := BuildPackageForTarget(context.Background(), dir, ".", "linux", tc.goarch)
			if err != nil {
				t.Fatalf("BuildPackageForTarget(%s) failed: %v", tc.goarch, err)
			}
			if res.Binary != filepath.Join(dir, "app.bin") {
				t.Fatalf("unexpected binary path: %s", res.Binary)
			}
			raw, err := os.ReadFile(res.Binary)
			if err != nil {
				t.Fatalf("ReadFile failed: %v", err)
			}
			if len(raw) < 20 || raw[0] != 0x7f || raw[1] != 'E' || raw[2] != 'L' || raw[3] != 'F' {
				t.Fatalf("expected ELF header, got %x", raw[:min(len(raw), 20)])
			}
			if raw[4] != 2 || raw[5] != 1 {
				t.Fatalf("expected 64-bit little-endian ELF, got class=%d data=%d", raw[4], raw[5])
			}
			gotMachine := binary.LittleEndian.Uint16(raw[18:20])
			if gotMachine != tc.wantMachine {
				t.Fatalf("expected e_machine=0x%04x, got 0x%04x", tc.wantMachine, gotMachine)
			}
			sum, err := sha256File(res.Binary)
			if err != nil {
				t.Fatal(err)
			}
			if res.Digest != "sha256:"+sum {
				t.Fatalf("digest mismatch: got %s want sha256:%s", res.Digest, sum)
			}
		})
	}
}

func TestBuildEnvOfflineGoModCache(t *testing.T) {
	t.Run("reuses existing I3_GO_MODCACHE and stays compatible with stdlib build", func(t *testing.T) {
		cacheDir := t.TempDir()
		if err := os.Chmod(cacheDir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(cacheDir, 0o755) })

		t.Setenv("I3_GO_MODCACHE", cacheDir)
		t.Setenv("GOMODCACHE", "/should/be/overridden")
		if got := OfflineGoModCache(); got != cacheDir {
			t.Fatalf("OfflineGoModCache() = %q, want %q", got, cacheDir)
		}
		env := buildEnv()
		if !slices.Contains(env, "GOMODCACHE="+cacheDir) ||
			!slices.Contains(env, "GOPROXY=off") ||
			!slices.Contains(env, "GOSUMDB=off") ||
			!slices.Contains(env, "CGO_ENABLED=0") {
			t.Fatalf("unexpected buildEnv: %v", env)
		}
		for _, kv := range env {
			if strings.HasPrefix(kv, "GOMODCACHE=") && kv != "GOMODCACHE="+cacheDir {
				t.Fatalf("duplicate or stale GOMODCACHE in env: %s", kv)
			}
		}

		if _, err := exec.LookPath("go"); err != nil {
			return
		}
		dir := t.TempDir()
		if err := Materialize(dir, []File{
			{Path: "go.mod", Content: "module example.com/stdonly\n\ngo 1.22\n"},
			{Path: "main.go", Content: "package main\nfunc main() {}\n"},
			{Path: "main_test.go", Content: "package main\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := Build(context.Background(), dir); err != nil {
			t.Fatalf("stdlib Build with read-only I3_GO_MODCACHE failed: %v", err)
		}
		tr, err := Test(context.Background(), dir)
		if err != nil || tr.Pass != 1 || tr.Total != 1 {
			t.Fatalf("stdlib Test with read-only I3_GO_MODCACHE = %+v, %v", tr, err)
		}
	})

	t.Run("ignores missing I3_GO_MODCACHE", func(t *testing.T) {
		t.Setenv("I3_GO_MODCACHE", filepath.Join(t.TempDir(), "does-not-exist"))
		if got := OfflineGoModCache(); got != "" {
			t.Fatalf("OfflineGoModCache() = %q, want empty", got)
		}
	})
}
