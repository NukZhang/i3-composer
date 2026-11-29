package store

import (
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// AgentTraffic 只来源于发布、放量、回滚和撤下事实，与工作区的编排和评测版本分开。
type AgentTraffic struct {
	Candidate *AgentPublication `json:"candidate,omitempty"`
	Previous  *AgentPublication `json:"previous,omitempty"`
	Percent   int               `json:"percent"`
	PolicySeq int               `json:"policySeq"`
	history   map[string]*AgentPublication
}

// AgentPublication 通过发布序号定位当时的定义和构建证据。
type AgentPublication struct {
	Version    string        `json:"version"`
	Digest     string        `json:"digest"`
	PublishSeq int           `json:"publishSeq"`
	Runnable   bool          `json:"runnable"`
	Definition *domain.Agent `json:"-"`
}

func (v *AgentsView) publishAgent(a *domain.Agent, ver, digest string, seq int) {
	current := v.Traffic[a.ID]
	release := &AgentPublication{Version: ver, Digest: digest, PublishSeq: seq}
	// 老发布事实可从它之前的定义和构建事实验证。缺少任一证据时只保留发布登记。
	if ver != "" && digest != "" && a.BuiltDigest == digest && domain.AgentDigest(*a) == digest &&
		a.Flow != nil && a.Flow.Valid() == nil && len(a.Flow.ToolsOutside(a.Tools)) == 0 {
		definition := &domain.Agent{
			ID: a.ID, Ver: ver, Digest: digest, Model: a.Model, Prompt: a.Prompt,
			Tools: slices.Clone(a.Tools),
			// 后续编排变更用新指针替换整张图，发布定义继续引用当时的图。
			Flow: a.Flow,
		}
		if a.KB != nil {
			definition.KB = &domain.KB{Libs: slices.Clone(a.KB.Libs), TopK: a.KB.TopK, Thr: a.KB.Thr, Rerank: a.KB.Rerank}
		}
		release.Runnable, release.Definition = true, definition
		if current.history == nil {
			current.history = make(map[string]*AgentPublication)
		}
		current.history[ver] = release
	}
	if old := current.Candidate; old != nil && old.Runnable && old.Digest != digest {
		current.Previous = old
	}
	if current.Previous != nil && current.Previous.Digest == digest {
		current.Previous = nil
	}
	current.Candidate, current.Percent, current.PolicySeq = release, 10, seq
	v.Traffic[a.ID] = current
}

func (v *AgentsView) rollbackAgent(a *domain.Agent, to string, publication, seq int) {
	traffic := v.Traffic[a.ID]
	if publication != 0 && (traffic.Candidate == nil || traffic.Candidate.PublishSeq != publication) {
		return
	}
	// 老回滚只带版本号，从历次已验证发布查找目标，而非从工作区或评测猜测。
	if publication == 0 {
		traffic.Previous = traffic.history[to]
	}
	traffic.Candidate, traffic.Percent, traffic.PolicySeq = nil, 0, seq
	if traffic.Previous != nil && traffic.Previous.Version != to {
		traffic.Previous = nil
	}
	v.Traffic[a.ID] = traffic
	a.Rollout, a.RollbackTo = 0, to
	// 老账本的登记视图保持原样。新回滚在没有可执行上一版时撤下登记。
	if publication != 0 {
		a.Published = traffic.Previous != nil
	}
}
