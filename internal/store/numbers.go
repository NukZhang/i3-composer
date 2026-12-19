package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// 数值可逆性自检（Gitee #IL48ZS 阶段 P10-b）。
//
// 事实哈希按 payload 的规范化 JSON 计算，读回时再算一遍；两次必须完全相同，
// 否则 loadChain 判定「事实被篡改」，整本账读不出来。
//
// 问题是状态组件并不按字节保存 JSON：它把数值重新序列化，
// 浮点数按十进制保留 6 位小数（实测 dapr 1.19.2 + state.redis：
// 3.3333333333333335 → 3.333333，97.66666666666667 → 97.666667，
// 0.30000000000000004 → 0.3）。写进去时哈希按原值算，读回时值变了，
// 哈希自然对不上——P10 的评测记录（维度权重 10/3）就是这么把 acceptance
// 单元的账读坏的。
//
// 修法不是放宽校验（那等于拆掉防篡改），而是在写入口拒绝不可逆的值：
// 一条写进去就读不回来的事实，不如当场报错并点名哪个字段。历史事实不做自检——
// 自检只在 writeFact（写路径）里跑，读路径一个字节都没动。
//
// 判据只看「值能不能原样读回」，不看字面量写法。整数（含超过 2^53、状态组件会把
// 它按 float64 改写的那些）都放行：哈希用的 canonicalJSON 把所有数字解成 float64
// 再按最短表示重编码，写入端与读回端落在同一个 float64 上，规范化结果相同
// （实测：Go 写 int64(12345678901234567)，状态组件存成 12345678901234568，
// 两边规范化后都是 1.2345678901234568e+16）。只有「6 位小数写不全」的小数会被拒。
var ErrUnsafeNumber = errors.New("store: 数值在账本上不可逆")

// ledgerNumberScale 是状态组件保留的小数位。写入的浮点数必须是
// 「6 位小数就能写全的值」，读回才与写入值逐位相同。
const ledgerNumberScale = 1_000_000

// verifyLedgerNumbers 检查一份将要落链的 payload 里每个数值能否原样读回。
//
// 报错点名事实类型与字段路径（如 items[0].weight），并给出读回值与量化后的建议，
// 调用方一看就知道是哪条载荷该改。
func verifyLedgerNumbers(typ string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil // 不是合法 JSON 时交给上层的编码/解码错误去报
	}
	bad := findUnsafeNumber(v, "")
	if bad == nil {
		return nil
	}
	if bad.unparsable {
		return fmt.Errorf("%w：事实 %s 的字段 %s 值是 %s，超出账本能表示的范围；"+
			"账本按 payload 哈希校验，值一变就会被判成篡改", ErrUnsafeNumber, typ, bad.path, bad.literal)
	}
	return fmt.Errorf("%w：事实 %s 的字段 %s 值是 %s，读回会变成 %s；"+
		"账本按 payload 哈希校验，值一变就会被判成篡改。请先量化到 6 位小数（%s）",
		ErrUnsafeNumber, typ, bad.path, bad.literal, bad.readBack, bad.quantized)
}

type unsafeNumber struct {
	path       string
	literal    string
	readBack   string
	quantized  string
	unparsable bool
}

// findUnsafeNumber 深度优先找第一个不可逆的数值；map 键排序，结果稳定可复现。
func findUnsafeNumber(v any, path string) *unsafeNumber {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := k
			if path != "" {
				p = path + "." + k
			}
			if bad := findUnsafeNumber(x[k], p); bad != nil {
				return bad
			}
		}
	case []any:
		for i, item := range x {
			if bad := findUnsafeNumber(item, fmt.Sprintf("%s[%d]", path, i)); bad != nil {
				return bad
			}
		}
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return &unsafeNumber{path: path, literal: x.String(), unparsable: true}
		}
		if reversibleLedgerFloat(f) {
			return nil
		}
		return &unsafeNumber{
			path: path, literal: x.String(),
			readBack:  formatLedgerFloat(f),
			quantized: formatShortest(QuantizeLedgerNumber(f)),
		}
	}
	return nil
}

// reversibleLedgerFloat 判一个浮点数写进账本后能否读回同一个值。
//
// 判据就是状态组件的那条规则本身：按 6 位小数重编码后解析回来，必须还是同一个
// float64。整数（含 > 2^53 的大整数）天然满足——它们重编码后没有小数部分；
// 只有「6 位小数写不全」的值会被判成不可逆。
//
// 负零单独拦：`-0` 在 JSON 里是合法数值，重编码后变成 `0`，数值上相等但文本不同，
// 哈希照样对不上（实测：写 `-0.0` 读回 `0`，写 `-1e-9` 读回 `-0`）。
func reversibleLedgerFloat(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v == 0 && math.Signbit(v) {
		return false
	}
	back, err := strconv.ParseFloat(formatLedgerFloat(v), 64)
	return err == nil && back == v
}

// formatLedgerFloat 给出读回值的样子：状态组件的 6 位小数写法。
func formatLedgerFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', 6, 64)
}

// formatShortest 是给报错看的建议值写法（最短、可读）。
func formatShortest(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// QuantizeLedgerNumber 把一个浮点数量化到账本能原样读回的精度（6 位小数）。
//
// 给「值由计算得出、又要落链」的调用方用：评测的权重、评分、上下文预算占用
// 都是除出来的，不量化就会被写入口拒掉。量化只丢 1e-6 以下的位，不改变判定口径
// （评测的通过线是 90，落在 6 位小数之外）。
//
// 结果一律不带负零：`-1e-9` 量化成 `-0` 时，状态组件会把它写成 `0`（符号丢失），
// 哈希照样对不上。负零在数值上没有意义，这里统一收敛成 `0`。
func QuantizeLedgerNumber(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if math.Abs(v) >= 1<<53 {
		// 这个量级上 float64 都是整数，round 不动它；原样返回，避免把大整数写成小数。
		return v
	}
	return normalizeZero(float64(math.Round(v*ledgerNumberScale)) / ledgerNumberScale)
}

// normalizeZero 把负零收敛成 0：`-0 + 0` 在 IEEE 754 下得到 `+0`。
// 状态组件把 `-0` 写成 `0`（符号丢失），不收敛的话哈希照样对不上。
func normalizeZero(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}
