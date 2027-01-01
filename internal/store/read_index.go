package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func FactScalars(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // 数字原样输出，不被浮点化
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return out
	}
	return scalarFields(m)
}

func scalarFields(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		switch strings.ToLower(k) {
		case "md", "mdbase64", "files", "opinion", "password", "token", "secret", "authorization", "apikey", "privatekey", "access_token", "credentials":
			continue
		}
		if str, ok := v.(string); ok && len(str) > 2048 {
			continue
		}
		switch tv := v.(type) {
		case string, bool, json.Number, nil:
			out[k] = tv
		case []any:
			// 只留标量数组（失败用例名之类），且截断，避免把大数组塞进列表。
			items := make([]any, 0, len(tv))
			scalars := true
			for _, e := range tv {
				switch et := e.(type) {
				case string, bool, json.Number:
					if str, ok := e.(string); ok && len(str) > 2048 {
						scalars = false
					}
					items = append(items, et)
				default:
					scalars = false
				}
			}
			if scalars && len(items) > 0 {
				if len(items) > 20 {
					items = items[:20]
				}
				out[k] = items
			}
		}
	}
	return out
}

// LastRunLabel 把最近一次执行折成一句粗状态：看 HEAD 提交上的测试与部署。
// 没有提交就说「未发起」——这是如实反映，不是伪造进度（宪法 II）。
func LastRunLabel(v *View) string {
	if len(v.Commits) == 0 {
		return "未发起"
	}
	if v.Test != nil {
		// TestResult 的记录本身代表「真跑过一次」：Pass==Total 才算通过，否则就是没全过。
		if v.Test.Pass == v.Test.Total && v.Test.Total > 0 {
			return fmt.Sprintf("测试通过 %d/%d", v.Test.Pass, v.Test.Total)
		}
		return fmt.Sprintf("测试未全过 %d/%d", v.Test.Pass, v.Test.Total)
	}
	if len(v.Deploys) > 0 {
		return "已部署"
	}
	return "已提交待执行"
}

type UnitSummaryIndex struct {
	SchemaVersion    int                    `json:"schemaVersion"`
	UnitID           string                 `json:"unitId"`
	Seq              int                    `json:"seq"`
	Hash             string                 `json:"hash"`
	Name             string                 `json:"name"`
	Kind             string                 `json:"kind"`
	Head             string                 `json:"head,omitempty"`
	HeadTag          string                 `json:"headTag,omitempty"`
	Line             string                 `json:"line,omitempty"`
	Tags             []string               `json:"tags"`
	CommitCount      int                    `json:"commitCount"`
	DeployCount      int                    `json:"deployCount"`
	ItemCount        int                    `json:"itemCount"`
	Artifacts        []domain.ArtifactState `json:"artifacts"`
	MissingArtifacts []domain.Artifact      `json:"missingArtifacts"`
	BacklogVersion   string                 `json:"backlogVersion"`
	LastRunLabel     string                 `json:"lastRunLabel"`
	// 只保留影响下一次采纳的候选版本。已采纳后仍可能有更新的草稿。
	Candidates  []versionState
	RegistrySeq int
	IDs         map[string]bool
	Pass, Total int
	Tested      bool
}

type versionState struct {
	T     domain.Artifact
	V, St string
}

func summarize(v *View, h head) *UnitSummaryIndex {
	x := &UnitSummaryIndex{
		SchemaVersion: 1, UnitID: v.PBC, Seq: h.Seq, Hash: h.Hash, Name: v.Name, Kind: v.Kind, Tags: v.Tags,
		CommitCount: len(v.Commits), ItemCount: len(v.Items), DeployCount: len(v.Deploys),
		Artifacts: domain.ArtifactReadiness(v.Versions), LastRunLabel: LastRunLabel(v),
		RegistrySeq: v.registrySeq, IDs: map[string]bool{},
	}
	for id := range v.Items {
		x.IDs[id] = true
	}
	if v.Test != nil {
		x.Tested = true
		x.Pass = v.Test.Pass
		x.Total = v.Test.Total
	}
	if len(v.Commits) > 0 {
		x.Head = v.Commits[0].No
		x.HeadTag = v.Commits[0].Tag
		parts := strings.Split(x.Head, ".")
		if len(parts) >= 2 {
			x.Line = strings.Join(parts[:2], ".")
		}
	}
	x.MissingArtifacts = domain.MissingArtifacts(x.Artifacts)
	for _, a := range x.Artifacts {
		if a.T == domain.Backlog && a.Ready {
			x.BacklogVersion = a.V
		}
		vs := v.Versions[a.T]
		start := 0
		for i, v := range vs {
			if v.St == domain.StAccepted {
				start = i
			}
		}
		for _, v := range vs[start:] {
			if v.St != domain.StSuperseded {
				x.Candidates = append(x.Candidates, versionState{v.T, v.V, v.St})
			}
		}
	}
	return x
}

