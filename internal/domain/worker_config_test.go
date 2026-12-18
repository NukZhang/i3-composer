package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPlatformWorkerIDsAndDefaults(t *testing.T) {
	want := []string{"x-ba", "x-ui", "x-architect", "x-fe", "x-reviewer", "x-qa", "x-ops"}
	if len(PlatformWorkerIDs) != len(want) {
		t.Fatalf("PlatformWorkerIDs 数量不符：got=%v want=%v", PlatformWorkerIDs, want)
	}
	for i, id := range want {
		if PlatformWorkerIDs[i] != id {
			t.Fatalf("PlatformWorkerIDs[%d] = %q, want %q", i, PlatformWorkerIDs[i], id)
		}
		if !IsPlatformWorker(id) {
			t.Fatalf("IsPlatformWorker(%q) 应为 true", id)
		}
	}
	for _, invalid := range []string{"", "qa-agent", "dun-agent", "x-proto", "x-unknown"} {
		if IsPlatformWorker(invalid) {
			t.Fatalf("IsPlatformWorker(%q) 应为 false", invalid)
		}
	}

	fe := DefaultWorkerConfig("x-fe")
	if !fe.Enabled || fe.MaxConcurrency != 3 || fe.MaxReworkRounds != 3 || fe.ReviewStrictness != "" {
		t.Fatalf("x-fe 默认配置不符：%+v", fe)
	}
	rev := DefaultWorkerConfig("x-reviewer")
	if !rev.Enabled || rev.MaxConcurrency != 3 || rev.MaxReworkRounds != 0 || rev.ReviewStrictness != "standard" {
		t.Fatalf("x-reviewer 默认配置不符：%+v", rev)
	}
	qa := DefaultWorkerConfig("x-qa")
	if !qa.Enabled || qa.MaxConcurrency != 3 || qa.MaxReworkRounds != 0 || qa.ReviewStrictness != "" {
		t.Fatalf("x-qa 默认配置不符：%+v", qa)
	}
}

func TestValidateAndNormalizeWorkerConfig(t *testing.T) {
	valid, err := ValidateAndNormalizeWorkerConfig(WorkerConfig{
		AgentID:           "  x-reviewer ",
		ModelOverride:     " deepseek-r1 ",
		SystemPromptExtra: "  重点检查事务与乐观锁  ",
		MaxConcurrency:    4,
		Enabled:           true,
		ReviewStrictness:  " STRICT ",
		UpdatedBy:         " DA ",
	})
	if err != nil {
		t.Fatalf("合法配置不应报错：%v", err)
	}
	if valid.AgentID != "x-reviewer" || valid.ModelOverride != "deepseek-r1" ||
		valid.SystemPromptExtra != "重点检查事务与乐观锁" || valid.ReviewStrictness != "strict" ||
		valid.UpdatedBy != "DA" {
		t.Fatalf("规范化结果不对：%+v", valid)
	}

	// x-fe 留空 MaxReworkRounds 自动补齐默认值 3；x-reviewer 留空严格度自动补齐 standard。
	feNorm, err := ValidateAndNormalizeWorkerConfig(WorkerConfig{
		AgentID:        "x-fe",
		MaxConcurrency: 2,
		Enabled:        false,
	})
	if err != nil || feNorm.MaxReworkRounds != 3 || feNorm.Enabled {
		t.Fatalf("x-fe 补齐默认值失败：%+v err=%v", feNorm, err)
	}
	revNorm, err := ValidateAndNormalizeWorkerConfig(WorkerConfig{
		AgentID:        "x-reviewer",
		MaxConcurrency: 2,
		Enabled:        true,
	})
	if err != nil || revNorm.ReviewStrictness != "standard" {
		t.Fatalf("x-reviewer 补齐严格度失败：%+v err=%v", revNorm, err)
	}

	// 4000 个中文 rune 应允许通过，4001 个应拒绝。
	atLimit, err := ValidateAndNormalizeWorkerConfig(WorkerConfig{
		AgentID:           "x-ba",
		MaxConcurrency:    3,
		Enabled:           true,
		SystemPromptExtra: strings.Repeat("规", 4000),
	})
	if err != nil || len([]rune(atLimit.SystemPromptExtra)) != 4000 {
		t.Fatalf("4000 rune 边界应通过：err=%v", err)
	}

	cases := []struct {
		name string
		cfg  WorkerConfig
	}{
		{"非法员工 ID", WorkerConfig{AgentID: "qa-agent", MaxConcurrency: 3}},
		{"并发下限越界", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 0}},
		{"并发上限越界", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 11}},
		{"修复轮次负数", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 3, MaxReworkRounds: -1}},
		{"修复轮次上限越界", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 3, MaxReworkRounds: 6}},
		{"严格度非法", WorkerConfig{AgentID: "x-reviewer", MaxConcurrency: 3, ReviewStrictness: "extreme"}},
		{"补充提示词超 4000 rune", WorkerConfig{AgentID: "x-qa", MaxConcurrency: 3, SystemPromptExtra: strings.Repeat("字", 4001)}},
		{"模型覆盖含换行", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 3, ModelOverride: "model-a\nmodel-b"}},
		{"模型覆盖含回车", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 3, ModelOverride: "model-a\r"}},
		{"模型覆盖含控制字符", WorkerConfig{AgentID: "x-fe", MaxConcurrency: 3, ModelOverride: "model-a\x00"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateAndNormalizeWorkerConfig(tc.cfg); err == nil {
				t.Fatalf("用例 %q 应返回校验错误，但通过了", tc.name)
			}
		})
	}
}

func TestWorkerRunRecordJSONContract(t *testing.T) {
	rec := WorkerRunRecord{
		RunID:      "wt-1700000000000-1",
		AgentID:    "x-ba",
		Unit:       "fee",
		UnitName:   "收费服务",
		StoryID:    "US-01",
		Stage:      "Specify 规格生成",
		Detail:     "生成收费规格",
		Model:      "deepseek-v3",
		Success:    true,
		Tokens:     1280,
		DurationMs: 2450,
		StartedAt:  "2026-12-12T10:00:00Z",
		FinishedAt: "2026-12-12T10:00:02Z",
		Source:     WorkerRunSourceLedger,
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("序列化 WorkerRunRecord 失败：%v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("反序列化 JSON 失败：%v", err)
	}
	wantKeys := []string{
		"runId", "agentId", "unit", "unitName", "storyId", "stage",
		"detail", "model", "success", "tokens", "durationMs",
		"startedAt", "finishedAt", "source",
	}
	for _, k := range wantKeys {
		if _, ok := m[k]; !ok {
			t.Fatalf("WorkerRunRecord JSON 缺少字段 %q：%s", k, string(raw))
		}
	}
	var decoded WorkerRunRecord
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("回解 WorkerRunRecord 失败：%v", err)
	}
	if decoded != rec {
		t.Fatalf("回解结果不一致：got=%+v want=%+v", decoded, rec)
	}
}
