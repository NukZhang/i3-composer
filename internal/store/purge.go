package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// ProjectDeleteStartedPayload 记录项目进入两阶段彻底删除写栅栏（#IL7NK9）。
type ProjectDeleteStartedPayload struct {
	ID    string `json:"id"`
	JobID string `json:"jobId"`
	By    string `json:"by,omitempty"`
	At    string `json:"at,omitempty"`
}

// ProjectDeletedPayload 记录项目已完成外部与本地专属数据销毁的极简无敏墓碑事实（#IL7NK9）。
type ProjectDeletedPayload struct {
	ID            string   `json:"id"`
	JobID         string   `json:"jobId,omitempty"`
	By            string   `json:"by,omitempty"`
	At            string   `json:"at,omitempty"`
	PurgedUnits   []string `json:"purgedUnits,omitempty"`
	DeletedRepos  []string `json:"deletedRepos,omitempty"`
	UnlinkedRepos []string `json:"unlinkedRepos,omitempty"`
}

// UnitPurgeStartedPayload 记录交付单元进入彻底删除写栅栏（#IL7NK9）。
type UnitPurgeStartedPayload struct {
	ID         string `json:"id"`
	Proj       string `json:"proj,omitempty"`
	CreatedSeq int    `json:"createdSeq,omitempty"`
	JobID      string `json:"jobId"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
}

// UnitPurgedPayload 记录交付单元已完成专属账本/目录/托管仓库销毁的终态墓碑事实（#IL7NK9）。
type UnitPurgedPayload struct {
	ID           string `json:"id"`
	Proj         string `json:"proj,omitempty"`
	CreatedSeq   int    `json:"createdSeq,omitempty"`
	JobID        string `json:"jobId,omitempty"`
	By           string `json:"by,omitempty"`
	At           string `json:"at,omitempty"`
	DeletedRepo  string `json:"deletedRepo,omitempty"`
	UnlinkedRepo string `json:"unlinkedRepo,omitempty"`
}

// PurgeLedgerResult 记录单实体专属账本物理擦除的真实删除键统计。
type PurgeLedgerResult struct {
	Ledger         string `json:"ledger"`
	FactKeys       int    `json:"factKeys"`
	CheckpointKeys int    `json:"checkpointKeys"`
	IndexKeys      int    `json:"indexKeys"`
	HeadDeleted    bool   `json:"headDeleted"`
	TotalDeleted   int    `json:"totalDeleted"`
}

var sha256DigestRe = regexp.MustCompile(`sha256:[0-9a-f]{64}`)

// PurgeLedger 物理擦除某条单实体专属账本的全部事实键、head 游标、Checkpoint 快照与分片、
// 全部派生读索引（含 item-facts 内容寻址分片），并立即清空进程内读缓存。
//
// 安全与断点可重试不变量：
//   - 仅用于单实体专属账本（单元账本、portal:*、webhooks:*、@session/*、@dispatch/*），绝不用于共享全局账本；
//   - 事实键严格按 seq 从旧到新删除、head 游标最后删除：若中途进程崩溃，重试时从 head 倒溯至已删断口即可优雅续清，不留孤儿；
//   - 等待该账本可能正在进行的后台异步 Checkpoint 刷写结束，避免删完又被后台回写复活。
func (s *Store) PurgeLedger(ctx context.Context, entityID string) (PurgeLedgerResult, error) {
	entityID = strings.TrimSpace(entityID)
	res := PurgeLedgerResult{Ledger: entityID}
	if s == nil || entityID == "" {
		return res, nil
	}

	// 1) 短暂等待针对该账本的异步快照刷写完成，防止刚删键又被并发回写。
	s.waitCheckpointInflight(ctx, entityID)

	// 2) 删除 Checkpoint 快照（含 v2 与可能遗留的 v1 及其分片）。
	ckptKeys := []string{
		s.checkpointKey("view", entityID),
		fmt.Sprintf("%sckpt:view:%s:v1:latest", s.prefix, entityID),
	}
	seenCkpt := map[string]bool{}
	for _, key := range ckptKeys {
		if seenCkpt[key] {
			continue
		}
		seenCkpt[key] = true
		n, err := s.deleteEnvelopeAndParts(ctx, key)
		if err != nil {
			return res, err
		}
		res.CheckpointKeys += n
	}

	// 3) 删除全部派生只读索引（含 item-facts 的全部内容寻址分片）。
	for _, kind := range indexKinds("view") {
		idxKey := s.indexKey(kind, entityID)
		if kind == "item-facts" {
			n, err := s.deleteItemFactShards(ctx, entityID, idxKey)
			if err != nil {
				return res, err
			}
			res.IndexKeys += n
		}
		n, err := s.deleteEnvelopeAndParts(ctx, idxKey)
		if err != nil {
			return res, err
		}
		res.IndexKeys += n
	}

	// 4) 从 head 收集全链事实键，按 seq 从旧到新逐一物理删除，最后删 head 游标。
	rawHead, _, err := s.c.GetState(ctx, s.state, s.headKey(entityID))
	if err != nil {
		return res, err
	}
	if len(rawHead) > 0 {
		var h head
		if err := json.Unmarshal(rawHead, &h); err == nil && h.Seq > 0 && h.Hash != "" {
			var keys []string
			for seq, hash := h.Seq, h.Hash; seq > 0 && hash != ""; {
				fk := s.factKey(entityID, seq, hash)
				raw, _, err := s.c.GetState(ctx, s.state, fk)
				if err != nil {
					return res, err
				}
				if len(raw) == 0 {
					// 前一轮清理中断后更早的事实键已被删除，停止回溯，继续清空剩余尾部与 head。
					break
				}
				keys = append(keys, fk)
				var f Fact
				if json.Unmarshal(raw, &f) != nil {
					break
				}
				seq--
				hash = f.Prev
			}
			// 反转后从最旧 seq 删到最新 seq，保证中途失败重试时仍可沿 head 回溯找到全部剩余键。
			for i := len(keys) - 1; i >= 0; i-- {
				if err := s.c.DeleteState(ctx, s.state, keys[i]); err != nil {
					return res, err
				}
				res.FactKeys++
			}
		}
		if err := s.c.DeleteState(ctx, s.state, s.headKey(entityID)); err != nil {
			return res, err
		}
		res.HeadDeleted = true
	}

	res.TotalDeleted = res.FactKeys + res.CheckpointKeys + res.IndexKeys
	if res.HeadDeleted {
		res.TotalDeleted++
	}
	s.cache.drop(s.prefix, entityID)
	return res, nil
}

func (s *Store) waitCheckpointInflight(ctx context.Context, entityID string) {
	if s.checkpointControl == nil {
		return
	}
	target := s.checkpointKey("view", entityID)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.ckptMu.Lock()
		busy := s.ckptInflight[target]
		s.ckptMu.Unlock()
		if !busy {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Store) deleteEnvelopeAndParts(ctx context.Context, key string) (int, error) {
	raw, _, err := s.c.GetState(ctx, s.state, key)
	if err != nil {
		return 0, err
	}
	if len(raw) == 0 {
		return 0, nil
	}
	deleted := 0
	var env checkpointEnvelope
	if json.Unmarshal(raw, &env) == nil && env.ChunkCount > 0 {
		for i := 0; i < env.ChunkCount; i++ {
			if err := s.c.DeleteState(ctx, s.state, s.partKey(env, i)); err != nil {
				return deleted, err
			}
			deleted++
		}
	}
	if err := s.c.DeleteState(ctx, s.state, key); err != nil {
		return deleted, err
	}
	return deleted + 1, nil
}

func (s *Store) deleteItemFactShards(ctx context.Context, entityID, idxKey string) (int, error) {
	raw, _, err := s.c.GetState(ctx, s.state, idxKey)
	if err != nil || len(raw) == 0 {
		return 0, err
	}
	var env checkpointEnvelope
	if json.Unmarshal(raw, &env) != nil || env.Codec != "gzip+json" {
		return 0, nil
	}
	var data []byte
	if env.ChunkCount == 0 && env.InlineB64 != "" {
		data, err = base64.StdEncoding.DecodeString(env.InlineB64)
		if err != nil {
			return 0, nil
		}
	} else if env.ChunkCount > 0 {
		for i := 0; i < env.ChunkCount; i++ {
			partRaw, _, gerr := s.c.GetState(ctx, s.state, s.partKey(env, i))
			var part checkpointPart
			if gerr != nil || json.Unmarshal(partRaw, &part) != nil || len(part.Data) == 0 {
				return 0, nil
			}
			data = append(data, part.Data...)
		}
	}
	if len(data) == 0 {
		return 0, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return 0, nil
	}
	defer zr.Close()
	var idx ItemFactIndex
	if err := json.NewDecoder(zr).Decode(&idx); err != nil && err != io.EOF {
		return 0, nil
	}
	deleted := 0
	seen := map[string]bool{}
	for _, digest := range idx.Parts {
		digest = strings.TrimSpace(digest)
		if digest == "" || seen[digest] {
			continue
		}
		seen[digest] = true
		if err := s.c.DeleteState(ctx, s.state, idxKey+":"+digest); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// CollectDigestsFromFacts 从事实载荷中提取全部 sha256:<64位小写hex> 制品摘要并写入 out。
// 基于规范正则做保守全量扫描：绝不漏掉任何新结构字段引用的 CAS 制品，避免 GC 误删存活文件。
func CollectDigestsFromFacts(facts []Fact, out map[string]bool) {
	if out == nil {
		return
	}
	for _, f := range facts {
		if len(f.Payload) == 0 {
			continue
		}
		for _, match := range sha256DigestRe.FindAll(f.Payload, -1) {
			out[string(match)] = true
		}
	}
}

// CollectLiveArtifactDigests 扫描全局共享账本与全部存活单元账本，汇总所有仍被引用的 CAS 制品摘要。
// 任意一条存活账本读取失败均立即中止返回错误，确保 GC 绝不在残缺存活集上误删文件。
func (s *Store) CollectLiveArtifactDigests(ctx context.Context, survivingUnitIDs, extraLedgers []string) (map[string]bool, error) {
	live := map[string]bool{}
	if s == nil {
		return live, nil
	}
	shared := s.Shared()
	for _, name := range []string{"projects", "units", "releases", "agents"} {
		facts, err := shared.Load(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("GC 扫描共享账本 %s 失败：%w", name, err)
		}
		CollectDigestsFromFacts(facts, live)
	}
	seen := map[string]bool{}
	for _, id := range survivingUnitIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		facts, err := s.Load(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("GC 扫描存活单元账本 %s 失败：%w", id, err)
		}
		CollectDigestsFromFacts(facts, live)
	}
	for _, name := range extraLedgers {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		facts, err := s.Load(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("GC 扫描附加账本 %s 失败：%w", name, err)
		}
		CollectDigestsFromFacts(facts, live)
	}
	return live, nil
}

// CollectLiveSessionDigests 扫描全部存活 Super Agent 会话账本，汇总私有转录与附件目录的存活摘要。
func (s *Store) CollectLiveSessionDigests(ctx context.Context, survivingSessionIDs []string) (map[string]bool, error) {
	live := map[string]bool{}
	if s == nil {
		return live, nil
	}
	seen := map[string]bool{}
	for _, sid := range survivingSessionIDs {
		sid = strings.TrimSpace(sid)
		if sid == "" || seen[sid] {
			continue
		}
		seen[sid] = true
		facts, err := s.Load(ctx, SessionLedger(sid))
		if err != nil {
			return nil, fmt.Errorf("GC 扫描存活会话账本 %s 失败：%w", sid, err)
		}
		CollectDigestsFromFacts(facts, live)
	}
	return live, nil
}