func (x *UnitSummaryIndex) valid(e checkpointEnvelope) bool {
	return x.UnitID == e.Ledger && x.Seq == e.Seq && x.Hash == e.Hash && x.IDs != nil && x.SchemaVersion == 1
}

func (x *UnitSummaryIndex) advance(fs []Fact, h head) (*UnitSummaryIndex, error) {
	if len(fs) == 0 {
		return x, nil
	}
	v := newViewState(x.UnitID)
	v.Name, v.Kind, v.registrySeq, v.Tags = x.Name, x.Kind, x.RegistrySeq, x.Tags
	if x.Tested {
		v.Test = &TestResult{Pass: x.Pass, Total: x.Total}
	}
	for _, a := range x.Candidates {
		v.Versions[a.T] = append(v.Versions[a.T], domain.Version{T: a.T, V: a.V, St: a.St})
	}
	commits, deploys := x.CommitCount, x.DeployCount
	if commits > 0 {
		v.Commits = []domain.Commit{{No: x.Head, Tag: x.HeadTag}}
	}
	if deploys > 0 {
		v.Deploys = []Deploy{{}}
	}
	for _, f := range fs {
		switch f.Type {
		case FactItemDeleted:
			// 删除依赖父子项实际执行状态，不能只凭 ID 推断。
			return nil, nil
		case FactItemCreated:
			var it struct{ ID string }
			if err := json.Unmarshal(f.Payload, &it); err != nil {
				return nil, err
			}
			x.IDs[it.ID] = true
			continue
		case FactCommitCreated:
			commits++
		case FactDeploySucceeded:
			deploys++
		case FactPBCCreated, FactUnitCreated, FactArtifactDrafted, FactArtifactAccepted, FactTagCreated, FactTestRun:
		default:
			continue
		}
		if err := applyFact(v, f); err != nil {
			return nil, err
		}
	}
	y := summarize(v, h)
	y.IDs = x.IDs
	y.ItemCount = len(y.IDs)
	y.CommitCount = commits
	y.DeployCount = deploys
	return y, nil
}

type BuildEntry struct {
	TagHash             string
	CommitNo            string
	CommitSeq           int
	Tag                 string
	TagSeq              int
	TagAt, Digest       string
	Binary              bool
	TestPass, TestTotal int
	TestScope           string
}

type FactHeader struct {
	Seq             int
	At, Type, Actor string
}

type BuildHistoryIndex struct {
	Timeline []FactHeader
	Rows     []BuildEntry
	ByCommit map[string]int
	ByTag    map[string]BuildEntry
	Tags     []string
}

func (x *BuildHistoryIndex) valid(e checkpointEnvelope) bool {
	return x.ByTag != nil && x.ByCommit != nil && len(x.Timeline) == e.Seq
}

func (x *BuildHistoryIndex) Page(offset, limit int) []BuildEntry {
	if offset < 0 || offset >= len(x.Rows) || limit <= 0 {
		return nil
	}
	return x.Rows[offset : offset+min(limit, len(x.Rows)-offset)]
}

