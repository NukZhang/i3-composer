package bff

import (
	"strings"
	"testing"
)

func TestNormalizeBacklogOpinion(t *testing.T) {
	normalized, err := normalizeBacklogOpinion(nil)
	if err != nil || normalized != "" {
		t.Fatalf("旧调用可省略意见：%q %v", normalized, err)
	}
	valid := " \n继续核对 ${VALUE}\t "
	normalized, err = normalizeBacklogOpinion(&valid)
	if err != nil || normalized != "继续核对 ${VALUE}" {
		t.Fatalf("意见应去除首尾空白：%q %v", normalized, err)
	}
	for _, invalid := range []string{" \n", "错误\x00意见", strings.Repeat("甲", 1001)} {
		if _, err := normalizeBacklogOpinion(&invalid); err == nil {
			t.Fatal("非法意见被接受")
		}
	}
}
