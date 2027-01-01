package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

const CheckpointSchemaVersion = 1
const defaultInlineBytes = 1536 * 1024

type CheckpointConfig struct {
	Enabled        bool
	Interval       int // 0 只读
	MaxInlineBytes int
	AsyncWrite     bool
}

func DefaultCheckpointConfig() CheckpointConfig {
	return CheckpointConfig{Enabled: true, Interval: 200, MaxInlineBytes: defaultInlineBytes, AsyncWrite: true}
}

// Shared 每次可能产生新的 Store，配置和刷写互斥必须随原账本共享。
type checkpointControl struct {
	ckptMu       sync.Mutex
	ckptCfg      CheckpointConfig
	ckptInflight map[string]bool
}

func (s *Store) SetCheckpointConfig(cfg CheckpointConfig) {
	if cfg.MaxInlineBytes <= 0 || cfg.MaxInlineBytes > defaultInlineBytes {
		cfg.MaxInlineBytes = defaultInlineBytes
	}
	s.ckptMu.Lock()
	defer s.ckptMu.Unlock()
	s.ckptCfg = cfg
}

type checkpointEnvelope struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Ledger        string `json:"ledger"`
	Seq           int    `json:"seq"`
	Hash          string `json:"hash"`
	Codec         string `json:"codec"`
	PayloadSHA256 string `json:"payloadSha256"`
	InlineB64     string `json:"inlineB64,omitempty"`
	ChunkCount    int    `json:"chunkCount,omitempty"`
	CreatedAt     string `json:"createdAt"`
}

// 旧单元快照没有保存对话窗口外的规格和分支基线，必须从事实链重建。
// 只切换 view 的键和分片版本，其他投影与只读索引仍可复用。
func checkpointVersion(kind string) int {
	if kind == "view" {
		return 2
	}
	return CheckpointSchemaVersion
}

func (s *Store) checkpointKey(kind, ledger string) string {
	return fmt.Sprintf("%sckpt:%s:%s:v%d:latest", s.prefix, kind, ledger, checkpointVersion(kind))
}

func (s *Store) partKey(e checkpointEnvelope, i int) string {
	return fmt.Sprintf("%sckpt:%s:%s:v%d:%d:%s:part:%d", s.prefix, e.Kind, e.Ledger, e.SchemaVersion, e.Seq, shortHash(e.Hash), i)
}

// 摘要同时绑定游标与压缩内容，避免只改序号或挪用另一条链的载荷。
func (e checkpointEnvelope) digest(data []byte) string {
	h := sha256.New()
	e.InlineB64 = ""
	e.PayloadSHA256 = ""
	_ = json.NewEncoder(h).Encode(e)
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

type checkpointPart struct {
	Data []byte `json:"data"`
}

type checkpointState interface {
	valid(checkpointEnvelope) bool
}

func (s *Store) decodeCheckpoint(ctx context.Context, raw []byte, kind, ledger string, h head, dst checkpointState) (checkpointEnvelope, bool) {
	var e checkpointEnvelope
	if json.Unmarshal(raw, &e) != nil || e.SchemaVersion != checkpointVersion(kind) ||
		e.Kind != kind || e.Ledger != ledger || e.Codec != "gzip+json" ||
		e.Seq <= 0 || e.Seq > h.Seq || e.Hash == "" ||
		e.ChunkCount < 0 || (e.ChunkCount == 0) != (e.InlineB64 != "") {
		return e, false
	}
	data, err := base64.StdEncoding.DecodeString(e.InlineB64)
	if err != nil {
		return e, false
	}
	for i := 0; i < e.ChunkCount; i++ {
		raw, _, err := s.c.GetState(ctx, s.state, s.partKey(e, i))
		var part checkpointPart
		if err != nil || json.Unmarshal(raw, &part) != nil || len(part.Data) == 0 {
			return e, false
		}
		data = append(data, part.Data...)
	}
	if e.PayloadSHA256 != e.digest(data) {
		return e, false
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return e, false
	}
	defer zr.Close()
	dec := json.NewDecoder(zr)
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return e, false
	}
	return e, dst.valid(e)
}

