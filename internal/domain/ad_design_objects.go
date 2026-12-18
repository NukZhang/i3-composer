package domain

import (
	"encoding/json"
	"reflect"
	"strings"
)

// 设计对象遍历（Gitee #IL48ZS T5）。
//
// 确认字段保护与差异预览都要回答同一个问题：「这份契约里有哪些可被单独确认的设计
// 对象，它们各自的稳定键与对象路径是什么」。这个问题必须只有一处答案——每个块各写
// 一遍 switch，新增一块就会有一处漏掉，而漏掉的恰好是「已确认对象被悄悄改掉」。
//
// 这里用反射按「切片元素内嵌 ADMeta」这条规则找对象：新增一个带 ADMeta 的块，不改
// 本文件就自动纳入保护与差异。聚合下的实体/命令/表下的列等子对象同样适用。
//
// 只读：不就地改写任何对象，返回的是引用与快照值；需要改的地方用 adCloneContract
// 先深拷贝，再经指针改副本。

// adDesignObject 是契约里一个可被单独确认/比较的设计对象。
type adDesignObject struct {
	// Block 是顶层块名（JSON 字段名），例如 aggregates。
	Block string
	// Path 是对象路径，例如 aggregates[0].commands[2]。
	Path string
	// Key 是跨快照对齐用的稳定键：有 ID 用 ID，没有 ID 的对象（追溯边）用四元组。
	Key string
	// ID 是稳定 ID；追溯边没有 ID 时为空。
	ID string
	// Meta 指向对象内嵌的 ADMeta（可读可写，写改的是传入契约本身）。
	Meta *ADMeta
	// Label 是给人看的对象标签（ID 或键）。
	Label string
	// canon 是去掉元数据之后的规范 JSON：内容比较只看它。
	canon string
	// fields 是去掉元数据之后的 JSON 字段（omitempty 生效），用于写「旧值 → 新值」。
	fields map[string]string
}

// adMetaJSONKeys 是 ADMeta 平铺进各对象的 JSON 键，不参与「内容有没有变」的比较。
//
// 为什么不比 decisionStatus：从 confirmed 变成 open 就是显式撤销确认这个动作本身，
// 把它算成内容变化会让撤销永远做不到。
var adMetaJSONKeys = map[string]bool{
	"provenance": true, "confidence": true, "decisionStatus": true,
	"source": true, "version": true, "confirmedBy": true, "confirmedAt": true,
}

// adDesignObjects 列出契约里全部可被单独确认的设计对象（顺序为结构顺序，稳定）。
func adDesignObjects(c *ADContract) []adDesignObject {
	if c == nil {
		return nil
	}
	out := []adDesignObject{}
	adCollectObjects(reflect.ValueOf(c).Elem(), "", &out)
	return out
}

// adCollectObjects 递归收集一个结构体下的全部 ADMeta 对象。
//
// 结构体自身不是对象（它只是容器），它的每个「元素内嵌 ADMeta 的切片」是对象块；
// 对象内部若还有同类切片（聚合下的命令、表下的列），继续往下走。
func adCollectObjects(v reflect.Value, prefix string, out *[]adDesignObject) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // 未导出字段不碰
			continue
		}
		fv := v.Field(i)
		if fv.Kind() != reflect.Slice || fv.Type().Elem().Kind() != reflect.Struct {
			continue
		}
		if !adObjectType(fv.Type().Elem()) {
			continue
		}
		block := adBlockName(f)
		for j := 0; j < fv.Len(); j++ {
			ev := fv.Index(j)
			path := prefix + block + "[" + itoa(j) + "]"
			obj := adObjectOf(block, path, ev)
			*out = append(*out, obj)
			// 子对象：同一条规则继续往下走（聚合、表、时序都有）。
			adCollectObjects(ev, path+".", out)
		}
	}
}

// adBlockName 取一个字段在 JSON 里的块名。
func adBlockName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	name := strings.Split(tag, ",")[0]
	if name == "" || name == "-" {
		return f.Name
	}
	return name
}

// adObjectType 判断一个结构体类型算不算设计对象：内嵌 ADMeta（可被确认/保护），
// 或者有稳定 ID 字段（v2 的组件与实体没有 ADMeta，但它们仍是可按 ID 对齐的对象）。
//
// 两条件分开的理由：确认保护只对带 ADMeta 的对象成立，而差异预览要覆盖全部能按 ID
// 对齐的块——一份组件被删掉却不显示在差异里，预览就失去了意义。
func adObjectType(t reflect.Type) bool {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type == reflect.TypeOf(ADMeta{}) {
			return true
		}
		if f.Name == "ID" && f.Type.Kind() == reflect.String {
			return true
		}
	}
	return false
}

// adObjectOf 从一个对象值取出键、路径、元数据指针与规范内容。
func adObjectOf(block, path string, ev reflect.Value) adDesignObject {
	o := adDesignObject{Block: block, Path: path}
	t := ev.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type == reflect.TypeOf(ADMeta{}) {
			o.Meta = ev.Field(i).Addr().Interface().(*ADMeta)
		}
	}
	if id := adStringField(ev, "ID"); id != "" {
		o.ID = id
	}
	switch {
	case o.ID != "":
		o.Key = "id:" + o.ID
	case ev.Type() == reflect.TypeOf(ADTraceLink{}):
		// 追溯边自身没有 ID：它是一条关系，键由两端与类型构成。
		o.Key = "trace:" + adStringField(ev, "FromType") + ":" + adStringField(ev, "FromID") +
			":" + adStringField(ev, "ToType") + ":" + adStringField(ev, "ToID")
	default:
		// 没有稳定 ID 的对象按路径对齐：它本来就无法被跨快照引用，
		// 用路径是最不坏的键，也不会把两个不同对象错配到一起。
		o.Key = "path:" + path
	}
	o.Label = o.ID
	if o.Label == "" {
		o.Label = strings.TrimPrefix(o.Key, "trace:")
	}
	o.fields = adMetaFreeFields(ev)
	o.canon = adCanonicalFields(o.fields)
	return o
}

