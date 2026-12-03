package bff

import (
	"reflect"
	"strings"
	"testing"
)

func TestBacklogComparisonFindsMissingAndAdditionalControls(t *testing.T) {
	prototype := `<main><form><label for="no"> 领料 <span>单号</span></label><input id="no">
	  <label>仓库 <select name="warehouse"><option>默认</option></select></label>
	  <button>登记</button><button>登记</button>
	  <div hidden><button>不应计入</button></div><label>提示文字</label></form></main>`
	runtime := `<main><form><label>领料 单号 <input name="field_reference"></label>
	  <button value="register">登记</button><input type="submit" value="清空"></form></main>`
	report := compareBacklogUI(prototype, runtime)
	if report.Status != "differences" {
		t.Fatalf("未识别表单结构差异：%#v", report)
	}
	var missing, added []string
	for _, diff := range report.Differences {
		if !strings.Contains(diff.Control.Location, "form") {
			t.Fatalf("缺少差异所在的表单路径：%#v", diff)
		}
		switch diff.Side {
		case "prototype":
			missing = append(missing, diff.Control.Label)
		case "runtime":
			added = append(added, diff.Control.Label)
		}
	}
	if !reflect.DeepEqual(missing, []string{"仓库", "登记"}) || !reflect.DeepEqual(added, []string{"清空"}) {
		t.Fatalf("漏报字段或重名动作：缺少 = %v，新增 = %v", missing, added)
	}
}

func TestBacklogComparisonRequiresEvidenceOfNamedControls(t *testing.T) {
	withField := `<label>领料单号 <input type="text"></label>`
	for _, tc := range []struct {
		name, prototype, runtime, result string
	}{
		{"只比较同名同类型的结构", withField, withField, "matched"},
		{"同名但不同控件类型", withField, `<label>领料单号 <textarea></textarea></label>`, "differences"},
		{"原型没有可比结构", `<script>buildUI()</script>`, withField, "unknown"},
		{"运行页面不可用", withField, "", "unknown"},
		{"同名控件分属不同表单", "<form>" + withField + "<button>登记</button></form>",
			"<form>" + withField + "</form><form><button>登记</button></form>", "differences"},
		{"拒绝用无名或隐藏控件宣称通过", `<div aria-hidden="true"><label>单号<input></label></div><input>`, withField, "unknown"},
		{"超出静态比较预算", withField + strings.Repeat(" ", 2<<20), withField, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compareBacklogUI(tc.prototype, tc.runtime); got.Status != tc.result {
				t.Fatalf("比较状态 = %q，期望 %q", got.Status, tc.result)
			}
		})
	}
}
