package store

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

const (
	BacklogTaskGeneration = "backlog-generation"
	BacklogTaskCode       = "code-execution"
	BacklogTaskContractV1 = 1
)

var taskSnapshotDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// BacklogTaskContract 补齐预约的执行口径。项目、PBC 与输入快照沿用同一预约的锁定字段。
type BacklogTaskContract struct {
	Type              string   `json:"type"`
	Goal              string   `json:"goal"`
	SuccessCriteria   []string `json:"successCriteria"`
	RiskLevel         string   `json:"riskLevel"`
	ExecutionStrategy string   `json:"executionStrategy"`
}

type BacklogTaskFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func BacklogInputKinds() []string {
	return []string{"brd", "prd", "ad", "at", "proto"}
}

func NewBacklogGenerationTask() *BacklogTaskContract {
	return &BacklogTaskContract{
		Type: BacklogTaskGeneration, Goal: "从锁定输入生成可确认的 Backlog 草稿",
		SuccessCriteria: []string{"生成与锁定输入关联的 Story、Task、验收用例与待确认项"},
		RiskLevel:       "low", ExecutionStrategy: "locked-inputs-draft",
	}
}

func NewBacklogCodeTask(criteria []string) *BacklogTaskContract {
	return &BacklogTaskContract{
		Type: BacklogTaskCode, Goal: "在选定的非生产环境跑通已确认的 Backlog 范围",
		SuccessCriteria: slices.Clone(criteria), RiskLevel: "medium", ExecutionStrategy: "isolated-nonproduction",
	}
}

func (task *BacklogTaskContract) equal(other *BacklogTaskContract) bool {
	if task == nil || other == nil {
		return task == other
	}
	return task.Type == other.Type && task.Goal == other.Goal && slices.Equal(task.SuccessCriteria, other.SuccessCriteria) &&
		task.RiskLevel == other.RiskLevel && task.ExecutionStrategy == other.ExecutionStrategy
}

func (task *BacklogTaskContract) validate(version int, expected string) []BacklogTaskFieldError {
	if version != 0 && version != BacklogTaskContractV1 {
		return []BacklogTaskFieldError{{"taskContractVersion", "无法识别任务契约版本"}}
	}
	if task == nil {
		return []BacklogTaskFieldError{{"taskContract", "缺少任务契约"}}
	}
	var issues []BacklogTaskFieldError
	if task.Type != expected {
		issues = append(issues, BacklogTaskFieldError{"type", "任务类型与预约入口不符"})
	}
	if strings.TrimSpace(task.Goal) == "" {
		issues = append(issues, BacklogTaskFieldError{"goal", "必须提供任务目标"})
	}
	if len(task.SuccessCriteria) == 0 || slices.ContainsFunc(task.SuccessCriteria, func(item string) bool {
		return strings.TrimSpace(item) == ""
	}) {
		issues = append(issues, BacklogTaskFieldError{"successCriteria", "必须提供非空的成功判据"})
	}
	risk, strategy := "low", "locked-inputs-draft"
	if expected == BacklogTaskCode {
		risk, strategy = "medium", "isolated-nonproduction"
	}
	if task.RiskLevel != risk {
		issues = append(issues, BacklogTaskFieldError{"riskLevel", "缺少此任务类型要求的风险级，或风险级不匹配"})
	}
	if task.ExecutionStrategy != strategy {
		issues = append(issues, BacklogTaskFieldError{"executionStrategy", "缺少此任务类型要求的执行策略，或策略不匹配"})
	}
	return issues
}

func validateBacklogTaskInputs(snapshot BacklogSnapshot) []BacklogTaskFieldError {
	var issues []BacklogTaskFieldError
	if strings.TrimSpace(snapshot.ProjectID) == "" || strings.TrimSpace(snapshot.UnitID) == "" || snapshot.RegistrySeq < 1 {
		issues = append(issues, BacklogTaskFieldError{"scope", "需要核对项目、PBC 与单元登记序号"})
	}
	if snapshot.Seq < 1 || !taskSnapshotDigest.MatchString(snapshot.Hash) {
		issues = append(issues, BacklogTaskFieldError{"snapshot", "缺少锁定快照序号或有效哈希"})
	}
	seen := make(map[string]BacklogInputPin, len(snapshot.Pins))
	kinds := BacklogInputKinds()
	for _, pin := range snapshot.Pins {
		if _, exists := seen[pin.Kind]; exists || !slices.Contains(kinds, pin.Kind) {
			issues = append(issues, BacklogTaskFieldError{"inputs." + pin.Kind, "输入类型不受支持或重复"})
		}
		seen[pin.Kind] = pin
	}
	for _, kind := range kinds {
		pin := seen[kind]
		if strings.TrimSpace(pin.Version) == "" || strings.TrimSpace(pin.Format) == "" ||
			pin.SourceSeq < 1 || !taskSnapshotDigest.MatchString(pin.SourceHash) || !taskSnapshotDigest.MatchString(pin.Digest) {
			issues = append(issues, BacklogTaskFieldError{"inputs." + kind, "缺少版本、格式、来源或内容摘要"})
		}
	}
	return issues
}

