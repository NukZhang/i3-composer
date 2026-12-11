package builder

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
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
