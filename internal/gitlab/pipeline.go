package gitlab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type Pipeline struct {
	ID     int64  `json:"id"`
	SHA    string `json:"sha"`
	Status string `json:"status"`
	WebURL string `json:"web_url"`
}

type Result struct {
	CommitSHA   string `json:"commitSHA"`
	ImageDigest string `json:"imageDigest"`
	URL         string `json:"url"`
}

type pipelineResponse struct {
	Pipeline
	Ref    string `json:"ref"`
	Source string `json:"source"`
}

type pipelineVariable struct {
	Key          string `json:"key"`
	Value        string `json:"value"`
	VariableType string `json:"variable_type"`
}

func (c *Client) validPipeline(p pipelineResponse) bool {
	webURL, err := url.Parse(p.WebURL)
	return p.ID > 0 && validHex(p.SHA, 40) && p.Status != "" && err == nil && validWebURL(webURL) &&
		p.Source == "api" && ownedRef.MatchString(p.Ref) && !strings.Contains(p.WebURL, c.token) && !strings.Contains(p.Status, c.token)
}

// Start 的分支标识一次发布操作，同一分支上的 API 流水线可供重试恢复。
func (c *Client) Start(ctx context.Context, ref string, variables map[string]string) (Pipeline, error) {
	if !ownedRef.MatchString(ref) {
		return Pipeline{}, permanentError("GitLab SIT 分支名无效")
	}
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Pipeline{}, err
	}
	if p, err := c.existingPipeline(ctx, ref, variables); err != nil || p.ID != 0 {
		return p, err
	}

	vars := make([]pipelineVariable, 0, len(variables))
	for _, key := range slices.Sorted(maps.Keys(variables)) {
		vars = append(vars, pipelineVariable{Key: key, Value: variables[key], VariableType: "env_var"})
	}
	body := struct {
		Ref       string             `json:"ref"`
		Variables []pipelineVariable `json:"variables"`
	}{ref, vars}
	var created pipelineResponse
	_, createErr := c.request(ctx, http.MethodPost, "/pipeline", nil, body, &created)
	// 部分版本的创建响应省略 source，该端点创建的流水线固定来自 API。
	if created.Source == "" {
		created.Source = "api"
	}
	if createErr == nil && created.Ref == ref && c.validPipeline(created) {
		return created.Pipeline, nil
	}
	if p, err := c.existingPipeline(ctx, ref, variables); err != nil || p.ID != 0 {
		return p, reconciliationError(createErr, err)
	}
	if createErr == nil {
		createErr = errors.New("GitLab 未返回有效的流水线")
	}
	return Pipeline{}, fmt.Errorf("创建 GitLab SIT 流水线失败: %w", createErr)
}

func (c *Client) existingPipeline(ctx context.Context, ref string, variables map[string]string) (Pipeline, error) {
	q := url.Values{"ref": {ref}, "source": {"api"}, "per_page": {"2"}}
	var found []pipelineResponse
	_, err := c.request(ctx, http.MethodGet, "/pipelines", q, nil, &found)
	if err != nil {
		return Pipeline{}, fmt.Errorf("查找 GitLab SIT 流水线失败: %w", err)
	}
	if found == nil {
		return Pipeline{}, errors.New("GitLab SIT 流水线列表为空响应")
	}
	if len(found) == 0 {
		return Pipeline{}, nil
	}
	if len(found) != 1 {
		// 已存在的流水线可能正在部署。继续占用目标，避免新的操作与它交错。
		return Pipeline{}, fmt.Errorf("无法唯一确定 GitLab SIT 流水线（%d、%d）", found[0].ID, found[1].ID)
	}
	if found[0].Ref != ref || !c.validPipeline(found[0]) {
		return Pipeline{}, errors.New("GitLab SIT 流水线身份待核对")
	}
	p := found[0].Pipeline
	var previous []pipelineVariable
	_, err = c.request(ctx, http.MethodGet, fmt.Sprintf("/pipelines/%d/variables", p.ID), nil, nil, &previous)
	if err != nil {
		return Pipeline{}, fmt.Errorf("核对 GitLab SIT 流水线参数失败: %w", err)
	}
	actual := make(map[string]string, len(previous))
	for _, v := range previous {
		if _, exists := actual[v.Key]; exists || v.VariableType != "env_var" {
			return Pipeline{}, errors.New("现有 GitLab SIT 流水线参数无效")
		}
		actual[v.Key] = v.Value
	}
	if !maps.Equal(actual, variables) {
		return Pipeline{}, errors.New("现有 GitLab SIT 流水线与本次操作的参数不一致")
	}
	return p, nil
}

