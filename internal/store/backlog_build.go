package store

import (
	"encoding/json"
	"errors"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

const FactBacklogRunImageBuilt = "backlog.run.image.built"

type BacklogBuildArtifact struct {
	BinaryDigest string `json:"binaryDigest"`
	ImageRef     string `json:"imageRef"`
	ImageDigest  string `json:"imageDigest"`
	LogDigest    string `json:"logDigest"`
}

type BacklogRunBuild struct {
	ID              string               `json:"id"`
	CommitNumber    string               `json:"commitNumber"`
	TreeSHA         string               `json:"treeSha"`
	WorkspaceDigest string               `json:"workspaceDigest"`
	TestLogDigest   string               `json:"testLogDigest"`
	Artifact        BacklogBuildArtifact `json:"artifact"`
}

// MatchesFiles 核对用于编译的实际字节，避免只用相同的工作区标识作为证明。
func (commit BacklogCommitArtifact) MatchesFiles(files map[string]string) bool {
	if len(files) == 0 || len(commit.Files) != len(files) {
		return false
	}
	for _, file := range commit.Files {
		content, ok := files[file.Path]
		if !ok || artifacts.DigestOf([]byte(content)) != file.Digest {
			return false
		}
	}
	return true
}

// BuildCommit 验证通过的报告仍归属本次提交所用工作区和验收范围。
func (run BacklogRun) BuildCommit() (*BacklogRunCommit, error) {
	commit := run.CommitEvidence
	if run.Status != "running" || commit == nil || run.Workspace == nil || run.SourceCheck == nil || run.TestReport == nil ||
		!run.SourceCheck.Passed() || !run.AcceptsTestReport(*run.TestReport) ||
		commit.WorkspaceDigest != run.Workspace.Digest || run.SourceCheck.WorkspaceDigest != commit.WorkspaceDigest ||
		run.TestReport.WorkspaceDigest != commit.WorkspaceDigest || run.TestReport.GenerationID != run.GenerationID ||
		run.TestReport.ConfirmationSeq != commit.ConfirmationSeq || commit.ConfirmationSeq != run.ConfirmationSeq ||
		!backlogCommitDigest.MatchString(run.TestReport.LogDigest) {
		return nil, errors.New("镜像构建需要同一提交的有效测试报告，请按当前版本重新测试")
	}
	return commit, nil
}

func NewBacklogRunBuild(run BacklogRun, artifact BacklogBuildArtifact) (BacklogRunBuild, error) {
	commit, err := run.BuildCommit()
	if err != nil {
		return BacklogRunBuild{}, err
	}
	if !backlogCommitDigest.MatchString(artifact.BinaryDigest) || !backlogCommitDigest.MatchString(artifact.ImageDigest) ||
		artifact.ImageRef != artifact.ImageDigest || !backlogCommitDigest.MatchString(artifact.LogDigest) {
		return BacklogRunBuild{}, errors.New("缺少可核对的本地镜像地址、镜像或日志摘要")
	}
	return BacklogRunBuild{ID: run.ID, CommitNumber: commit.Number, TreeSHA: commit.TreeSHA,
		WorkspaceDigest: commit.WorkspaceDigest, TestLogDigest: run.TestReport.LogDigest, Artifact: artifact}, nil
}

func (run *BacklogRun) applyImageBuild(fact Fact) error {
	if run.BuildEvidence != nil {
		return nil
	}
	var recorded BacklogRunBuild
	if err := json.Unmarshal(fact.Payload, &recorded); err != nil {
		return err
	}
	expected, err := NewBacklogRunBuild(*run, recorded.Artifact)
	if err != nil || recorded != expected {
		return nil
	}
	run.BuildEvidence = &recorded
	run.recordStage(fact, "build", "passed")
	step := run.timelineSteps["build"]
	step.addEvidence("binary", recorded.Artifact.BinaryDigest)
	run.timelineSteps["build"] = step
	return nil
}
