package gitwt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveUnitRemovesWorktreesBareRepoAndReleasesLock(t *testing.T) {
	base := t.TempDir()
	mgr := NewManager(base)

	bareDir := filepath.Join(base, "git-repos", "u-del.git")
	wtDir := filepath.Join(base, "worktrees", "u-del", "S-1")
	keepBare := filepath.Join(base, "git-repos", "u-keep.git")
	for _, d := range []string{bareDir, wtDir, keepBare} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "marker"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := mgr.RemoveUnit("u-del"); err != nil {
		t.Fatalf("RemoveUnit failed: %v", err)
	}
	// 幂等再次调用不报错。
	if err := mgr.RemoveUnit("u-del"); err != nil {
		t.Fatalf("second RemoveUnit should be idempotent: %v", err)
	}
	if _, err := os.Stat(bareDir); !os.IsNotExist(err) {
		t.Fatalf("bare repo should be removed")
	}
	if _, err := os.Stat(filepath.Join(base, "worktrees", "u-del")); !os.IsNotExist(err) {
		t.Fatalf("worktrees dir should be removed")
	}
	if _, err := os.Stat(keepBare); err != nil {
		t.Fatalf("unrelated u-keep bare repo should remain intact: %v", err)
	}
	mgr.mu.Lock()
	leftLocks := len(mgr.unitLocks)
	mgr.mu.Unlock()
	if leftLocks != 0 {
		t.Fatalf("unitLocks entry should be released, got %d", leftLocks)
	}
}