func (c *Client) Get(ctx context.Context, id int64) (Pipeline, error) {
	if id <= 0 {
		return Pipeline{}, permanentError("GitLab 流水线 ID 无效")
	}
	var result pipelineResponse
	_, err := c.request(ctx, http.MethodGet, fmt.Sprintf("/pipelines/%d", id), nil, nil, &result)
	if err != nil {
		return Pipeline{}, fmt.Errorf("读取 GitLab SIT 流水线失败: %w", err)
	}
	if result.ID != id || !c.validPipeline(result) {
		return Pipeline{}, errors.New("GitLab SIT 流水线响应不完整")
	}
	return result.Pipeline, nil
}

type jobResponse struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Started  string `json:"started_at"`
	Pipeline struct {
		ID int64 `json:"id"`
	} `json:"pipeline"`
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

func (c *Client) Result(ctx context.Context, pipelineID int64) (Result, error) {
	job, err := c.deployJob(ctx, pipelineID)
	if err != nil {
		return Result{}, err
	}
	if job.Status != "success" {
		return Result{}, permanentError("GitLab SIT 部署作业缺少成功证据")
	}
	return c.deploymentResult(ctx, job)
}

// ConfirmedFailure 区分未执行部署、目标明确拒绝，以及外部切换结果尚不可知。
func (c *Client) ConfirmedFailure(ctx context.Context, pipelineID int64, sha, origin string) (bool, error) {
	job, err := c.deployJob(ctx, pipelineID)
	if err != nil {
		return false, err
	}
	if job.Started == "" && (job.Status == "canceled" || job.Status == "skipped" || job.Status == "created") {
		return true, nil
	}
	var receipt struct {
		CommitSHA string `json:"commitSha"`
		URL       string `json:"url"`
		Status    string `json:"status"`
	}
	endpoint := fmt.Sprintf("/jobs/%d/artifacts/deploy-result.json", job.ID)
	if _, err := c.request(ctx, http.MethodGet, endpoint, nil, nil, &receipt); err != nil {
		return false, fmt.Errorf("核对 GitLab SIT 失败回执: %w", err)
	}
	return job.Commit.ID == sha && receipt.CommitSHA == sha && receipt.URL == origin && receipt.Status == "rejected", nil
}

func (c *Client) deployJob(ctx context.Context, pipelineID int64) (jobResponse, error) {
	if pipelineID <= 0 {
		return jobResponse{}, permanentError("GitLab 流水线 ID 无效")
	}
	endpoint := fmt.Sprintf("/pipelines/%d/jobs", pipelineID)
	q := url.Values{"per_page": {"100"}}
	for page := 1; ; {
		q.Set("page", strconv.Itoa(page))
		var jobs []jobResponse
		headers, err := c.request(ctx, http.MethodGet, endpoint, q, nil, &jobs)
		if errors.Is(err, statusError{http.StatusNotFound}) {
			return jobResponse{}, errors.New("GitLab SIT 部署作业暂未可读（HTTP 404）")
		}
		if err != nil {
			return jobResponse{}, fmt.Errorf("读取 GitLab SIT 部署作业失败: %w", err)
		}
		for _, job := range jobs {
			if job.Name == "deploy_sit" {
				if job.ID <= 0 || job.Pipeline.ID != pipelineID || !validHex(job.Commit.ID, 40) {
					return jobResponse{}, permanentError("GitLab SIT 部署作业身份不一致")
				}
				return job, nil
			}
		}
		next := headers.Get("X-Next-Page")
		if next == "" {
			return jobResponse{}, permanentError("GitLab 流水线缺少 SIT 部署作业")
		}
		if n, err := strconv.Atoi(next); err == nil && n == page+1 {
			page = n
			continue
		}
		return jobResponse{}, errors.New("GitLab SIT 作业分页响应无效")
	}
}

func (c *Client) deploymentResult(ctx context.Context, job jobResponse) (Result, error) {
	var result Result
	_, err := c.request(ctx, http.MethodGet, fmt.Sprintf("/jobs/%d/artifacts/deploy-result.json", job.ID), nil, nil, &result)
	if errors.Is(err, statusError{http.StatusNotFound}) {
		return Result{}, errors.New("GitLab SIT 部署证据暂未可读（HTTP 404）")
	}
	if err != nil {
		return Result{}, fmt.Errorf("读取 GitLab SIT 部署证据失败: %w", err)
	}
	webURL, err := url.Parse(result.URL)
	if result.CommitSHA != job.Commit.ID || !strings.HasPrefix(result.ImageDigest, "sha256:") ||
		!validHex(strings.TrimPrefix(result.ImageDigest, "sha256:"), 64) || err != nil || !validWebURL(webURL) || strings.Contains(result.URL, c.token) {
		return Result{}, permanentError("GitLab SIT 部署证据不完整或与作业提交不一致")
	}
	return result, nil
}