func (x *BuildHistoryIndex) advance(fs []Fact) error {
	if x.ByTag == nil {
		x.ByTag = map[string]BuildEntry{}
		x.ByCommit = map[string]int{}
	}
	for _, f := range fs {
		x.Timeline = append(x.Timeline, FactHeader{Seq: f.Seq, At: f.At, Actor: f.Actor, Type: f.Type})
		switch f.Type {
		case FactCommitCreated, FactTestRun, FactBuildSucceeded, FactTagCreated:
		default:
			continue
		}
		var p struct {
			No, Commit, Tag, Digest, Scope string
			Binary                         bool
			Pass, Total                    int
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return err
		}
		if f.Type == FactCommitCreated {
			p.Commit = p.No
		}
		if p.Commit == "" && f.Type != FactTagCreated {
			continue
		}
		i, ok := x.ByCommit[p.Commit]
		if !ok || f.Type == FactCommitCreated {
			i = len(x.Rows)
			x.ByCommit[p.Commit] = i
			x.Rows = append(x.Rows, BuildEntry{CommitNo: p.Commit})
		}
		row := &x.Rows[i]
		switch f.Type {
		case FactCommitCreated:
			row.CommitSeq = f.Seq
			row.Digest = p.Digest
			row.Tag = p.Tag
		case FactTestRun:
			row.TestPass, row.TestTotal, row.TestScope = p.Pass, p.Total, p.Scope
		case FactBuildSucceeded:
			row.Digest, row.Binary = p.Digest, p.Binary
		case FactTagCreated:
			if p.Tag != "" {
				row.TagHash = f.Hash
				row.Tag, row.TagSeq, row.TagAt = p.Tag, f.Seq, f.At
				x.ByTag[p.Tag] = *row
				x.Tags = append(x.Tags, p.Tag)
			}
		}
	}
	return nil
}

type IndexedFactSummary struct {
	Seq     int            `json:"seq"`
	At      string         `json:"at"`
	Type    string         `json:"type"`
	Actor   string         `json:"actor"`
	Payload map[string]any `json:"payload"`
}

type ItemFactIndex struct {
	// 内容寻址的分片先写，最后 CAS 切换目录。旧读者不会读到一半新数据。
	Parts map[string]string
}

type itemPart map[string][]IndexedFactSummary

func (x *ItemFactIndex) valid(checkpointEnvelope) bool { return x.Parts != nil }

func bucket(id string) string { return fmt.Sprintf("%02x", sha256.Sum256([]byte(id))[0]) }

// 旧事实允许把 itemId 放在 spec 等嵌套对象里。按 JSON 键匹配，避免正文里的转义片段误命中。
func collectItemIDs(value any, ids map[string]bool) {
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			switch k {
			case "id", "itemId":
				if id, ok := child.(string); ok && id != "" {
					ids[id] = true
				}
			case "files", "md", "mdBase64":
				continue
			default:
				collectItemIDs(child, ids)
			}
		}
	case []any:
		for _, child := range v {
			collectItemIDs(child, ids)
		}
	}
}

func itemTail(fs []Fact) map[string]itemPart {
	out := map[string]itemPart{}
	for _, f := range fs {
		var payload map[string]any
		dec := json.NewDecoder(bytes.NewReader(f.Payload))
		dec.UseNumber()
		if dec.Decode(&payload) != nil {
			continue
		}
		ids := map[string]bool{}
		collectItemIDs(payload, ids)
		if len(ids) == 0 {
			continue
		}
		row := IndexedFactSummary{f.Seq, f.At, f.Type, f.Actor, scalarFields(payload)}
		for id := range ids {
			k := bucket(id)
			if out[k] == nil {
				out[k] = itemPart{}
			}
			out[k][id] = append(out[k][id], row)
		}
	}
	return out
}

func (s *Store) itemPart(ctx context.Context, id, digest string) (itemPart, error) {
	part := itemPart{}
	if digest == "" {
		return part, nil
	}
	raw, _, err := s.c.GetState(ctx, s.state, s.indexKey("item-facts", id)+":"+digest)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&part) != nil || part == nil || partDigest(part) != digest {
		return nil, fmt.Errorf("工作项索引分片损坏")
	}
	return part, nil
}

