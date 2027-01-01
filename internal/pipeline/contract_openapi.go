package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type apiSchema struct {
	Ref        string `json:"$ref"`
	Required   []string
	Properties map[string]struct{ Type string }
}
type apiOperation struct {
	Responses   map[string]json.RawMessage
	Parameters  []apiParameter
	RequestBody struct {
		Content map[string]struct{ Schema apiSchema }
	}
}
type apiParameter struct {
	Name, In string
	Required bool
}
type apiDocument struct {
	OpenAPI    string
	Paths      map[string]map[string]json.RawMessage
	Components struct{ Schemas map[string]apiSchema }
}

func readAPI(ctx context.Context, base string, files map[string]string) *apiDocument {
	decode := func(data []byte) *apiDocument {
		var doc apiDocument
		if json.Unmarshal(data, &doc) == nil && strings.HasPrefix(doc.OpenAPI, "3.") && doc.Paths != nil {
			return &doc
		}
		return nil
	}
	if base != "" {
		client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for _, path := range []string{"/v3/api-docs", "/openapi.json"} {
			req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(base, "/")+path, nil)
			if err != nil {
				continue
			}
			res, err := client.Do(req)
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
			res.Body.Close()
			if err == nil && res.StatusCode == 200 {
				if doc := decode(data); doc != nil {
					return doc
				}
			}
		}
	}
	for _, path := range []string{"docs/openapi.json", "contracts/openapi.json"} {
		if doc := decode([]byte(files[path])); doc != nil {
			return doc
		}
	}
	return nil
}

// AD 的自由文本摘要不猜测字段。仅比较显式 HTTP 码、Schema 引用及结构化请求约束。
func apiDrifts(doc *apiDocument, a domain.ADAPI, op apiOperation) []string {
	var drift []string
	for _, e := range a.Errors {
		if len(e.Code) == 3 && e.Code[0] >= '1' && e.Code[0] <= '5' && strings.Trim(e.Code, "0123456789") == "" && op.Responses[e.Code] == nil {
			drift = append(drift, "HTTP "+e.Code)
		}
	}
	if len(a.Response) == 3 && strings.Trim(a.Response, "0123456789") == "" && op.Responses[a.Response] == nil {
		drift = append(drift, "HTTP "+a.Response)
	}
	actual := op.RequestBody.Content["application/json"].Schema
	if strings.HasPrefix(a.Schema, "#/components/schemas/") && a.Schema != actual.Ref {
		drift = append(drift, "schema")
	}
	if actual.Ref != "" {
		actual = doc.Components.Schemas[strings.TrimPrefix(actual.Ref, "#/components/schemas/")]
	}
	var want struct {
		apiSchema
		Parameters []apiParameter
	}
	if json.Unmarshal([]byte(a.Request), &want) == nil {
		if want.Required != nil {
			for _, key := range want.Required {
				if !slices.Contains(actual.Required, key) {
					drift = append(drift, "缺少必填 "+key)
				}
			}
			for _, key := range actual.Required {
				if !slices.Contains(want.Required, key) {
					drift = append(drift, "新增必填 "+key)
				}
			}
		}
		for key, p := range want.Properties {
			if v, ok := actual.Properties[key]; !ok || p.Type != "" && v.Type != p.Type {
				drift = append(drift, "字段 "+key)
			}
		}
		for _, p := range want.Parameters {
			if !slices.Contains(op.Parameters, p) {
				drift = append(drift, "参数 "+p.In+"."+p.Name)
			}
		}
	}
	return drift
}

func OpenAPIContract(ctx context.Context, base string, files map[string]string, ad *domain.ADContract) domain.ContractDaprEvidence {
	ev := domain.ContractDaprEvidence{OpenAPI: "unknown", Status: "unknown"}
	if ad == nil || !ad.Confirmed {
		return ev
	}
	doc := readAPI(ctx, base, files)
	if doc == nil {
		return ev
	}
	ops := map[string]apiOperation{}
	for path, methods := range doc.Paths {
		var params []apiParameter
		_ = json.Unmarshal(methods["parameters"], &params)
		for method, b := range methods {
			if !slices.Contains([]string{"get", "post", "put", "delete", "patch", "head", "options", "trace"}, method) {
				continue
			}
			var op apiOperation
			if json.Unmarshal(b, &op) != nil {
				return ev
			}
			op.Parameters = append(op.Parameters, params...)
			ops[strings.ToUpper(method)+" "+path] = op
		}
	}
	for _, a := range ad.APIs {
		key := strings.ToUpper(strings.TrimSpace(a.Method)) + " " + a.Path
		op, ok := ops[key]
		if !ok {
			ev.Missing = append(ev.Missing, key)
			continue
		}
		delete(ops, key)
		ev.Matched = append(ev.Matched, key)
		for _, d := range apiDrifts(doc, a, op) {
			ev.SchemaDrifts = append(ev.SchemaDrifts, key+" "+d)
		}
	}
	for key := range ops {
		ev.Extra = append(ev.Extra, key)
	}
	slices.Sort(ev.Extra)
	slices.Sort(ev.SchemaDrifts)
	ev.OpenAPI = "passed"
	if len(ev.Missing)+len(ev.Extra)+len(ev.SchemaDrifts) > 0 {
		ev.OpenAPI = "failed"
	}
	return ev
}

// 只读 HEAD 锁定版本，不能回退到尚未提交的最新草稿。
func VerificationInputs(v *store.View) (*domain.ADContract, map[string]string) {
	if len(v.Commits) == 0 {
		return nil, nil
	}
	tree := v.Commits[0].Tree
	code, _ := domain.Find(v.Versions, domain.Code, tree[domain.Code])
	ad, _ := domain.Find(v.Versions, domain.AD, tree[domain.AD])
	if ad.Structured == nil || !ad.Structured.Confirmed {
		return nil, code.Files
	}
	return ad.Structured, code.Files
}

// VerificationFacts 在验证 Activity 内执行，结果与验证完成共用同一次账本 CAS。
func (p *Pipeline) VerificationFacts(ctx context.Context, v *store.View) []store.PendingFact {
	head := v.Commits[0]
	ad, files := VerificationInputs(v)
	var facts []store.PendingFact
	if v.ContractDaprByCommit[head.No] == nil {
		base := ""
		if p.Dep != nil {
			if inst, ok := p.Dep.Instance(v.PBC, "test"); ok && inst.BrowserReady && inst.Commit == head.No && inst.Digest == head.Digest {
				base = inst.URL
			}
		}
		ev := OpenAPIContract(ctx, base, files, ad)
		ev.Commit = head.No
		VerifyDapr(ctx, v.PBC, head.No, files, ad, &ev)
		facts = append(facts, store.PendingFact{Type: store.FactContractDaprVerified, Payload: ev})
	}
	if v.SecurityScansByCommit[head.No] == nil {
		scan := ScanSecurity(ctx, files)
		scan.Unit = v.PBC
		scan.Commit = head.No
		facts = append(facts, store.PendingFact{Type: store.FactSecurityScanRun, Payload: scan})
	}
	return facts
}
