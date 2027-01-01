package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) securityPolicy(ctx context.Context, proj string) (domain.SecurityGatePolicy, error) {
	facts, err := s.Log.Load(ctx, store.OpsLog)
	if err != nil {
		return domain.SecurityGatePolicy{}, err
	}
	policies := store.ProjectSecurityPolicy(facts)
	if p, ok := policies[proj]; ok {
		return p, nil
	}
	return policies[""], nil
}
func (s *Server) opsSecurityPolicy(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	write := r.Method == "PUT"
	proj := strings.TrimSpace(r.URL.Query().Get("projectId"))
	p := domain.DefaultSecurityPolicy()
	if write {
		if err := opsAdminRole(c); err != nil {
			return err
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil {
			return errBadRequest
		}
		proj = strings.TrimSpace(p.ProjectID)
		p.ProjectID = proj
		for i := range p.Waivers {
			p.Waivers[i].ApprovedBy = string(c.Role)
		}
		if err := domain.ValidateSecurityPolicy(p); err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
	}
	if proj != "" {
		pv, err := s.loadProjects(r.Context())
		if err != nil {
			return err
		}
		if err = checkProjectAccess(pv, proj, c, write); err != nil {
			return err
		}
	}
	if write {
		if _, err := s.Log.Append(r.Context(), store.OpsLog, store.FactOpsSecurityPolicyUpdated, string(c.Role), p); err != nil {
			return err
		}
		s.publish(store.OpsLog, store.FactOpsSecurityPolicyUpdated, map[string]any{"projectId": proj})
	} else {
		var err error
		p, err = s.securityPolicy(r.Context(), proj)
		if err != nil {
			return err
		}
	}
	writeJSON(w, 200, p)
	return nil
}

func (s *Server) verificationGates(ctx context.Context, v *store.View, proj, commit string) []domain.Gate {
	ad, files := pipeline.VerificationInputs(v)
	events, outbox := pipeline.DaprRequirements(ad, files)
	// 旧验证链没有此类事实，不能给已验收的历史提交追加准入要求。
	// 新 Activity 即使工具离线也会落 unknown，此时按发布声明强制核对。
	ev := v.ContractDaprByCommit[commit]
	contract := domain.ContractDaprGate(ev, ev != nil && (len(events) > 0 || outbox))
	p, err := s.securityPolicy(ctx, proj)
	if err != nil {
		return []domain.Gate{contract, {Key: "security", Label: "安全扫描", Detail: "判不了：策略读取失败", Unknown: true}}
	}
	return []domain.Gate{contract, domain.SecurityScanGate(v.SecurityScansByCommit[commit], p, time.Now().UTC().Format(time.RFC3339Nano))}
}

func (s *Server) collectVerification(ctx context.Context, v *store.View, actor string, security bool, scanners []string) (any, error) {
	ad, files := pipeline.VerificationInputs(v)
	commit := v.Commits[0].No
	typ := store.FactContractDaprVerified
	var payload any
	if security {
		typ = store.FactSecurityScanRun
		scan := pipeline.ScanSecurity(ctx, files, scanners...)
		scan.Commit = commit
		scan.Unit = v.PBC
		// 离线或只重跑某一个工具时，不得清掉同一提交已有的阻断项。
		if old := v.SecurityScansByCommit[commit]; old != nil {
			scan.RetainUnverified(old)
		}
		payload = scan
	} else {
		instance, _ := s.findPBCTestRuntime(v.PBC, v)
		ev := pipeline.OpenAPIContract(ctx, instance.URL, files, ad)
		ev.Commit = commit
		pipeline.VerifyDapr(ctx, v.PBC, commit, files, ad, &ev)
		if old := v.ContractDaprByCommit[commit]; old != nil && old.OpenAPI == "failed" && ev.OpenAPI == "unknown" {
			ev.Missing, ev.Extra, ev.SchemaDrifts = old.Missing, old.Extra, old.SchemaDrifts
		}
		payload = ev
	}
	if _, err := s.Log.Append(ctx, v.PBC, typ, actor, payload, store.AppendCondition{AfterSeq: v.Seq}); err != nil {
		return nil, err
	}
	s.publish(v.PBC, typ, map[string]any{"commit": commit})
	return payload, nil
}
func (s *Server) verifyEvidence(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	id := r.PathValue("id")
	unit, err := s.registeredUnit(r.Context(), id)
	if err != nil {
		return err
	}
	if domain.ParseKind(unit.Kind) != domain.KindPBC {
		return errBadRequest
	}
	v, err := s.load(r, id)
	if err != nil {
		return err
	}
	if len(v.Commits) == 0 {
		return errBadRequest
	}
	security := strings.HasSuffix(r.URL.Path, "/security")
	head := v.Commits[0].No
	if r.Method == "GET" {
		commit := r.URL.Query().Get("commit")
		if commit == "" {
			commit = head
		}
		if security {
			result := v.SecurityScansByCommit[commit]
			if result == nil {
				return errNotFound
			}
			writeJSON(w, 200, result)
		} else {
			result := v.ContractDaprByCommit[commit]
			if result == nil {
				return errNotFound
			}
			writeJSON(w, 200, result)
		}
		return nil
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	var in struct {
		Commit                        string
		Scanners                      []string
		CheckOpenAPI, CheckDaprPubSub *bool
	}
	if r.ContentLength != 0 && json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
		return errBadRequest
	}
	if in.Commit != "" && in.Commit != head {
		return fmt.Errorf("%w：仅可验证 HEAD", errBadRequest)
	}
	// 联合门禁必须完整重测，不能用跳过一项的请求覆盖失败证据。
	if security {
		for _, tool := range in.Scanners {
			if tool != "trivy" && tool != "semgrep" {
				return errBadRequest
			}
		}
	} else if in.CheckOpenAPI != nil && !*in.CheckOpenAPI || in.CheckDaprPubSub != nil && !*in.CheckDaprPubSub {
		return fmt.Errorf("%w：需要完整契约与消息验证", errBadRequest)
	}
	result, err := s.collectVerification(r.Context(), v, string(c.Role), security, in.Scanners)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, result)
	return nil
}
