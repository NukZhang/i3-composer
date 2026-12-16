package scm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitcred"
)

// 版本视图的仓库读取（Gitee #IL2RJH）：里程碑与 issue 的里程碑归属。
//
// 这组用例钉三件事：
//   - 有 milestone / 无 milestone / 标题不规范的解析都要如实带回；
//   - Gitee 走既有只读路径，凭据只放 Authorization 头；
//   - 读失败把平台状态码写进错误原文，不吞成「没有里程碑」。

func giteeVersionClient(t *testing.T, handler func(*http.Request) (*http.Response, error)) *http.Client {
	t.Helper()
	return &http.Client{Transport: giteeRoundTripFunc(handler)}
}

func giteeJSON(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)),
		Header: http.Header{}}
}

func TestGiteeMilestonesParsesTitlesAndPaging(t *testing.T) {
	const token = "synthetic-version-token"
	client := giteeVersionClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("版本读取必须用绑定凭据走只读 GET")
		}
		switch r.URL.Path {
		case "/api/v5/repos/space/repo":
			resp := giteeJSON(200, `{"full_name":"space/repo","public":true}`)
			resp.Header.Set("total_page", "1")
			return resp, nil
		case "/api/v5/repos/space/repo/milestones":
			if r.URL.Query().Get("state") != "all" {
				t.Fatal("已关闭的里程碑也要读：版本收尾后仍要看得见")
			}
			resp := giteeJSON(200, `[
				{"title":"1.0","description":"快速开发","state":"open","due_on":"2027-03-31","html_url":"https://gitee.com/space/repo/milestones/1"},
				{"title":" v2.0 ","description":"企业集成","state":"closed","due_on":"","html_url":""},
				{"title":"1.0-beta","description":"预演","state":"open","due_on":"","html_url":""}
			]`)
			resp.Header.Set("total_page", "2")
			return resp, nil
		default:
			t.Fatalf("意外请求：%s", r.URL.Path)
			return nil, nil
		}
	})
	list, err := GiteeMilestones(t.Context(), client, Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: token}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Milestones) != 3 || !list.More {
		t.Fatalf("里程碑与分页 = %+v", list)
	}
	if list.Milestones[0].Title != "1.0" || list.Milestones[0].DueOn != "2027-03-31" {
		t.Fatalf("标题与截止日按原文带回：%+v", list.Milestones[0])
	}
	if list.Milestones[1].Title != "v2.0" || list.Milestones[1].State != "closed" {
		t.Fatalf("标题去空白、状态保留：%+v", list.Milestones[1])
	}
	if list.Milestones[2].Title != "1.0-beta" {
		t.Fatalf("不规范标题原样保留，不在读层改写：%+v", list.Milestones[2])
	}
}

func TestGiteeIssuesReadsMilestoneStateAndAssignee(t *testing.T) {
	const token = "synthetic-version-token"
	client := giteeVersionClient(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v5/repos/space/repo":
			return giteeJSON(200, `{"full_name":"space/repo","public":true}`), nil
		case "/api/v5/repos/space/repo/issues":
			if r.URL.Query().Get("state") != "all" {
				t.Fatal("版本视图要连已关闭的 issue 一起读")
			}
			resp := giteeJSON(200, `[
				{"number":"IL1","title":"有里程碑","state":"open","issue_state":"进行中","updated_at":"r1","html_url":"u1",
				 "labels":[{"name":"feature"}],"assignee":{"login":"ba"},"milestone":{"title":"1.0"}},
				{"number":"IL2","title":"没里程碑","state":"closed","issue_state":"已完成","updated_at":"r2","html_url":"u2",
				 "labels":[],"assignee":null,"milestone":null},
				{"number":"IL3","title":"已取消","state":"rejected","issue_state":"已取消","updated_at":"r3","html_url":"u3",
				 "milestone":{"title":"2.0"}}
			]`)
			resp.Header.Set("total_page", "1")
			return resp, nil
		default:
			t.Fatalf("意外请求：%s", r.URL.Path)
			return nil, nil
		}
	})
	list, err := GiteeIssues(t.Context(), client, Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: token}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if list.More {
		t.Fatal("total_page=1 时不该声称还有下一页")
	}
	first := list.Issues[0]
	if first.Milestone != "1.0" || first.StateRaw != "进行中" || first.State != "open" ||
		len(first.Assignees) != 1 || first.Assignees[0] != "ba" {
		t.Fatalf("有里程碑的 issue：%+v", first)
	}
	second := list.Issues[1]
	if second.Milestone != "" || second.State != "closed" || second.StateRaw != "已完成" {
		t.Fatalf("没里程碑的 issue 要如实留空：%+v", second)
	}
	third := list.Issues[2]
	if third.State != "rejected" || third.Milestone != "2.0" {
		t.Fatalf("已取消的 issue 保留平台状态：%+v", third)
	}
}

