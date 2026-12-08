package store

import (
	"strings"
	"testing"
)

// ISS-06：提交证据里新增的三项都要能被账本接受与重放，且缺失时不会被
// 回填成假值——空就是空，由门禁判 Unknown。
func TestBacklogCommitCarriesCommandAndTestEvidence(t *testing.T) {
	run := backlogCommitRun()
	artifact := backlogCommitTestArtifact()
	artifact.Commands = []BacklogCommand{{Stage: "check", Command: "go vet ./..."}, {Stage: "test", Command: "go test -json ./..."}}
	// 命令清单里的测试命令与本轮报告不同源时就该被拒：门禁以它证明「跑了什么」。
	artifact.TestLogDigest = run.TestReport.LogDigest
	artifact.WorktreeBaseSHA = strings.Repeat("7", 40)
	commit, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact)
	if err != nil {
		t.Fatal(err)
	}
	if len(commit.Artifact.Commands) != 2 || commit.Artifact.TestLogDigest != run.TestReport.LogDigest ||
		commit.Artifact.WorktreeBaseSHA != artifact.WorktreeBaseSHA {
		t.Fatalf("证据没有进入提交事实：%+v", commit.Artifact)
	}

	// 旧账本形状：三项都为空也能构造，而且不会被补成占位值。
	legacy, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, backlogCommitTestArtifact())
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Artifact.Commands != nil || legacy.Artifact.TestLogDigest != "" || legacy.Artifact.WorktreeBaseSHA != "" {
		t.Fatalf("缺失的证据不能被补默认值：%+v", legacy.Artifact)
	}
	if got := legacy.Evidence(); got.TestLogDigest != "" || got.WorktreeBaseSHA != "" || len(got.Commands) != 0 ||
		got.Files != len(legacy.Artifact.Files) || got.ChangeStatus != legacy.ChangeStatus {
		t.Fatalf("投影不能给缺失项造值：%+v", got)
	}

	// 有证据时投影如实带出，命令与测试两项与账本一致。
	if got := commit.Evidence(); len(got.Commands) != 2 || got.Commands[1].Stage != "test" ||
		got.TestLogDigest != run.TestReport.LogDigest || got.WorktreeBaseSHA != artifact.WorktreeBaseSHA {
		t.Fatalf("投影与账本不一致：%+v", got)
	}
}

func TestBacklogCommitRejectsInconsistentEvidence(t *testing.T) {
	run := backlogCommitRun()
	for name, edit := range map[string]func(*BacklogCommitArtifact){
		"命令缺阶段":          func(a *BacklogCommitArtifact) { a.Commands = []BacklogCommand{{Command: "go build"}} },
		"命令缺正文":          func(a *BacklogCommitArtifact) { a.Commands = []BacklogCommand{{Stage: "check"}} },
		"测试日志来自别的轮":      func(a *BacklogCommitArtifact) { a.TestLogDigest = testCommitSHA('0') },
		"测试日志格式非法":       func(a *BacklogCommitArtifact) { a.TestLogDigest = "sha256:short" },
		"worktree 基线非对象": func(a *BacklogCommitArtifact) { a.WorktreeBaseSHA = "not-a-sha" },
	} {
		t.Run(name, func(t *testing.T) {
			artifact := backlogCommitTestArtifact()
			edit(&artifact)
			if _, err := NewBacklogRunCommit(run, BacklogCommitBaseline{}, artifact); err == nil {
				t.Fatal("不自洽的证据不能进入提交事实")
			}
		})
	}
}