func (s *Store) writeCheckpoint(ctx context.Context, key, etag string, e checkpointEnvelope, raw []byte, size int) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	data := buf.Bytes()
	if len(data) <= size {
		e.InlineB64 = base64.StdEncoding.EncodeToString(data)
	} else {
		// 先落齐不可变分片；重试时只复用内容相同的已有分片。
		for off := 0; off < len(data); off += size {
			part := checkpointPart{data[off:min(off+size, len(data))]}
			k := s.partKey(e, e.ChunkCount)
			if err := s.c.CreateState(ctx, s.state, k, part); err != nil {
				old, _, readErr := s.c.GetState(ctx, s.state, k)
				var saved checkpointPart
				if readErr != nil || json.Unmarshal(old, &saved) != nil || !bytes.Equal(saved.Data, part.Data) {
					return err
				}
			}
			e.ChunkCount++
		}
	}
	e.PayloadSHA256 = e.digest(data)
	if etag == "" {
		return s.c.CreateState(ctx, s.state, key, e)
	}
	_, err := s.c.SetState(ctx, s.state, key, e, etag)
	return err
}

func (s *Store) flushCheckpoint(ctx context.Context, cfg CheckpointConfig, key, etag, kind, ledger string, h head, state any, tail []Fact) {
	s.ckptMu.Lock()
	if s.ckptInflight[key] {
		s.ckptMu.Unlock()
		return
	}
	s.ckptInflight[key] = true
	s.ckptMu.Unlock()
	// 返回后 BFF 会给投影补目录和评审；先冻结字节，后台不再接触调用方的对象。
	raw, err := json.Marshal(state)
	write := func() {
		defer func() { s.ckptMu.Lock(); delete(s.ckptInflight, key); s.ckptMu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err == nil {
			e := checkpointEnvelope{SchemaVersion: checkpointVersion(kind), Kind: kind, Ledger: ledger, Seq: h.Seq, Hash: h.Hash, Codec: "gzip+json", CreatedAt: nowRFC3339()}
			err = s.writeCheckpoint(ctx, key, etag, e, raw, cfg.MaxInlineBytes)
			if err == nil {
				s.flushIndexes(ctx, kind, ledger, h, tail, raw)
			}
		}
		if err != nil {
			slog.Warn("快照写入失败", "kind", kind, "seq", h.Seq, "errorType", fmt.Sprintf("%T", err))
		}
	}
	if cfg.AsyncWrite {
		go write()
	} else {
		write()
	}
}

// 装载只以首次读取的 head 为准。快照损坏时绕开短期缓存，重新核验整条事实链。
func loadProjection[T, V any, S interface {
	*T
	checkpointState
}](ctx context.Context, s *Store, kind, ledger string, project func(S, string, []Fact) (*V, S, error)) (*V, error) {
	s.ckptMu.Lock()
	cfg := s.ckptCfg
	s.ckptMu.Unlock()
	raw, _, err := s.c.GetState(ctx, s.state, s.headKey(ledger))
	if err != nil {
		return nil, err
	}
	var h head
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &h); err != nil {
			return nil, fmt.Errorf("head 损坏 %s: %w", ledger, err)
		}
	}
	var base S
	var tail []Fact
	key := s.checkpointKey(kind, ledger)
	var etag string
	var repair bool
	if cfg.Enabled && h.Seq > 0 {
		var getErr error
		raw, etag, getErr = s.c.GetState(ctx, s.state, key)
		if getErr == nil && len(raw) > 0 {
			repair = true
			candidate := S(new(T))
			if e, ok := s.decodeCheckpoint(ctx, raw, kind, ledger, h, candidate); ok {
				var linked bool
				tail, linked, err = s.loadChainSince(ctx, ledger, h, e.Seq, e.Hash)
				if err != nil {
					return nil, err
				}
				if linked {
					base = candidate
					repair = false
				}
			}
		}
	}
	if base == nil && h.Seq > 0 {
		if !repair && s.cache != nil {
			tail = s.cache.get(s.prefix, ledger, h)
		}
		if repair || tail == nil {
			tail, err = s.loadChain(ctx, ledger, h, 0)
			if err != nil {
				return nil, err
			}
			s.cache.put(s.prefix, ledger, h, tail)
		}
	}
	view, state, err := project(base, ledger, tail)
	if err != nil {
		return nil, err
	}
	if cfg.Enabled && cfg.Interval > 0 && (repair || len(tail) >= cfg.Interval) {
		s.flushCheckpoint(ctx, cfg, key, etag, kind, ledger, h, state, tail)
	}
	return view, nil
}
