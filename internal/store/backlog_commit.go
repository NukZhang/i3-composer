package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

const FactBacklogRunCommitted = "backlog.run.committed"

type BacklogCommitFile struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

type BacklogCommitArtifact struct {
	CommitID     string              `json:"commitId"`
	CodeTreeSHA  string              `json:"codeTreeSha"`
	BundleDigest string              `json:"bundleDigest"`
	Files        []BacklogCommitFile `json:"files"`
}

type BacklogCommitChange struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Change string `json:"change"`
}

type BacklogRunCommit struct {
	ID              string                `json:"id"`
	VersionGuarded  bool                  `json:"versionGuarded,omitempty"`
	Number          string                `json:"number"`
	TreeSHA         string                `json:"treeSha"`
	BaseNumber      string                `json:"baseNumber,omitempty"`
	WorkspaceDigest string                `json:"workspaceDigest"`
	SnapshotSeq     int                   `json:"snapshotSeq"`
	SnapshotHash    string                `json:"snapshotHash"`
	ConfirmationSeq int                   `json:"confirmationSeq"`
	Inputs          []BacklogInputPin     `json:"inputs"`
	Artifact        BacklogCommitArtifact `json:"artifact"`
	ChangeStatus    string                `json:"changeStatus"`
	Changes         []BacklogCommitChange `json:"changes"`
}

type BacklogCommitBaseline struct {
	Number string
	Commit *BacklogRunCommit
}

var backlogGitObjectID = regexp.MustCompile(`^[0-9a-f]{40}$`)
var backlogCommitDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// NewBacklogRunCommit 构建一次提交的完整证据。树摘要绑定经过检查的文件和已锁定的输入，
// Git 提交对象 ID 继续单独标识代码。跨次清单只对比已有可信提交树。
func NewBacklogRunCommit(run BacklogRun, base BacklogCommitBaseline, artifact BacklogCommitArtifact) (BacklogRunCommit, error) {
	if run.Status != "running" || run.Workspace == nil || run.SourceCheck == nil || run.TestReport == nil ||
		!backlogCommitDigest.MatchString(run.Workspace.Digest) || !run.SourceCheck.Passed() ||
		run.SourceCheck.WorkspaceDigest != run.Workspace.Digest || run.TestReport.WorkspaceDigest != run.Workspace.Digest ||
		run.TestReport.GenerationID != run.GenerationID || run.TestReport.ConfirmationSeq != run.ConfirmationSeq ||
		!run.AcceptsTestReport(*run.TestReport) {
		return BacklogRunCommit{}, errors.New("提交需要同一代码工作区的检查和通过的验收证据")
	}
	pins := BacklogSnapshot{
		BacklogSnapshotPins: BacklogSnapshotPins{ProjectID: run.ProjectID, UnitID: run.UnitID, RegistrySeq: run.RegistrySeq, Pins: run.Inputs},
		Seq:                 run.SnapshotSeq, Hash: run.SnapshotHash,
	}
	if issues := validateBacklogTaskInputs(pins); len(issues) != 0 {
		return BacklogRunCommit{}, issues[0]
	}
	if !backlogGitObjectID.MatchString(artifact.CommitID) || !backlogGitObjectID.MatchString(artifact.CodeTreeSHA) ||
		!backlogCommitDigest.MatchString(artifact.BundleDigest) || len(artifact.Files) == 0 {
		return BacklogRunCommit{}, errors.New("提交缺少可核对的 Git 对象或制品版本")
	}
	artifact.Files = slices.Clone(artifact.Files)
	slices.SortFunc(artifact.Files, func(a, b BacklogCommitFile) int { return cmp.Compare(a.Path, b.Path) })
	for i, file := range artifact.Files {
		if !fs.ValidPath(file.Path) || file.Path == "." || !backlogCommitDigest.MatchString(file.Digest) ||
			(i > 0 && artifact.Files[i-1].Path == file.Path) {
			return BacklogRunCommit{}, errors.New("提交树存在无法核对的文件引用")
		}
	}
	inputs := slices.Clone(run.Inputs)
	slices.SortFunc(inputs, func(a, b BacklogInputPin) int { return cmp.Compare(a.Kind, b.Kind) })
	encoded, err := json.Marshal(struct {
		Inputs []BacklogInputPin   `json:"inputs"`
		Files  []BacklogCommitFile `json:"files"`
	}{inputs, artifact.Files})
	if err != nil {
		return BacklogRunCommit{}, fmt.Errorf("编码提交树：%w", err)
	}
	treeSHA := artifacts.DigestOf(encoded)
	commit := BacklogRunCommit{ID: run.ID, Number: treeSHA, TreeSHA: treeSHA, WorkspaceDigest: run.Workspace.Digest,
		SnapshotSeq: run.SnapshotSeq, SnapshotHash: run.SnapshotHash, ConfirmationSeq: run.ConfirmationSeq, Inputs: inputs, Artifact: artifact}
	commit.BaseNumber = base.Number
	switch {
	case base.Number == "":
		commit.ChangeStatus = "initial"
		commit.Changes = backlogCommitChanges(nil, &commit)
	case base.Commit == nil:
		// 只有旧包摘要时无法区分未变动、修改与新增。
		commit.ChangeStatus = "unknown"
		commit.Changes = []BacklogCommitChange{}
	default:
		commit.ChangeStatus = "compared"
		commit.Changes = backlogCommitChanges(base.Commit, &commit)
	}
	return commit, nil
}

