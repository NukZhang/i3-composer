package store

import (
	"encoding/json"

	"github.com/zhangkun/i3-composer/internal/domain"
)

type SecurityScanResult = domain.SecurityScanEvidence
type SecurityFinding = domain.SecurityFinding
type DaprMessageEvidence = domain.DaprMessageEvidence
type ContractDaprVerifyResult = domain.ContractDaprEvidence

// 项目配置整份覆盖全局；不同范围各自按账本顺序取最后一版。
func ProjectSecurityPolicy(facts []Fact) map[string]domain.SecurityGatePolicy {
	out := map[string]domain.SecurityGatePolicy{"": domain.DefaultSecurityPolicy()}
	for _, f := range facts {
		if f.Type != FactOpsSecurityPolicyUpdated {
			continue
		}
		p := domain.DefaultSecurityPolicy()
		if json.Unmarshal(f.Payload, &p) == nil && domain.ValidateSecurityPolicy(p) == nil {
			out[p.ProjectID] = p
		}
	}
	return out
}