// adStringField 读一个字符串字段（按 Go 字段名）；字段不存在时返回空串。
func adStringField(v reflect.Value, name string) string {
	f := v.FieldByName(name)
	if !f.IsValid() || f.Kind() != reflect.String {
		return ""
	}
	return strings.TrimSpace(f.String())
}

// adMetaFreeFields 把对象编码成「JSON 键 → 值文本」，去掉元数据键与子对象块。
//
// 用 JSON 编码而不是逐字段读反射：omitempty 只在编码时生效，零值字段不出现，
// 「旧快照没写 type、新快照写了 type」才能被正确看成一次改动。
//
// 子对象块（聚合下的命令、表下的列等）同样从这里排除：它们各自是独立条目，
// 挂在父条目的 Children 上。不排除的话，删掉一条命令会让父对象在差异里显示成
// 「commands 字段改了」——父对象自己的字段其实一个字都没动。
func adMetaFreeFields(v reflect.Value) map[string]string {
	raw, err := json.Marshal(v.Interface())
	if err != nil {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	nested := adNestedBlockKeys(v.Type())
	out := make(map[string]string, len(m))
	for k, val := range m {
		if adMetaJSONKeys[k] || nested[k] {
			continue
		}
		out[k] = string(val)
	}
	return out
}

// adNestedBlockKeys 列出结构体里「元素内嵌 ADMeta 的切片」的 JSON 键：它们是子对象块。
func adNestedBlockKeys(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" || f.Type.Kind() != reflect.Slice || f.Type.Elem().Kind() != reflect.Struct {
			continue
		}
		if adObjectType(f.Type.Elem()) {
			out[adBlockName(f)] = true
		}
	}
	return out
}

// adCanonicalFields 把字段集合拼成规范串：键排序，同一内容永远同一串。
func adCanonicalFields(fields map[string]string) string {
	keys := SortedKeys(fields)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(fields[k])
		b.WriteByte('\n')
	}
	return b.String()
}

// adObjectIndex 按「块 + 父路径 + 稳定键」给对象建索引。
//
// 为什么索引键不只带块名：稳定 ID 全局唯一是校验的要求（ID_DUPLICATE 会报），
// 但索引不该依赖它来保证正确。两份设计里同名块 + 同 ID 的对象可能不止一处
// （顶层实体 ENT-001 与某聚合下的实体 ENT-001 都叫 entities[?]；一份还没过校验的
// 设计里两处用同一个 ID 也是可能的）。键里带上父路径，这些情况各自对齐，
// 不会有一个对象被静默吞掉——差异预览「看不见」一处改动比多报一条更糟。
//
// 输出条目里仍用对象自己的 Key（不带块名与父路径）：块名已单独成字段，
// 父路径在 Path 里。
func adObjectIndex(c *ADContract) map[string]adDesignObject {
	out := map[string]adDesignObject{}
	for _, o := range adDesignObjects(c) {
		out[adObjectIndexKeyOf(o)] = o
	}
	return out
}

// adObjectIndexKeyOf 是对象在索引里的键。
func adObjectIndexKeyOf(o adDesignObject) string {
	return o.Block + "\x00" + adObjectParentPath(o.Path) + "\x00" + o.Key
}

// adObjectParentPath 取对象路径的父路径（父对象路径带尾点，与子对象路径的写法一致）。
func adObjectParentPath(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[:i+1]
	}
	return ""
}

// ADFieldChange 是一处字段改动：字段名、截断后的前后值。
type ADFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// adFieldChanges 比对两个对象的字段，返回稳定排序的改动列表。
//
// 值截断到 ADDiffValueLimit 个字符：业务正文可能很长，差异预览不该把整段搬来搬去。
func adFieldChanges(before, after map[string]string) []ADFieldChange {
	seen := map[string]bool{}
	for k := range before {
		seen[k] = true
	}
	for k := range after {
		seen[k] = true
	}
	out := []ADFieldChange{}
	for _, k := range SortedKeys(seen) {
		b, a := before[k], after[k]
		if b == a {
			continue
		}
		out = append(out, ADFieldChange{
			Field: k, Before: adTruncate(adFieldText(b)), After: adTruncate(adFieldText(a)),
		})
	}
	return out
}

// adFieldText 把 JSON 值还原成可读文本：字符串去引号，其余原样。
func adFieldText(raw string) string {
	if raw == "" {
		return ""
	}
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err == nil {
		return s
	}
	return raw
}

// ADDiffValueLimit 是差异预览里单值的最大字符数。
const ADDiffValueLimit = 120

// adTruncate 按符文截断，超出部分用省略号标记。
func adTruncate(s string) string {
	r := []rune(s)
	if len(r) <= ADDiffValueLimit {
		return s
	}
	return string(r[:ADDiffValueLimit]) + "…"
}

// itoa 是 strconv.Itoa 的本地别名：本文件只需要它拼路径，避免为一个调用引包。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
