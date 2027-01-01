package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

type LedgerConsistencyReport struct {
	Ledger       string   `json:"ledger"`
	Kind         string   `json:"kind"`
	HeadSeq      int      `json:"headSeq"`
	HeadHash     string   `json:"headHash"`
	CheckpointAt int      `json:"checkpointAt"`
	ByteEqual    bool     `json:"byteEqual"`
	IndexEqual   bool     `json:"indexEqual"`
	FullSHA256   string   `json:"fullSha256"`
	CkptSHA256   string   `json:"ckptSha256"`
	FullReplayMs int64    `json:"fullReplayMs"`
	CkptReadMs   int64    `json:"ckptReadMs"`
	Diffs        []string `json:"diffs"`
}

func LedgerKind(id string) string {
	switch id {
	case "units", "projects", "releases":
		return id
	}
	return "view"
}

func canonicalProjection(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return []byte(canonicalJSON(raw)), nil
}

// 校验不能走自动修复，否则一次回落就会把坏快照报告成一致。
func verifyProjection[T, V any, S interface {
	*T
	checkpointState
}](ctx context.Context, s *Store, r *LedgerConsistencyReport, h head, fs []Fact, full *V, project func(S, string, []Fact) (*V, S, error)) error {
	a, err := canonicalProjection(full)
	if err != nil {
		return err
	}
	r.FullSHA256 = fmt.Sprintf("%x", sha256.Sum256(a))
	start := time.Now()
	b, _, err := s.c.GetState(ctx, s.state, s.checkpointKey(r.Kind, r.Ledger))
	if err != nil {
		return err
	}
	var base S
	if len(b) > 0 {
		base = S(new(T))
		e, ok := s.decodeCheckpoint(ctx, b, r.Kind, r.Ledger, h, base)
		if !ok || fs[e.Seq-1].Hash != e.Hash {
			r.Diffs = append(r.Diffs, "checkpoint.invalid")
			return nil
		}
		r.CheckpointAt = e.Seq
		// 内部辅助字段可能不参与展示 JSON，或被下一条事实覆盖，必须先单验锚点。
		elapsed := time.Since(start)
		_, expected, err := project(nil, r.Ledger, fs[:e.Seq])
		if err != nil {
			return err
		}
		if !sameJSON(expected, base) {
			r.Diffs = append(r.Diffs, "checkpoint.state")
			return nil
		}
		start = time.Now().Add(-elapsed)
	}
	v, _, err := project(base, r.Ledger, fs[r.CheckpointAt:])
	if err != nil {
		return err
	}
	r.CkptReadMs = time.Since(start).Milliseconds()
	b, err = canonicalProjection(v)
	if err != nil {
		return err
	}
	r.CkptSHA256 = fmt.Sprintf("%x", sha256.Sum256(b))
	r.ByteEqual = bytes.Equal(a, b)
	if !r.ByteEqual {
		r.Diffs = append(r.Diffs, "projection")
	}
	return nil
}

func sameJSON(a, b any) bool {
	x, e := json.Marshal(a)
	y, f := json.Marshal(b)
	return e == nil && f == nil && bytes.Equal(x, y)
}

