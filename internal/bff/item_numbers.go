package bff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	itemNumbersLog        = "@item-numbers"
	itemNumberAttempts    = 32
	manualItemNumberLimit = 99
)

var errItemIdempotencyConflict = errors.New("同一个幂等键已用于不同的工作项请求")

type itemNumberOperation struct {
	id      string
	actor   string
	command string
}

type itemNumberReservation struct {
	Number  int    `json:"number"`
	Command string `json:"command,omitempty"`
}

func userItemOperation(r *http.Request, c reqCtx, action string, command any) (itemNumberOperation, error) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 128 {
		return itemNumberOperation{}, fmt.Errorf("%w：Idempotency-Key 不能超过 128 字节", errBadRequest)
	}
	if key == "" {
		return itemNumberOperation{id: "item/" + action + "/" + rand.Text(), actor: c.Role.String()}, nil
	}
	// 作用域与命令分开，幂等键重复用于不同内容时必须报告冲突。
	return scopedItemOperation(action, c.Role, []string{action, c.PBC, c.ItemID, c.Role.String(), hex.EncodeToString([]byte(key))}, command)
}

func scopedItemOperation(action string, role Role, scope []string, command any) (itemNumberOperation, error) {
	encoded, err := json.Marshal(command)
	if err != nil {
		return itemNumberOperation{}, err
	}
	key, _ := json.Marshal(scope)
	return itemNumberOperation{
		id:      fmt.Sprintf("item/%s/%x", action, sha256.Sum256(key)),
		actor:   role.String(),
		command: fmt.Sprintf("%x", sha256.Sum256(encoded)),
	}, nil
}

func (s *Server) historicalItemNumber(ctx context.Context, unit string, units *store.UnitsView) (int, error) {
	if units == nil {
		var err error
		units, err = s.loadUnits(ctx)
		if err != nil {
			return 0, err
		}
	}
	if _, removed := units.Removed[unit]; removed {
		return 0, fmt.Errorf("%w：单元 %s 已作废", errNotFound, unit)
	}
	// 保留旧版允许直接向未登记单元建单的行为，当前单元也参与历史取号。
	// 作废后可能复登，已落过的编号仍然保留。
	ids := map[string]bool{unit: true}
	for _, registered := range units.Units {
		ids[registered.ID] = true
	}
	for id := range units.Removed {
		ids[id] = true
	}
	high := 0
	for id := range ids {
		facts, err := s.Log.Load(ctx, id)
		if err != nil {
			return 0, err
		}
		for _, fact := range facts {
			if fact.Type != store.FactItemCreated {
				continue
			}
			// 重复编号可能在投影中互相覆盖，编号上界以落过的创建事实为准。
			var item struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(fact.Payload, &item); err != nil {
				return 0, fmt.Errorf("读取 %s 账本工作项编号：%w", id, err)
			}
			if value, ok := strings.CutPrefix(item.ID, "US-"); ok {
				if n, err := strconv.Atoi(value); err == nil {
					high = max(high, n)
				}
			}
		}
	}
	return high, nil
}

// reserveItemNumber 先在当前前缀的一本编号账上推进游标，再向目标单元落业务事实。
// 预留后失败时只允许同一操作继续使用该号，避免重试和进程切换产生编号碰撞。
func (s *Server) reserveItemNumber(ctx context.Context, op itemNumberOperation, floor, limit int) (string, error) {
	for range itemNumberAttempts {
		facts, err := s.Log.Load(ctx, itemNumbersLog)
		if err != nil {
			return "", err
		}
		high := floor
		for _, fact := range facts {
			if fact.Type != store.FactItemNumberReserved {
				continue
			}
			var reserved itemNumberReservation
			if err := json.Unmarshal(fact.Payload, &reserved); err != nil {
				return "", fmt.Errorf("读取已预留的工作项编号：%w", err)
			}
			// AppendOp 的近期窗口不能覆盖长时间断线后的重试。
			if fact.OpID == op.id {
				return reservedItemID(reserved, op)
			}
			high = max(high, reserved.Number)
		}
		if high >= limit {
			return "", fmt.Errorf("%w：US 编号已到上限 %d", errBadRequest, limit)
		}
		fact, err := s.Log.AppendOp(ctx, itemNumbersLog, op.id, store.FactItemNumberReserved, op.actor,
			itemNumberReservation{Number: high + 1, Command: op.command}, store.AppendCondition{AfterSeq: len(facts)})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if err != nil {
			return "", err
		}
		var reserved itemNumberReservation
		if err := json.Unmarshal(fact.Payload, &reserved); err != nil {
			return "", fmt.Errorf("读取已预留的工作项编号：%w", err)
		}
		return reservedItemID(reserved, op)
	}
	return "", store.ErrAppendBusy
}

func reservedItemID(reserved itemNumberReservation, op itemNumberOperation) (string, error) {
	if reserved.Command != op.command {
		return "", errItemIdempotencyConflict
	}
	if reserved.Number <= 0 {
		return "", fmt.Errorf("账本记录了非法的工作项编号 %d", reserved.Number)
	}
	return fmt.Sprintf("US-%02d", reserved.Number), nil
}

func createdItemFact(facts []store.Fact, opID string) (store.Fact, bool) {
	for i := len(facts) - 1; i >= 0; i-- {
		if facts[i].Type == store.FactItemCreated && facts[i].OpID == opID {
			return facts[i], true
		}
	}
	return store.Fact{}, false
}
