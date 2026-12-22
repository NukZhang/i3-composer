package dapr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type StateCAS struct {
	Key   string
	Value any
	ETag  string
}

// CompareAndSetState 由状态组件执行多键 CAS。调用方必须能处理旧 Redis 组件部分成功的情况。
func (c *Client) CompareAndSetState(ctx context.Context, store string, updates ...StateCAS) error {
	wctx, release, err := c.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	ops := make([]map[string]any, 0, len(updates))
	for _, update := range updates {
		request := map[string]any{
			"key": update.Key, "value": update.Value,
			"options": map[string]string{"concurrency": ConcurrencyFirstWrite, "consistency": "strong"},
		}
		// 只在实际带了 etag 时才发这个字段：空 etag 是「没有前置条件」，
		// first-write（先写赢）配上它，语义就不再是 CAS。空串照发还会让 Redis 组件
		// 把「空串」当成当前 etag 去比，链根（etag 记为 0）那种格子永远比不过。
		if update.ETag != "" {
			request["etag"] = update.ETag
		}
		ops = append(ops, map[string]any{
			"operation": "upsert", "request": request,
		})
	}
	raw, err := json.Marshal(map[string]any{"operations": ops})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/v1.0/state/%s/transaction", c.base, url.PathEscape(store))
	req, err := http.NewRequestWithContext(wctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return unwrapWriteErr(wctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	// Dapr 的事务接口将状态组件的 ETag 冲突包在 ERR_STATE_TRANSACTION 的 500 里。
	var problem struct {
		Code    string `json:"errorCode"`
		Message string `json:"message"`
	}
	if res.StatusCode == http.StatusConflict {
		return ErrConflict
	}
	if res.StatusCode == http.StatusInternalServerError && json.Unmarshal(body, &problem) == nil &&
		problem.Code == "ERR_STATE_TRANSACTION" &&
		(strings.Contains(strings.ToUpper(problem.Message), "ETAGMISMATCH") || strings.Contains(problem.Message, "failed to set key ")) {
		return ErrConflict
	}
	return fmt.Errorf("dapr state transaction %s: %d %s", store, res.StatusCode, body)
}