func (s *Store) verifyIndex(ctx context.Context, id, k string, h head, fs []Fact, full *View) (bool, error) {
	b, _, err := s.c.GetState(ctx, s.state, s.indexKey(k, id))
	if err != nil {
		return false, err
	}
	x := emptyIndex(k)
	e, ok := s.decodeCheckpoint(ctx, b, k, id, h, x)
	if !ok || fs[e.Seq-1].Hash != e.Hash {
		return false, nil
	}
	tail := fs[e.Seq:]
	switch idx := x.(type) {
	case *UnitSummaryIndex:
		if len(tail) > 0 {
			prefix, err := Project(id, fs[:e.Seq])
			if err != nil {
				return false, err
			}
			if !sameJSON(idx, summarize(prefix, head{e.Seq, e.Hash})) {
				return false, nil
			}
			idx, err = idx.advance(tail, h)
			if err != nil {
				return false, err
			}
			if idx == nil {
				return true, nil
			}
		}
		return sameJSON(idx, summarize(full, h)), nil
	case *BuildHistoryIndex:
		var want BuildHistoryIndex
		if err = want.advance(fs[:e.Seq]); err != nil {
			return false, err
		}
		if !sameJSON(idx, &want) {
			return false, nil
		}
		if err = want.advance(tail); err != nil {
			return false, err
		}
		if err = idx.advance(tail); err != nil {
			return false, err
		}
		return sameJSON(idx, &want), nil
	case *TraceWindowIndex:
		var want TraceWindowIndex
		if err = want.advance(id, head{e.Seq, e.Hash}, fs[:e.Seq]); err != nil {
			return false, err
		}
		if !sameJSON(idx, &want) {
			return false, nil
		}
		want = TraceWindowIndex{}
		if err = want.advance(id, h, fs); err != nil {
			return false, err
		}
		if err = idx.advance(id, h, tail); err != nil {
			return false, err
		}
		return sameJSON(idx, &want), nil
	case *ItemFactIndex:
		parts := itemTail(fs[:e.Seq])
		if len(parts) != len(idx.Parts) {
			return false, nil
		}
		for k, want := range parts {
			got, err := s.itemPart(ctx, id, idx.Parts[k])
			if err != nil || !sameJSON(got, want) {
				return false, err
			}
			parts[k] = got
		}
		if len(tail) > 0 {
			for key, add := range itemTail(tail) {
				if parts[key] == nil {
					parts[key] = itemPart{}
				}
				for item, rows := range add {
					parts[key][item] = append(parts[key][item], rows...)
				}
			}
			return sameJSON(parts, itemTail(fs)), nil
		}
		return true, nil
	}
	return false, nil
}

func VerifyLedgerConsistency(ctx context.Context, s *Store, id, kind string) (r LedgerConsistencyReport, err error) {
	if kind == "" {
		kind = LedgerKind(id)
	}
	r = LedgerConsistencyReport{Ledger: id, Kind: kind, Diffs: []string{}}
	defer func() {
		if err != nil {
			r.Diffs = append(r.Diffs, "verification.failed")
		}
	}()
	h, err := s.readLedgerHead(ctx, id, true)
	if err != nil {
		return r, err
	}
	r.HeadSeq, r.HeadHash = h.Seq, h.Hash
	start := time.Now()
	fs, err := s.loadChain(ctx, id, h, 0)
	if err != nil {
		return r, err
	}
	var view *View
	switch kind {
	case "view":
		view, err = Project(id, fs)
		r.FullReplayMs = time.Since(start).Milliseconds()
		if err == nil {
			err = verifyProjection(ctx, s, &r, h, fs, view, projectViewIncremental)
		}
	case "units":
		v, e := ProjectUnits(fs)
		if e != nil {
			return r, e
		}
		r.FullReplayMs = time.Since(start).Milliseconds()
		err = verifyProjection(ctx, s, &r, h, fs, v, projectUnitsIncremental)
	case "projects":
		v, e := ProjectProjects(fs)
		if e != nil {
			return r, e
		}
		r.FullReplayMs = time.Since(start).Milliseconds()
		err = verifyProjection(ctx, s, &r, h, fs, v, projectProjectsIncremental)
	case "releases":
		v, e := ProjectReleases(fs)
		if e != nil {
			return r, e
		}
		r.FullReplayMs = time.Since(start).Milliseconds()
		err = verifyProjection(ctx, s, &r, h, fs, v, projectReleasesIncremental)
	default:
		return r, fmt.Errorf("未知投影类型")
	}
	if err != nil {
		return r, err
	}
	r.IndexEqual = true
	for _, k := range indexKinds(kind) {
		if h.Seq == 0 {
			continue
		}
		ok, e := s.verifyIndex(ctx, id, k, h, fs, view)
		if !ok {
			r.IndexEqual = false
			r.Diffs = append(r.Diffs, k)
		}
		if e != nil {
			return r, e
		}
	}
	return r, nil
}
