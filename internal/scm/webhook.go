package scm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	WebhookKindPush    = "push"
	WebhookKindReview  = "review"
	WebhookKindIssue   = "issue"
	WebhookKindIgnored = "ignored"
)

type WebhookEvent struct {
	Provider       string   `json:"provider"`
	DeliveryID     string   `json:"deliveryId"`
	RawEventType   string   `json:"rawEventType"`
	Kind           string   `json:"kind"`
	Action         string   `json:"action,omitempty"`
	Repo           string   `json:"repo"`
	RepoID         int64    `json:"repoId,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	HeadSHA        string   `json:"headSha,omitempty"`
	PrevSHA        string   `json:"prevSha,omitempty"`
	ReviewNumber   string   `json:"reviewNumber,omitempty"`
	ReviewState    string   `json:"reviewState,omitempty"`
	Merged         bool     `json:"merged,omitempty"`
	HeadBranch     string   `json:"headBranch,omitempty"`
	BaseBranch     string   `json:"baseBranch,omitempty"`
	HeadCommitSHA  string   `json:"headCommitSha,omitempty"`
	MergeCommitSHA string   `json:"mergeCommitSha,omitempty"`
	ReviewURL      string   `json:"reviewUrl,omitempty"`
	IssueNumber    string   `json:"issueNumber,omitempty"`
	IssueState     string   `json:"issueState,omitempty"`
	IssueTitle     string   `json:"issueTitle,omitempty"`
	IssueBody      string   `json:"issueBody,omitempty"`
	IssueURL       string   `json:"issueUrl,omitempty"`
	IssueLabels    []string `json:"issueLabels,omitempty"`
	IssueAssignees []string `json:"issueAssignees,omitempty"`
	IssueRevision  string   `json:"issueRevision,omitempty"`
	Actor          string   `json:"actor,omitempty"`
	OccurredAt     string   `json:"occurredAt,omitempty"`
}

func webhookMAC(secret string, body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return mac.Sum(nil)
}

// VerifyWebhookSignature 只对原始字节验签。时间戳存在但无效时不能降级为密码模式。
func VerifyWebhookSignature(provider string, h http.Header, body []byte, secret string, now time.Time) error {
	bad := errors.New("webhook 验签失败")
	if secret == "" {
		return bad
	}
	var key, want string
	switch provider {
	case "github":
		key = "X-Hub-Signature-256"
		want = "sha256=" + hex.EncodeToString(webhookMAC(secret, body))
	case "gitlab":
		key = "X-Gitlab-Token"
		want = secret
	case "gitee":
		key = "X-Gitee-Token"
		want = secret
		if stamps := h.Values("X-Gitee-Timestamp"); len(stamps) > 0 {
			if len(stamps) != 1 {
				return bad
			}
			ts := stamps[0]
			stamp, err := strconv.ParseInt(ts, 10, 64)
			if err != nil {
				return bad
			}
			// 兼容秒与毫秒时间戳，签名始终保留原串。
			if len(ts) == 13 {
				stamp /= 1000
			}
			if stamp < now.Unix()-3600 || stamp > now.Unix()+3600 {
				return bad
			}
			want = base64.StdEncoding.EncodeToString(webhookMAC(secret, []byte(ts+"\n"+secret)))
		}
	default:
		return bad
	}
	if len(h.Values(key)) != 1 || !hmac.Equal([]byte(h.Get(key)), []byte(want)) {
		return bad
	}
	return nil
}

// Gitee 的 Issue 编号可能含字母，不能经 float64 中转。
type hookNumber string

func (n *hookNumber) UnmarshalJSON(b []byte) error {
	if b[0] == '"' {
		return json.Unmarshal(b, (*string)(n))
	}
	if string(b) == "null" {
		return nil
	}
	if _, err := strconv.ParseUint(string(b), 10, 64); err != nil {
		return err
	}
	*n = hookNumber(b)
	return nil
}

type hookRepo struct {
	ID       int64
	FullName string `json:"full_name"`
	Path     string `json:"path_with_namespace"`
}
type hookUser struct{ Login, Username, Name string }

func (u hookUser) login() string { return firstNonEmpty(u.Login, u.Username, u.Name) }

type hookLabel struct{ Name, Title string }
type hookObject struct {
	Number, IID                                  hookNumber
	Action, State, Title, Body, Description, URL string
	HTMLURL                                      string `json:"html_url"`
	Updated                                      string `json:"updated_at"`
	Merged                                       bool
	MergeSHA                                     string `json:"merge_commit_sha"`
	Head, Base                                   struct{ Ref, SHA string }
	Source                                       string              `json:"source_branch"`
	Target                                       string              `json:"target_branch"`
	Last                                         struct{ ID string } `json:"last_commit"`
	Labels                                       []hookLabel
	Assignees                                    []hookUser
	Assignee                                     hookUser
}

func ParseWebhookEvent(provider string, h http.Header, body []byte) (WebhookEvent, error) {
	ev := WebhookEvent{Provider: provider, Kind: WebhookKindIgnored}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	var p struct {
		HookID                     hookNumber `json:"hook_id"`
		ProjectID                  int64      `json:"project_id"`
		Repository, Project        hookRepo
		Sender, User, Pusher       hookUser
		Username                   string `json:"user_username"`
		Ref, Before, After, Action string
		Number                     hookNumber
		Head                       struct{ Timestamp string } `json:"head_commit"`
		Review                     hookObject                 `json:"pull_request"`
		Issue                      hookObject
		Attr                       hookObject `json:"object_attributes"`
		Labels                     []hookLabel
		Assignees                  []hookUser
	}
	var events map[string]string
	switch provider {
	case "github":
		ev.RawEventType = h.Get("X-GitHub-Event")
		ev.DeliveryID = h.Get("X-GitHub-Delivery")
		events = map[string]string{"push": WebhookKindPush, "pull_request": WebhookKindReview, "issues": WebhookKindIssue}
	case "gitlab":
		ev.RawEventType = h.Get("X-Gitlab-Event")
		ev.DeliveryID = firstNonEmpty(h.Get("X-Gitlab-Event-UUID"), h.Get("X-Request-Id"), digest)
		events = map[string]string{"push hook": WebhookKindPush, "merge request hook": WebhookKindReview, "issue hook": WebhookKindIssue}
	case "gitee":
		ev.RawEventType = h.Get("X-Gitee-Event")
		events = map[string]string{"push hook": WebhookKindPush, "pull request hook": WebhookKindReview, "issue hook": WebhookKindIssue}
	default:
		return ev, errors.New("未知平台")
	}
	kind, ok := events[strings.ToLower(ev.RawEventType)]
	if !ok {
		return ev, nil
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return ev, err
	}
	ev.Kind = kind
	repo := p.Repository
	if provider == "gitlab" || repo.FullName == "" && repo.Path == "" {
		repo = p.Project
	}
	if provider == "gitee" {
		ev.DeliveryID = h.Get("X-Gitee-Timestamp") + ":" + string(p.HookID) + ":" + digest[:16]
	}
	ev.Repo = strings.Trim(firstNonEmpty(repo.Path, repo.FullName), "/")
	if strings.HasSuffix(strings.ToLower(ev.Repo), ".git") {
		ev.Repo = ev.Repo[:len(ev.Repo)-4]
	}
	ev.RepoID = repo.ID
	if ev.RepoID == 0 {
		ev.RepoID = p.Project.ID
	}
	if ev.RepoID == 0 {
		ev.RepoID = p.ProjectID
	}
	ev.Actor = firstNonEmpty(p.Sender.login(), p.Username, p.User.login(), p.Pusher.login())
	ev.Action = p.Action
	if strings.TrimSpace(ev.DeliveryID) == "" || ev.Repo == "" {
		return ev, errors.New("缺少投递编号或仓库")
	}
	if kind == WebhookKindPush {
		ev.Branch = strings.TrimPrefix(p.Ref, "refs/heads/")
		ev.HeadSHA = p.After
		ev.PrevSHA = p.Before
		ev.OccurredAt = p.Head.Timestamp
		if ev.Branch == "" {
			return ev, errors.New("缺少 ref")
		}
		return ev, nil
	}
	obj := p.Review
	if kind == WebhookKindIssue {
		obj = p.Issue
	}
	if provider == "gitlab" {
		obj = p.Attr
		ev.Action = obj.Action
	}
	ev.OccurredAt = obj.Updated
	number := firstNonEmpty(string(obj.IID), string(obj.Number), string(p.Number))
	if number == "" {
		return ev, errors.New("缺少事件对象编号")
	}
	url := firstNonEmpty(obj.HTMLURL, obj.URL)
	if kind == WebhookKindReview {
		ev.ReviewNumber = number
		ev.ReviewState = normalizeState(obj.State, obj.Merged || ev.Action == "merge" || ev.Action == "merged")
		ev.Merged = ev.ReviewState == "merged"
		ev.HeadBranch = firstNonEmpty(obj.Head.Ref, obj.Source)
		ev.BaseBranch = firstNonEmpty(obj.Base.Ref, obj.Target)
		ev.HeadCommitSHA = firstNonEmpty(obj.Head.SHA, obj.Last.ID)
		ev.MergeCommitSHA = obj.MergeSHA
		ev.ReviewURL = url
		return ev, nil
	}
	ev.IssueNumber = number
	ev.IssueState = normalizeState(obj.State, false)
	if obj.State == "rejected" {
		ev.IssueState = "rejected"
	}
	ev.IssueTitle = obj.Title
	ev.IssueBody = obj.Body
	if provider == "gitlab" {
		ev.IssueBody = obj.Description
	}
	ev.IssueURL = url
	ev.IssueRevision = firstNonEmpty(obj.Updated, digest)
	if obj.Labels == nil {
		obj.Labels = p.Labels
	}
	for _, label := range obj.Labels {
		if name := firstNonEmpty(label.Name, label.Title); name != "" {
			ev.IssueLabels = append(ev.IssueLabels, name)
		}
	}
	if obj.Assignees == nil {
		obj.Assignees = p.Assignees
	}
	if len(obj.Assignees) == 0 {
		obj.Assignees = []hookUser{obj.Assignee}
	}
	for _, a := range obj.Assignees {
		if name := a.login(); name != "" {
			ev.IssueAssignees = append(ev.IssueAssignees, name)
		}
	}
	return ev, nil
}
