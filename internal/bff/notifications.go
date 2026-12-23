package bff

import (
	"net/http"
	"net/url"
	"sort"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type notification struct {
	ID                string          `json:"id"`
	At                string          `json:"at"`
	Type              string          `json:"type"`
	Text              string          `json:"text"`
	Unit              string          `json:"unit"`
	Href              string          `json:"href,omitempty"`
	Receipt           *backlogReceipt `json:"receipt,omitempty"`
	seq               int
	backlogRun        *store.BacklogRun
	backlogProjection *backlogReceiptProjection
}

// notifications 从账本挑出人需要知道的变化。重读、重放和多个订阅者共用同一终态回执。
func (s *Server) notifications(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	ctx := r.Context()
	registry, _, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return err
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	out := []notification{}
	for _, unit := range units.Units {
		if checkProjectAccess(pv, unit.Proj, c, false) != nil {
			continue
		}
		facts, err := s.Log.Load(ctx, unit.ID)
		if err != nil {
			return err
		}
		for _, fact := range facts {
			switch fact.Type {
			case store.FactItemPublished, store.FactItemBlocked, store.FactTagCreated,
				store.FactDeploySucceeded, store.FactSvcVerified:
				out = append(out, factNotification(unit.ID, unit.Name+" · ", fact))
			}
		}
		if unit.Kind == domain.KindPBC.String() {
			// 兼容登记与执行共用主账本的单元。
			if unit.ID == unitsLog {
				facts = registry
			}
			out, err = appendBacklogReceipts(out, unit, registry, facts)
			if err != nil {
				return err
			}
		}
	}
	agentFacts, err := s.Log.Load(ctx, agentsLog)
	if err != nil {
		return err
	}
	for _, fact := range agentFacts {
		switch fact.Type {
		case store.FactAgentPublish, store.FactAgentRollout, store.FactAgentRollback:
			out = append(out, factNotification(agentsLog, "", fact))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.At != b.At {
			return a.At > b.At
		}
		if a.Unit != b.Unit {
			return a.Unit < b.Unit
		}
		if a.seq != b.seq {
			return a.seq > b.seq
		}
		return a.ID < b.ID
	})
	if len(out) > 60 {
		out = out[:60]
	}
	// 只对最终返回的回执核对证据。同单元的回执共享一次输入预检。
	for i := range out {
		note := &out[i]
		if note.backlogRun != nil {
			if err := s.completeBacklogReceipt(note); err != nil {
				return err
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": out})
	return nil
}

func factNotification(unit, prefix string, fact store.Fact) notification {
	return notification{ID: "fact/" + url.PathEscape(unit) + "/" + fact.Hash, At: fact.At, Type: fact.Type,
		Text: prefix + factSummary(fact), Unit: unit, seq: fact.Seq}
}