func (run BacklogRun) commitBaseline() BacklogCommitBaseline {
	if run.CommitEvidence != nil {
		return BacklogCommitBaseline{Number: run.CommitEvidence.Number, Commit: run.CommitEvidence}
	}
	digest := run.StageEvidence("commit")
	if digest == "" && run.Result != nil {
		digest = run.Result.Commit
	}
	return BacklogCommitBaseline{Number: digest}
}

// LatestBacklogRunCommit 用同一登记作用域内已接受的最近提交作为变更基线。
func LatestBacklogRunCommit(runs []BacklogRun, registration int) BacklogCommitBaseline {
	var sequence int
	var base BacklogCommitBaseline
	for _, run := range runs {
		if run.RegistrySeq == registration && run.CommitSeq > sequence {
			base, sequence = run.commitBaseline(), run.CommitSeq
		}
	}
	return base
}

func backlogCommitChanges(base, next *BacklogRunCommit) []BacklogCommitChange {
	oldPins := make(map[string]BacklogInputPin)
	oldFiles := make(map[string]string)
	if base != nil {
		for _, pin := range base.Inputs {
			oldPins[pin.Kind] = pin
		}
		for _, file := range base.Artifact.Files {
			oldFiles[file.Path] = file.Digest
		}
	}
	changes := []BacklogCommitChange{}
	for _, pin := range next.Inputs {
		if previous, ok := oldPins[pin.Kind]; !ok {
			changes = append(changes, BacklogCommitChange{"input", pin.Kind, "added"})
		} else if previous != pin {
			changes = append(changes, BacklogCommitChange{"input", pin.Kind, "modified"})
		}
		delete(oldPins, pin.Kind)
	}
	for _, file := range next.Artifact.Files {
		if previous, ok := oldFiles[file.Path]; !ok {
			changes = append(changes, BacklogCommitChange{"file", file.Path, "added"})
		} else if previous != file.Digest {
			changes = append(changes, BacklogCommitChange{"file", file.Path, "modified"})
		}
		delete(oldFiles, file.Path)
	}
	for kind := range oldPins {
		changes = append(changes, BacklogCommitChange{"input", kind, "deleted"})
	}
	for path := range oldFiles {
		changes = append(changes, BacklogCommitChange{"file", path, "deleted"})
	}
	slices.SortFunc(changes, func(a, b BacklogCommitChange) int {
		if byKind := cmp.Compare(a.Kind, b.Kind); byKind != 0 {
			return byKind
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return changes
}