func partDigest(p itemPart) string {
	b, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (s *Store) updateItems(ctx context.Context, id string, x *ItemFactIndex, fs []Fact) error {
	if x.Parts == nil {
		x.Parts = map[string]string{}
	}
	for k, adds := range itemTail(fs) {
		p, err := s.itemPart(ctx, id, x.Parts[k])
		if err != nil {
			return err
		}
		for item, rows := range adds {
			p[item] = append(p[item], rows...)
		}
		d := partDigest(p)
		if err = s.c.CreateState(ctx, s.state, s.indexKey("item-facts", id)+":"+d, p); err != nil {
			if _, err = s.itemPart(ctx, id, d); err != nil {
				return err
			}
		}
		x.Parts[k] = d
	}
	return nil
}

const maxWindow = 1000

type TraceWindowIndex struct {
	Seq            int
	Stations       []station
	DroppedThrough int
}

func (x *TraceWindowIndex) valid(e checkpointEnvelope) bool {
	return x.Seq == e.Seq && len(x.Stations) <= maxWindow
}

func (x *TraceWindowIndex) advance(id string, h head, fs []Fact) error {
	rows, err := collectStations([]TraceLedger{{id, fs}}, 0)
	if err != nil {
		return err
	}
	x.Seq = h.Seq
	x.Stations = append(x.Stations, rows...)
	sortStations(x.Stations)
	// 事件时间可能乱序。用所有被淘汰站点的最大序号判断 sinceSeq 是否完整。
	if n := len(x.Stations) - maxWindow; n > 0 {
		for _, r := range x.Stations[:n] {
			x.DroppedThrough = max(x.DroppedThrough, r.Seq)
		}
		x.Stations = x.Stations[n:]
	}
	return nil
}

func MergeTraceWindows(lines []TraceLine, windows []*TraceWindowIndex, limit int) (*TraceView, error) {
	var raw []station
	seq := 0
	for _, x := range windows {
		raw = append(raw, x.Stations...)
		seq = max(seq, x.Seq)
	}
	return MergeTraceStations(lines, raw, seq, limit)
}

func (s *Store) indexKey(kind, id string) string { return s.prefix + "idx:" + kind + ":" + id }

func (s *Store) readHead(ctx context.Context, id string) (head, error) {
	return s.readLedgerHead(ctx, id, false)
}

func (s *Store) readLedgerHead(ctx context.Context, id string, required bool) (h head, err error) {
	b, _, err := s.c.GetState(ctx, s.state, s.headKey(id))
	if err == nil && required && len(b) == 0 {
		return h, fmt.Errorf("缺少账本游标")
	}
	if err == nil && len(b) > 0 {
		err = json.Unmarshal(b, &h)
		if err == nil && (h.Seq < 0 || (h.Seq == 0) != (h.Hash == "")) {
			err = fmt.Errorf("账本游标无效")
		}
	}
	return
}

func (s *Store) config() CheckpointConfig { s.ckptMu.Lock(); defer s.ckptMu.Unlock(); return s.ckptCfg }

func (s *Store) indexTail(ctx context.Context, kind, id string, h head, dst checkpointState, known []Fact) ([]Fact, string, bool, error) {
	if !s.config().Enabled || h.Seq == 0 {
		return nil, "", false, nil
	}
	b, etag, err := s.c.GetState(ctx, s.state, s.indexKey(kind, id))
	if err != nil || len(b) == 0 {
		return nil, etag, false, nil
	}
	// 并发刷写可能已把目录推到本次读取的 head 之后，不能拿新 ETag 回写旧状态。
	if known != nil {
		var cursor head
		if json.Unmarshal(b, &cursor) == nil && cursor.Seq > h.Seq {
			return nil, "", false, ErrSnapshotChanged
		}
	}
	e, ok := s.decodeCheckpoint(ctx, b, kind, id, h, dst)
	if !ok {
		return nil, etag, false, nil
	}
	if e.Seq < h.Seq && h.Seq-e.Seq <= len(known) {
		fs := known[len(known)-(h.Seq-e.Seq):]
		return fs, etag, fs[0].Prev == e.Hash, nil
	}
	tail, ok, err := s.loadChainSince(ctx, id, h, e.Seq, e.Hash)
	return tail, etag, ok, err
}

func (s *Store) saveIndex(ctx context.Context, kind, id string, h head, etag string, x checkpointState) error {
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	e := checkpointEnvelope{SchemaVersion: 1, Kind: kind, Ledger: id, Seq: h.Seq, Hash: h.Hash, Codec: "gzip+json", CreatedAt: nowRFC3339()}
	return s.writeCheckpoint(ctx, s.indexKey(kind, id), etag, e, raw, defaultInlineBytes)
}

func indexKinds(kind string) []string {
	switch kind {
	case "view":
		return []string{"unit-summary", "build-history", "item-facts", "trace-window"}
	case "releases":
		return []string{"trace-window"}
	}
	return nil
}

func emptyIndex(kind string) checkpointState {
	switch kind {
	case "unit-summary":
		return &UnitSummaryIndex{}
	case "build-history":
		return &BuildHistoryIndex{}
	case "item-facts":
		return &ItemFactIndex{}
	}
	return &TraceWindowIndex{}
}

func (s *Store) flushIndexes(ctx context.Context, kind, id string, h head, known []Fact, raw []byte) {
	for _, k := range indexKinds(kind) {
		x := emptyIndex(k)
		fs, etag, ok, err := s.indexTail(ctx, k, id, h, x, known)
		if err != nil || ok && len(fs) == 0 {
			continue
		}
		if !ok {
			x = emptyIndex(k)
			if len(known) != h.Seq && k != "unit-summary" {
				known, err = s.loadChain(ctx, id, h, 0)
				if err != nil {
					return
				}
			}
			fs = known
		}
		switch idx := x.(type) {
		case *UnitSummaryIndex:
			var snap viewCheckpointSnapshot
			if json.Unmarshal(raw, &snap) != nil {
				continue
			}
			x = summarize(snap.restore(), h)
		case *BuildHistoryIndex:
			err = idx.advance(fs)
		case *ItemFactIndex:
			err = s.updateItems(ctx, id, idx, fs)
		case *TraceWindowIndex:
			err = idx.advance(id, h, fs)
		}
		if err == nil {
			err = s.saveIndex(ctx, k, id, h, etag, x)
		}
		if err != nil {
			slog.Warn("派生索引写入失败", "kind", k, "seq", h.Seq, "errorType", fmt.Sprintf("%T", err))
		}
	}
}

func (s *Store) LoadUnitSummary(ctx context.Context, id string) (*UnitSummaryIndex, error) {
	h, err := s.readHead(ctx, id)
	if err != nil {
		return nil, err
	}
	var x UnitSummaryIndex
	fs, _, ok, err := s.indexTail(ctx, "unit-summary", id, h, &x, nil)
	if err != nil {
		return nil, err
	}
	if ok {
		if y, err := x.advance(fs, h); y != nil || err != nil {
			return y, err
		}
	}
	v, err := s.LoadView(ctx, id)
	if err != nil {
		return nil, err
	}
	if v.Seq != h.Seq {
		h, err = s.readHead(ctx, id)
		if err != nil {
			return nil, err
		}
		if v.Seq != h.Seq {
			return nil, ErrSnapshotChanged
		}
	}
	return summarize(v, h), nil
}

func (s *Store) LoadBuildHistory(ctx context.Context, id string) (*BuildHistoryIndex, error) {
	h, err := s.readHead(ctx, id)
	if err != nil {
		return nil, err
	}
	var x BuildHistoryIndex
	fs, _, ok, err := s.indexTail(ctx, "build-history", id, h, &x, nil)
	if err != nil {
		return nil, err
	}
	if !ok {
		x = BuildHistoryIndex{}
		fs, err = s.Load(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	if err := x.advance(fs); err != nil {
		return nil, err
	}
	return &x, nil
}

func (s *Store) LoadItemFactSummaries(ctx context.Context, id, item string) ([]IndexedFactSummary, error) {
	h, err := s.readHead(ctx, id)
	if err != nil {
		return nil, err
	}
	var x ItemFactIndex
	fs, _, ok, err := s.indexTail(ctx, "item-facts", id, h, &x, nil)
	if err != nil {
		return nil, err
	}
	k := bucket(item)
	if ok {
		if p, err := s.itemPart(ctx, id, x.Parts[k]); err == nil {
			return append(p[item], itemTail(fs)[k][item]...), nil
		}
	}
	fs, err = s.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	return itemTail(fs)[k][item], nil
}

func (s *Store) LoadTraceWindow(ctx context.Context, id string, limit, since int) (*TraceWindowIndex, error) {
	if limit > 0 && limit <= 500 {
		h, err := s.readHead(ctx, id)
		if err != nil {
			return nil, err
		}
		var x TraceWindowIndex
		fs, _, ok, err := s.indexTail(ctx, "trace-window", id, h, &x, nil)
		if err != nil {
			return nil, err
		}
		if ok {
			if err = x.advance(id, h, fs); err != nil {
				return nil, err
			}
			if since <= 0 || since >= x.DroppedThrough {
				if since > 0 {
					rows := x.Stations[:0]
					for _, r := range x.Stations {
						if r.Seq > since {
							rows = append(rows, r)
						}
					}
					x.Stations = rows
				}
				return &x, nil
			}
		}
	}
	fs, err := s.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := collectStations([]TraceLedger{{id, fs}}, since)
	return &TraceWindowIndex{Seq: len(fs), Stations: rows}, err
}
