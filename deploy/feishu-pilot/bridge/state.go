package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

var (
	errState      = errors.New("试点状态不可用")
	errQueueFull  = errors.New("试点待投递队列已满")
	errNotSent    = errors.New("确认未发送")
	errRateLimit  = errors.New("平台限流，确认未发送")
	errBeforeSend = errors.New("发送尚未开始")
)

const (
	queueLimit         = 400
	cardActivityWindow = 14 * 24 * time.Hour
)

type session struct {
	ID       string
	Dispatch string
}

type delivery struct {
	ID      string
	Kind    string
	Content json.RawMessage
	Status  string
	Card    *cardBinding `json:",omitempty"`
	Retries int          `json:",omitempty"`
	RetryAt time.Time    `json:",omitzero"`
}

type cardBinding struct {
	DecisionID, Nonce, MessageID string
}

type state struct {
	Scope    string
	Session  session
	Nonce    string `json:",omitempty"` // 兼容旧存档。未绑定原生决策与飞书回执的旧卡永不提交。
	Cursor   string
	Queue    []delivery
	Retired  map[string]deliveryReceipt `json:",omitempty"`
	reserved bool
}

type deliveryReceipt struct {
	Status     string
	Card       *cardBinding `json:",omitempty"`
	RecordedAt time.Time    `json:",omitzero"`
}

func (r deliveryReceipt) activeCard(now time.Time) bool {
	return r.Status == "sent" && r.Card != nil && !r.RecordedAt.IsZero() && now.Before(r.RecordedAt.Add(cardActivityWindow))
}

func lockWriter(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "writer.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, errState
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errState
	}
	return f, nil
}

func stable(parts ...string) string {
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:20])
}

func openState(dir string, s scope) (state, error) {
	key := s.digest()
	file := filepath.Join(dir, "delivery.json")
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return state{Scope: key}, nil
	}
	var current state
	if err != nil || len(data) > 32<<20 || decode(data, &current) != nil || current.Scope != key {
		return state{}, errState
	}
	// 旧卷的终态行在读入时迁移为小回执。游标、会话、nonce 和卡片回执继续可读。
	old := current.Queue
	current.Queue = nil
	for _, item := range old {
		if item.Status == "queued" {
			current.Queue = append(current.Queue, item)
		} else {
			current.keepReceipt(item.ID, deliveryReceipt{Status: item.Status, Card: item.Card})
		}
	}
	return current, nil
}

func (s *state) enqueue(id, kind string, message any) error {
	return s.enqueueItem(delivery{ID: id, Kind: kind}, message)
}

func (s *state) enqueueItem(newItem delivery, message any) error {
	if s.hasDelivery(newItem.ID) {
		return nil
	}
	content, err := json.Marshal(message)
	if err != nil || len(content) > 40<<10 {
		return errState
	}
	if s.pendingCount() >= queueLimit {
		return errQueueFull
	}
	newItem.Content, newItem.Status = content, "queued"
	s.Queue = append(s.Queue, newItem)
	return nil
}

func (s *state) hasDelivery(id string) bool {
	if _, ok := s.Retired[id]; ok {
		return true
	}
	return slices.ContainsFunc(s.Queue, func(item delivery) bool { return item.ID == id })
}

func (s *state) pendingCount() int {
	if s.reserved {
		return len(s.Queue) + 1
	}
	return len(s.Queue)
}

func (s *state) cardDelivery(id string, now time.Time) (active, attempted bool, last time.Time) {
	for _, item := range s.Queue {
		if item.Card != nil && item.Card.DecisionID == id {
			return true, true, time.Time{}
		}
	}
	for _, receipt := range s.Retired {
		if receipt.Card != nil && receipt.Card.DecisionID == id {
			attempted = true
			if receipt.activeCard(now) {
				return true, true, time.Time{}
			}
			if receipt.RecordedAt.After(last) {
				last = receipt.RecordedAt
			}
		}
	}
	return false, attempted, last
}

func (s *state) keepReceipt(id string, receipt deliveryReceipt) {
	if s.Retired == nil {
		s.Retired = make(map[string]deliveryReceipt)
	}
	s.Retired[id] = receipt
}

func (s *state) updateDelivery(id, status, messageID string) bool {
	receipt, ok := s.Retired[id]
	if !ok {
		i := slices.IndexFunc(s.Queue, func(item delivery) bool { return item.ID == id })
		if i < 0 {
			return false
		}
		receipt.Card = s.Queue[i].Card
		s.Queue = slices.Delete(s.Queue, i, i+1)
	} else if receipt.Status != "unknown" {
		return false
	}
	if receipt.Card != nil && status == "sent" {
		card := *receipt.Card
		card.MessageID = messageID
		receipt.Card = &card
	}
	receipt.Status = status
	receipt.RecordedAt = time.Now().UTC()
	s.keepReceipt(id, receipt)
	return true
}

func (s *state) restoreUnsent(item delivery, delay time.Duration) {
	delete(s.Retired, item.ID)
	s.reserved = false
	if delay > 0 {
		item.Retries++
		item.RetryAt = time.Now().Add(delay).UTC()
		s.Queue = append(s.Queue, item)
		return
	}
	s.Queue = append([]delivery{item}, s.Queue...)
}

func (s *state) deliveryCounts() map[string]int {
	counts := make(map[string]int)
	if len(s.Queue) > 0 {
		counts["queued"] = len(s.Queue)
	}
	for _, r := range s.Retired {
		counts[r.Status]++
	}
	return counts
}

func persist(dir string, current state) error {
	f, err := os.CreateTemp(dir, ".delivery-*")
	if err != nil {
		return errState
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if json.NewEncoder(f).Encode(current) != nil || f.Sync() != nil || f.Close() != nil ||
		os.Rename(f.Name(), filepath.Join(dir, "delivery.json")) != nil {
		return errState
	}
	d, err := os.Open(dir)
	if err != nil {
		return errState
	}
	defer d.Close()
	if d.Sync() != nil {
		return errState
	}
	return nil
}