func TestGiteeVersionReadsSurfacePlatformErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"凭据失效", http.StatusUnauthorized, "HTTP 401"},
		{"无权限", http.StatusForbidden, "HTTP 403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := giteeVersionClient(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v5/repos/space/repo" {
					return giteeJSON(200, `{"full_name":"space/repo","public":true}`), nil
				}
				return giteeJSON(tc.status, `{"message":"denied"}`), nil
			})
			ref := Ref{Provider: gitcred.GiteeProvider, Repo: "space/repo", Token: "t"}
			if _, err := GiteeMilestones(t.Context(), client, ref, 1); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("里程碑读失败要带平台原文 %s：%v", tc.want, err)
			}
			if _, err := GiteeIssues(t.Context(), client, ref, 1); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("issue 读失败要带平台原文 %s：%v", tc.want, err)
			}
		})
	}
}

func TestMilestonesRejectsGiteeOffPathAndUnknownProvider(t *testing.T) {
	off := Ref{Provider: "gitlab", Repo: "space/repo"}
	if _, err := GiteeMilestones(t.Context(), giteeVersionClient(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("不是 Gitee 时不该访问平台")
		return nil, nil
	}), off, 1); err == nil {
		t.Fatal("GiteeMilestones 只接受 Gitee")
	}
	if _, err := Milestones(t.Context(), nil, Ref{Provider: "bitbucket", Repo: "x"}, 1); err == nil {
		t.Fatal("不支持的提供方要报错")
	}
}

func TestMilestonesGitHubAndGitLabUseTheirOwnFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/team/demo/milestones":
			_, _ = w.Write([]byte(`[{"title":"1.0","description":"d","state":"open","due_on":"2027-03-31","html_url":"h"}]`))
		case "/api/v4/projects/group/demo/milestones":
			_, _ = w.Write([]byte(`[{"title":"2.0","description":null,"state":"active","due_date":"2027-06-30","web_url":"w"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := server.Client()

	gh, err := Milestones(t.Context(), client, Ref{Provider: "github", BaseURL: server.URL, Repo: "team/demo"}, 1)
	if err != nil || len(gh.Milestones) != 1 || gh.Milestones[0].DueOn != "2027-03-31" {
		t.Fatalf("GitHub 里程碑 = %+v, %v", gh, err)
	}
	gl, err := Milestones(t.Context(), client, Ref{Provider: "gitlab", BaseURL: server.URL, Repo: "group/demo"}, 1)
	if err != nil || len(gl.Milestones) != 1 {
		t.Fatalf("GitLab 里程碑 = %+v, %v", gl, err)
	}
	// GitLab 用 due_date、web_url，状态 active 归一成 open；description 为 null 时留空。
	if gl.Milestones[0].DueOn != "2027-06-30" || gl.Milestones[0].URL != "w" ||
		gl.Milestones[0].State != "open" || gl.Milestones[0].Description != "" {
		t.Fatalf("GitLab 字段口径：%+v", gl.Milestones[0])
	}
}
