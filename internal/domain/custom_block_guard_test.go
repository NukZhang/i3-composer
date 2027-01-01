package domain

import (
	"strings"
	"testing"
)

func TestCustomBlockGuard(t *testing.T) {
	for _, marker := range []string{"// === HUMAN-CUSTOM-START:calc-heat-load ===", "-- === HUMAN-CUSTOM-START:calc-heat-load ===", "<!-- HUMAN-CUSTOM-START:calc-heat-load -->"} {
		block := marker + "\r\n x\r\n" + strings.Replace(marker, "START", "END", 1)
		if v := VerifyCustomBlocksPreserved(block, "before\n"+block+"\nafter"); len(v) > 0 {
			t.Fatal(v)
		}
		for reason, next := range map[string]string{"missing": "", "modified": strings.Replace(block, " x", "x", 1), "duplicate_id": block + "\n" + block, "unclosed": marker, "nested": strings.Replace(block, " x", strings.Replace(marker, "calc", "other", 1), 1)} {
			if v := VerifyCustomBlocksPreserved(block, next); len(v) == 0 || reason != "nested" && (v[0].Reason != reason || v[0].BlockID != "calc-heat-load") {
				t.Fatal(reason, v)
			}
		}
	}
}
