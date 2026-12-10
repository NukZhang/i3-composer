package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

type giteeReviewIntent struct {
	RepoID  int64  `json:"repoId"`
	Head    string `json:"head"`
	Base    string `json:"base"`
	HeadSHA string `json:"headSha"`
}

type giteeReviewClaim struct {
	Owner  string            `json:"owner"`
	Intent giteeReviewIntent `json:"intent"`
	Denied bool              `json:"denied,omitempty"`
}

func giteeReviewClaimKey(prefix, project, unit, tag string) string {
	scope, _ := json.Marshal([]string{project, unit, tag})
	return fmt.Sprintf("%sgitee/repo/review/%x", prefix, sha256.Sum256(scope))
}

func newGiteeReviewClaim(req scm.ReviewRequest) giteeReviewClaim {
	return giteeReviewClaim{Owner: rand.Text(), Intent: giteeReviewIntent{
		RepoID: req.GiteeRepoID, Head: req.Head, Base: req.Base, HeadSHA: req.HeadSHA,
	}}
}

func (claim giteeReviewClaim) acquire(ctx context.Context, log *store.Store, key string) error {
	client, state := log.Client(), log.StateStore()
	raw, etag, err := client.GetState(ctx, state, key)
	if err != nil {
		return scm.ErrGiteeReviewUnknown
	}
	if len(raw) == 0 {
		err = client.CreateState(ctx, state, key, claim)
	} else {
		var previous giteeReviewClaim
		if etag == "" || json.Unmarshal(raw, &previous) != nil || previous.Owner == "" || !previous.Denied || previous.Intent != claim.Intent {
			return scm.ErrGiteeReviewUnknown
		}
		err = client.CompareAndSetState(ctx, state, dapr.StateCAS{Key: key, ETag: etag, Value: claim})
	}
	if err != nil {
		return scm.ErrGiteeReviewUnknown
	}
	return nil
}

func (claim giteeReviewClaim) markDenied(ctx context.Context, log *store.Store, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	client, state := log.Client(), log.StateStore()
	raw, etag, err := client.GetState(ctx, state, key)
	var current giteeReviewClaim
	if err != nil || etag == "" || json.Unmarshal(raw, &current) != nil || current != claim {
		return
	}
	// 否决只转换这一笔请求拥有的标记。CAS 失败或应答丢失时，后续只依据实际读到的标记行动。
	claim.Denied = true
	_ = client.CompareAndSetState(ctx, state, dapr.StateCAS{Key: key, ETag: etag, Value: claim})
}
