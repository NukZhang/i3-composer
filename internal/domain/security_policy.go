package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type SecurityWaiver struct {
	ID         string `json:"id"`
	ScopeUnit  string `json:"scopeUnit,omitempty"`
	Reason     string `json:"reason"`
	ApprovedBy string `json:"approvedBy"`
	ExpiresAt  string `json:"expiresAt"`
}
type SecurityGatePolicy struct {
	ProjectID            string           `json:"projectId,omitempty"`
	BlockSeverities      []string         `json:"blockSeverities"`
	BlockOnSecrets       bool             `json:"blockOnSecrets"`
	BlockOnSemgrepError  bool             `json:"blockOnSemgrepError"`
	RequireScanBeforeTag bool             `json:"requireScanBeforeTag"`
	Waivers              []SecurityWaiver `json:"waivers,omitempty"`
}

func DefaultSecurityPolicy() SecurityGatePolicy {
	return SecurityGatePolicy{BlockSeverities: []string{"CRITICAL"}, BlockOnSecrets: true, BlockOnSemgrepError: true}
}
func ValidateSecurityPolicy(p SecurityGatePolicy) error {
	for _, s := range p.BlockSeverities {
		if !slices.Contains([]string{"CRITICAL", "HIGH", "MEDIUM", "LOW"}, s) {
			return fmt.Errorf("无效的阻断级别 %q", s)
		}
	}
	for _, w := range p.Waivers {
		_, err := time.Parse(time.RFC3339, w.ExpiresAt)
		if err != nil || !strings.HasSuffix(w.ExpiresAt, "Z") || strings.TrimSpace(w.ID) == "" || strings.TrimSpace(w.Reason) == "" || strings.TrimSpace(w.ApprovedBy) == "" {
			return fmt.Errorf("豁免须填写编号、原因、审批人和 RFC3339 UTC 到期时间")
		}
	}
	return nil
}

type SecurityFinding struct {
	Tool     string   `json:"tool"`
	ID       string   `json:"id"`
	Severity string   `json:"severity"`
	Target   string   `json:"target"`
	Line     int      `json:"line,omitempty"`
	Message  string   `json:"message"`
	FixedIn  string   `json:"fixedIn,omitempty"`
	CWE      []string `json:"cwe,omitempty"`
	Waived   bool     `json:"waived,omitempty"`
}
type SecurityScanEvidence struct {
	Commit   string            `json:"commit"`
	Unit     string            `json:"unit"`
	Status   string            `json:"status"`
	Scanners map[string]string `json:"scanners"`
	Findings []SecurityFinding `json:"findings,omitempty"`
	Counts   map[string]int    `json:"counts,omitempty"`
}

// 每次判闸按调用方的时间重新核准，不能沿用扫描日的豁免结论。
func (p SecurityGatePolicy) Waived(f SecurityFinding, unit, now string) bool {
	if f.Tool != "semgrep" && !(f.Tool == "trivy-vuln" && strings.HasPrefix(f.ID, "CVE-")) {
		return false
	}
	at, err := time.Parse(time.RFC3339, now)
	if err != nil {
		return false
	}
	for _, w := range p.Waivers {
		end, err := time.Parse(time.RFC3339, w.ExpiresAt)
		if err == nil && at.Before(end) && w.ID == f.ID && (w.ScopeUnit == "" || w.ScopeUnit == unit) && strings.TrimSpace(w.Reason) != "" && strings.TrimSpace(w.ApprovedBy) != "" {
			return true
		}
	}
	return false
}

type DaprMessageEvidence struct {
	Topic            string `json:"topic"`
	EventID          string `json:"eventId"`
	SpecVersion      string `json:"specversion"`
	Source           string `json:"source"`
	Type             string `json:"type"`
	CloudEventDigest string `json:"cloudEventDigest"`
	OutboxDrained    bool   `json:"outboxDrained"`
	LatencyMS        int64  `json:"latencyMs"`
}
type ContractDaprEvidence struct {
	Commit       string                `json:"commit"`
	OpenAPI      string                `json:"openapi"`
	Status       string                `json:"status"`
	Matched      []string              `json:"matched,omitempty"`
	Missing      []string              `json:"missing,omitempty"`
	Extra        []string              `json:"extra,omitempty"`
	SchemaDrifts []string              `json:"schemaDrifts,omitempty"`
	Messages     []DaprMessageEvidence `json:"messages,omitempty"`
	HasOutbox    bool                  `json:"hasOutbox,omitempty"`
}

// RetainUnverified 保留本次未成功复查的发现，完整扫描后由新证据替代。
func (s *SecurityScanEvidence) RetainUnverified(old *SecurityScanEvidence) {
	type key struct {
		tool, id, target string
		line             int
	}
	seen := map[key]bool{}
	for _, f := range s.Findings {
		seen[key{f.Tool, f.ID, f.Target, f.Line}] = true
	}
	for _, f := range old.Findings {
		tool, _, _ := strings.Cut(f.Tool, "-")
		if s.Scanners[tool] == "completed" || seen[key{f.Tool, f.ID, f.Target, f.Line}] {
			continue
		}
		s.Findings = append(s.Findings, f)
		if s.Counts == nil {
			s.Counts = map[string]int{}
		}
		s.Counts[f.Severity]++
	}
}
