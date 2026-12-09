package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

const FactBacklogRunCommitted = "backlog.run.committed"

const backlogCommitEvidenceVersion = 1

type BacklogCommitFile struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

type BacklogCommitArtifact struct {
	CommitID     string              `json:"commitId"`
	CodeTreeSHA  string              `json:"codeTreeSha"`
	BundleDigest string              `json:"bundleDigest"`
	Files        []BacklogCommitFile `json:"files"`
	// 执行证据来自同一轮接受的检查和测试事实。旧记录缺字段时保持为空。
	Commands []BacklogCommand `json:"commands,omitempty"`
	// 只有私有领取已核验的试点可以回传容器实际读出的 HEAD。
	WorktreeBaseSHA string `json:"worktreeBaseSha,omitempty"`
	// TestLogDigest 与同轮测试报告一致，把「测试结果」绑进提交包，
	// 避免事后拿另一轮的报告顶替。
	TestLogDigest string `json:"testLogDigest,omitempty"`
}

// BacklogCommand 是一条真实执行过的命令。Stage 取执行阶段
// （check / test / build），Command 是实际调用的命令串。
type BacklogCommand struct {
	Stage   string `json:"stage"`
	Command string `json:"command"`
	Outcome string `json:"outcome,omitempty"`
}

type BacklogCommitChange struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Change string `json:"change"`
}

type BacklogRunCommit struct {
	ID              string                `json:"id"`
	EvidenceVersion int                   `json:"evidenceVersion,omitempty"`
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
	return newBacklogRunCommit(run, base, artifact, backlogCommitEvidenceVersion)
}

func newBacklogRunCommit(run BacklogRun, base BacklogCommitBaseline, artifact BacklogCommitArtifact, evidenceVersion int) (BacklogRunCommit, error) {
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
	if evidenceVersion == backlogCommitEvidenceVersion {
		commands := run.commitCommands(false)
		if len(artifact.Commands) != 0 && !slices.Equal(artifact.Commands, commands) {
			return BacklogRunCommit{}, errors.New("提交命令与本轮实际执行报告不一致")
		}
		artifact.Commands = commands
		var baseSHA string
		if proof := run.worktreeEvidence; proof != nil && proof.matches(run) {
			// 合成试点从锁定源码生成 Git bundle。产物 ID 只校验同一源码，基线取私有领取的实际 HEAD。
			if proof.BaseSHA != artifact.CommitID {
				return BacklogRunCommit{}, ErrBacklogWorktreeClaim
			}
			baseSHA = proof.BaseSHA
		}
		if artifact.WorktreeBaseSHA != "" && artifact.WorktreeBaseSHA != baseSHA {
			return BacklogRunCommit{}, ErrBacklogWorktreeClaim
		}
		artifact.WorktreeBaseSHA = baseSHA
	}
	artifact.Commands = slices.Clone(artifact.Commands)
	for _, command := range artifact.Commands {
		if strings.TrimSpace(command.Stage) == "" || strings.TrimSpace(command.Command) == "" {
			return BacklogRunCommit{}, errors.New("命令清单存在空的执行阶段或命令")
		}
	}
	if artifact.TestLogDigest != "" && (!backlogCommitDigest.MatchString(artifact.TestLogDigest) ||
		artifact.TestLogDigest != run.TestReport.LogDigest) {
		// 绑进提交的测试结果必须就是本轮已接受的那份报告，不能拿另一轮顶替。
		return BacklogRunCommit{}, errors.New("提交绑定的测试日志与本轮测试报告不一致")
	}
	if artifact.WorktreeBaseSHA != "" && !backlogGitObjectID.MatchString(artifact.WorktreeBaseSHA) {
		return BacklogRunCommit{}, errors.New("worktree 基线不是合法的 Git 对象 ID")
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
	commit := BacklogRunCommit{ID: run.ID, EvidenceVersion: evidenceVersion, Number: treeSHA, TreeSHA: treeSHA, WorkspaceDigest: run.Workspace.Digest,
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

func (run BacklogRun) commitCommands(legacy bool) []BacklogCommand {
	var commands []BacklogCommand
	if !run.checkInherited {
		want := []string{"list", "vet", "build"}
		if !legacy {
			want = append(want, "build")
		}
		if len(run.SourceCheck.Commands) != len(want) {
			return nil
		}
		for i, cmd := range run.SourceCheck.Commands {
			if cmd.Stage != want[i] || strings.TrimSpace(cmd.Command) == "" || (!legacy && cmd.Outcome != "passed") {
				return nil
			}
		}
		commands = slices.Clone(run.SourceCheck.Commands)
	}
	if !run.testsInherited {
		test := run.TestReport
		if strings.TrimSpace(test.TestCommand) == "" || (!legacy && test.TestCommandOutcome != "passed") {
			return nil
		}
		commands = append(commands, BacklogCommand{Stage: "test", Command: test.TestCommand, Outcome: test.TestCommandOutcome})
	}
	return commands
}

// Evidence 把提交证据里门禁要看的部分投影成 domain 的形状（ISS-06）。
//
// 只做搬运，不补默认值：账本里没有的字段投影出来就是空，
// 由 domain.EvidenceGates 判 Unknown。在这里「补一个能看的数字」
// 等于把缺证据洗成通过，正是宪法 II 禁止的那一条。
func (commit BacklogRunCommit) Evidence() domain.CommitEvidence {
	commands := make([]domain.CommitCommand, 0, len(commit.Artifact.Commands))
	for _, command := range commit.Artifact.Commands {
		commands = append(commands, domain.CommitCommand{Stage: command.Stage, Command: command.Command})
	}
	return domain.CommitEvidence{
		Files:           len(commit.Artifact.Files),
		ChangeStatus:    commit.ChangeStatus,
		Commands:        commands,
		WorktreeBaseSHA: commit.Artifact.WorktreeBaseSHA,
		TestLogDigest:   commit.Artifact.TestLogDigest,
	}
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