func (request BacklogGenerationRequest) TaskErrors(snapshot BacklogSnapshot) []BacklogTaskFieldError {
	issues := request.TaskContract.validate(request.TaskContractVersion, BacklogTaskGeneration)
	if snapshot.ProjectID != request.ProjectID || snapshot.UnitID != request.UnitID || snapshot.RegistrySeq != request.RegistrySeq ||
		snapshot.Seq != request.SnapshotSeq || snapshot.Hash != request.SnapshotHash {
		return append(issues, BacklogTaskFieldError{"snapshot", "预约与锁定快照的归属或版本不一致"})
	}
	return append(issues, validateBacklogTaskInputs(snapshot)...)
}

func (request BacklogRunRequest) TaskErrors() []BacklogTaskFieldError {
	issues := request.TaskContract.validate(request.TaskContractVersion, BacklogTaskCode)
	snapshot := BacklogSnapshot{
		BacklogSnapshotPins: BacklogSnapshotPins{
			ProjectID: request.ProjectID, UnitID: request.UnitID, RegistrySeq: request.RegistrySeq, Pins: request.Inputs,
		},
		Seq: request.SnapshotSeq, Hash: request.SnapshotHash,
	}
	issues = append(issues, validateBacklogTaskInputs(snapshot)...)
	if request.GenerationID == "" || request.ConfirmationSeq < 1 || len(request.IncludedStoryIDs) == 0 {
		issues = append(issues, BacklogTaskFieldError{"backlog", "缺少已确认 Backlog 或本轮 Story 范围"})
	}
	if request.Environment != "dev" && request.Environment != "test" {
		issues = append(issues, BacklogTaskFieldError{"environment", "只能在已选定的开发或测试环境执行"})
	}
	return issues
}

func (issue BacklogTaskFieldError) Error() string {
	return fmt.Sprintf("%s：%s", issue.Field, issue.Message)
}

// TaskContractRequired 保留旧预约回放，显式版本保证新预约丢失契约时不会误走兼容路径。
func (request BacklogGenerationRequest) TaskContractRequired() bool {
	return request.TaskContractVersion != 0 || request.TaskContract != nil
}

func (request BacklogRunRequest) TaskContractRequired() bool {
	return request.TaskContractVersion != 0 || request.TaskContract != nil
}

// ConfirmedDraft 从原确认序号回放，不能把后来确认的同一草稿替换到旧执行中。
func (request BacklogRunRequest) ConfirmedDraft(registryLog string, registry, facts []Fact) (*domain.BacklogDraft, error) {
	jobs, err := ProjectBacklogGenerations(request.ProjectID, request.UnitID, registryLog, registry, UpTo(facts, request.ConfirmationSeq))
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if job.ID == request.GenerationID && job.Confirmed == request.ConfirmationSeq &&
			job.SnapshotSeq == request.SnapshotSeq && job.SnapshotHash == request.SnapshotHash && job.RegistrySeq == request.RegistrySeq {
			if request.TaskContractRequired() && (job.ConfirmedSnapshot == nil ||
				job.ConfirmedSnapshot.Seq != request.SnapshotSeq || job.ConfirmedSnapshot.Hash != request.SnapshotHash) {
				return nil, nil
			}
			return job.ConfirmedDraft, nil
		}
	}
	return nil, nil
}

// TaskEvidence 在发起和重放时检查同一份双账本凭据，排列完整的字段不能替代事实。
func (request BacklogRunRequest) TaskEvidence(registryLog string, registry, facts []Fact) ([]BacklogTaskFieldError, error) {
	if issues := request.TaskErrors(); len(issues) > 0 {
		return issues, nil
	}
	locked, err := ProjectBacklogSnapshots(Unit{ID: request.UnitID, Proj: request.ProjectID}, registryLog, registry, facts)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(locked, func(snapshot BacklogSnapshot) bool {
		return snapshot.Seq == request.SnapshotSeq && snapshot.Hash == request.SnapshotHash &&
			snapshot.RegistrySeq == request.RegistrySeq && slices.Equal(snapshot.Pins, request.Inputs)
	}) {
		return []BacklogTaskFieldError{{"snapshot", "执行预约的输入与锁定快照不一致"}}, nil
	}
	draft, err := request.ConfirmedDraft(registryLog, registry, facts)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return []BacklogTaskFieldError{{"confirmationSeq", "无法核对执行预约的 Backlog 确认版本"}}, nil
	}
	scope, err := domain.ResolveBacklogExecutionScope(*draft, request.ExcludedStoryIDs)
	if err != nil {
		return []BacklogTaskFieldError{{"excludedStoryIds", err.Error()}}, nil
	}
	if !slices.Equal(request.IncludedStoryIDs, scope.IncludedStoryIDs) ||
		!slices.Equal(request.AutomaticTestIDs, scope.AutomaticTestIDs) || !slices.Equal(request.ManualTestIDs, scope.ManualTestIDs) {
		return []BacklogTaskFieldError{{"backlog", "Story 或验收用例范围与锁定确认版本不一致"}}, nil
	}
	return nil, nil
}
