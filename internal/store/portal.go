package store

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type PortalView struct {
	DeletedIDs []string                    `json:"-"`
	Redirects  []domain.LegacyRedirectRule `json:"redirects"`
	Context    domain.NonProdTestContext   `json:"testContext"`
}

// 每个项目环境独立账本，全量重放，不写入单元 checkpoint 或发布索引。
func ProjectPortal(facts []Fact) (PortalView, error) {
	v := PortalView{Redirects: []domain.LegacyRedirectRule{}, Context: domain.NonProdTestContext{Presets: []domain.NonProdContextPreset{}}}
	deleted := map[string]bool{}
	byID := map[string]domain.LegacyRedirectRule{}
	for _, f := range facts {
		switch f.Type {
		case FactPortalRedirectUpserted, FactPortalRedirectDeleted:
			var r domain.LegacyRedirectRule
			if err := json.Unmarshal(f.Payload, &r); err != nil {
				return PortalView{}, err
			}
			if f.Type == FactPortalRedirectDeleted {
				delete(byID, r.ID)
				deleted[r.ID] = true
			} else {
				byID[r.ID] = r
				delete(deleted, r.ID)
			}
		case FactNonProdContextUpdated:
			var c domain.NonProdTestContext
			if err := json.Unmarshal(f.Payload, &c); err != nil {
				return PortalView{}, err
			}
			v.Context = c
		}
	}
	for id := range deleted {
		v.DeletedIDs = append(v.DeletedIDs, id)
	}
	slices.Sort(v.DeletedIDs)
	for _, r := range byID {
		v.Redirects = append(v.Redirects, r)
	}
	slices.SortFunc(v.Redirects, func(a, b domain.LegacyRedirectRule) int { return strings.Compare(a.ID, b.ID) })
	return v, nil
}
