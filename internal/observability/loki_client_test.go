package observability

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestLokiClient(t *testing.T) {
	attack := `"} or {ginloop_project="other"} |~ ".*`
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("query") != `{ginloop_project="p",ginloop_env="SIT",ginloop_unit="unit-1",level="ERROR"} |= `+strconv.Quote(attack) || q.Get("limit") != "500" || r.Header.Get("X-Scope-OrgID") != "tenant" || r.Header.Get("Authorization") != "Bearer token" {
			t.Error("查询隔离或认证错误")
		}
		if q.Get("start") == "1" {
			fmt.Fprint(w, strings.Repeat(" ", 2<<20)+"{}")
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"result":[{"stream":{"ginloop_project":"p","ginloop_env":"SIT"},"values":[`)
		for i := 0; i <= 500; i++ {
			if i != 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `["%d","log"]`, i)
		}
		fmt.Fprint(w, `]}]}}`)
	}))
	defer mock.Close()
	c := QueryClient{domain.ObsEndpoint{Enabled: true, BaseURL: mock.URL, TenantHeader: "tenant", AuthType: "bearer"}, "token"}
	q := url.Values{"unit": {"unit-1"}, "level": {"ERROR"}, "q": {attack}, "limit": {"900"}}
	logs := func() ([]LogEntry, error) { return c.Logs(t.Context(), "p", "SIT", q) }
	if rows, err := logs(); err != nil || len(rows) != 500 || rows[0].Timestamp != "500" {
		t.Fatal(err, len(rows))
	}
	q.Set("start", "1")
	if _, err := logs(); err == nil {
		t.Fatal("未拒绝超限响应")
	}
	mock.Close()
	if _, err := logs(); err == nil {
		t.Fatal("未报告断连")
	}
	q.Set("unit", attack)
	if _, err := logs(); err != ErrQuery {
		t.Fatal(err)
	}
	q.Set("unit", "")
	q.Set("q", strings.Repeat("中", 257))
	if _, err := logs(); err != ErrQuery {
		t.Fatal(err)
	}
}
