package pipeline

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestDaprPubSubProbe(t *testing.T) {
	e := domain.ADEvent{Topic: "meter.created", Direction: "pub", Name: "meter.created"}
	raw := `{"specversion":"1.0","time":"2027-01-01T00:00:00Z","datacontenttype":"application/json","topic":"meter.created","source":"pbc-01","type":"meter.created","id":"evt","data":{"eventId":"1","meterId":"m"}}`
	if _, ok := cloudEvent([]byte(raw), e); !ok {
		t.Fatal("有效事件被拒")
	}
	for _, s := range []string{"1.0", "eventId", "meterId", "source", "type", "topic"} {
		if _, ok := cloudEvent([]byte(strings.ReplaceAll(raw, s, "x")), e); ok {
			t.Fatal(s)
		}
	}
}

func TestDaprPubSubProbeDocker(t *testing.T) {
	if os.Getenv("I3_TEST_DAPR") != "1" {
		t.Skip("需要 Docker、curl、sqlite3")
	}
	bin := t.TempDir() + "/driver"
	err := os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
db="$4/test.db"
if [ "$1" = pending ]; then
 sqlite3 "$db" "select count(*) from pbc_outbox where event_id='evt'"
else
 sqlite3 "$db" "create table pbc_outbox(event_id text);insert into pbc_outbox values ('evt')"
 curl -fsS -H 'Content-Type: application/json' -d '{"eventId":"evt","id":"m-1"}' "$5/v1.0/publish/$I3_DAPR_PUBSUB_NAME/$6"
 sqlite3 "$db" "delete from pbc_outbox where event_id='evt'"
 echo evt
fi
`), 0700)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_DAPR_VERIFY_BIN", bin)
	var ev domain.ContractDaprEvidence
	VerifyDapr(t.Context(), "pbc-01", "1", map[string]string{"schema.sql": "pbc_outbox"}, &domain.ADContract{Confirmed: true, Events: []domain.ADEvent{{Topic: "meter.created", Direction: "pub", Name: "com.dapr.event.sent"}}}, &ev)
	t.Logf("%+v", ev)
	if ev.Status != "passed" || !ev.Messages[0].OutboxDrained {
		t.Fail()
	}
}

func TestOpenAPIContract(t *testing.T) {
	files := map[string]string{"docs/openapi.json": `{"openapi":"3.0.0","paths":{"/a":{"post":{"responses":{"200":{}}}},"/extra":{"get":{}}}}`}
	ev := OpenAPIContract(t.Context(), "", files, &domain.ADContract{Confirmed: true, APIs: []domain.ADAPI{{Method: "POST", Path: "/a", Request: `{"required":["x"]}`, Response: "201"}, {Method: "GET", Path: "/b"}}})
	if len(ev.Missing) != 1 || len(ev.Extra) != 1 || len(ev.SchemaDrifts) != 2 || len(ev.Matched) != 1 {
		t.Fatal(ev)
	}
}

func TestTrivySemgrepParse(t *testing.T) {
	f, err := parseTrivy([]byte(`{"SchemaVersion":2,"Results":[{"Target":"a.go","Secrets":[{"RuleID":"key","Severity":"HIGH","Match":"abPRIVATEcd","StartLine":3}],"Vulnerabilities":[{"VulnerabilityID":"CVE-1","Severity":"CRITICAL","PkgName":"pkg","FixedVersion":"2"}],"Misconfigurations":[{"ID":"AVD","Severity":"HIGH","Status":"FAIL"}]}]}`))
	b, _ := json.Marshal(f)
	if err != nil || len(f) != 3 || strings.Contains(string(b), "PRIVATE") || f[1].Message != "ab****cd" || f[0].FixedIn != "2" {
		t.Fatal("Trivy 解析或脱敏失败")
	}
	f, err = parseSemgrep([]byte(`{"results":[{"check_id":"rule","path":"a","start":{"line":1},"extra":{"severity":"ERROR","metadata":{"cwe":["CWE-78"]},"message":"bad","lines":"PRIVATE"}}]}`))
	if err != nil || len(f) != 1 || f[0].Severity != "ERROR" || len(f[0].CWE) != 1 {
		t.Fatal(f)
	}
	for _, k := range []string{"I3_TRIVY_BIN", "I3_TRIVY_IMAGE", "I3_SEMGREP_BIN", "I3_SEMGREP_IMAGE"} {
		t.Setenv(k, "")
	}
	if ScanSecurity(t.Context(), map[string]string{"a": "b"}).Status != "unknown" {
		t.Fatal("缺工具时误报")
	}
}

func TestContractOpenAPIRuntimeFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openapi.json" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"openapi":"3.1.0","paths":{"/actual":{"post":{"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Input"}}}},"responses":{"201":{}}}}},"components":{"schemas":{"Input":{"required":["meterId"]}}}}`)
	}))
	defer srv.Close()
	ev := OpenAPIContract(t.Context(), srv.URL, map[string]string{"contracts/openapi.json": `{"openapi":"3.0.0","paths":{}}`}, &domain.ADContract{Confirmed: true, APIs: []domain.ADAPI{{Method: "post", Path: "/actual", Response: "201", Request: `{"required":["meterId"]}`}}})
	if ev.OpenAPI != "passed" || len(ev.Matched) != 1 {
		t.Fatal(ev)
	}
}

func TestSecurityScanOfflineCommands(t *testing.T) {
	dir := t.TempDir()
	for tool, report := range map[string]string{
		"TRIVY":   `{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"Severity":"CRITICAL","VulnerabilityID":"CVE-1"}],"Secrets":[{"RuleID":"key","Match":"abPRIVATEcd","Severity":"HIGH"}]}]}`,
		"SEMGREP": `{"results":[{"check_id":"rule","extra":{"severity":"ERROR","message":"abPRIVATEcd"}}]}`,
	} {
		bin := dir + "/" + tool
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '"+report+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("I3_"+tool+"_BIN", bin)
		t.Setenv("I3_"+tool+"_IMAGE", "")
	}
	t.Setenv("I3_SEMGREP_RULES_DIR", dir)
	t.Setenv("I3_TRIVY_CACHE_DIR", dir)
	scan := ScanSecurity(t.Context(), map[string]string{"a.go": "package a"})
	data, _ := json.Marshal(scan)
	if scan.Status != "completed" || scan.Counts["CRITICAL"] != 1 || scan.Counts["HIGH"] != 1 || scan.Counts["ERROR"] != 1 || strings.Contains(string(data), "PRIVATE") {
		t.Fatal("报告聚合或脱敏失败")
	}
	next := ScanSecurity(t.Context(), map[string]string{"a.go": "package a"}, "trivy")
	next.RetainUnverified(&scan)
	if next.Status != "unknown" || next.Counts["ERROR"] != 1 || next.Counts["HIGH"] != 1 {
		t.Fatal("部分重扫不应清除历史风险或重复计数")
	}
}
