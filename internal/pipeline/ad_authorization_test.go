package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// 授权闸在执行侧的落点（Gitee #IL48ZS T6 / PR !233 复核缺陷二）。
//
// 执行侧是真正写出制品的那一层。即使上游忘了先看一眼 AuthorizationBlock，
// Code / Doc / JavaStoryCode 也必须自己拒绝——不能靠「ADContract 为 nil 就回退
// AD 正文」把未授权内容写出去。

func TestCodeAndDocRefuseUnauthorizedAD(t *testing.T) {
	p := newTestPipeline(t)
	in := wf.GenerationInput{
		Unit:      wf.UnitInfo{ID: "x", Name: "x", Kind: "pbc"},
		Title:     "账单列表",
		Change:    "new",
		ADText:    "# 技术设计\n\n`GET /api/x`\n",
		ADVersion: "1.0.2",
		AuthorizationBlock: &domain.DesignIssue{
			Code: domain.CodeADAuthorizationRequired, Path: "authorization",
			Severity: domain.ADSeverityBlock, Text: "AD 1.0.2 不能作为构建输入：当前没有有效授权",
		},
	}
	if _, err := p.Code(context.Background(), in); err == nil ||
		!strings.Contains(err.Error(), domain.CodeADAuthorizationRequired) {
		t.Fatalf("未授权时 Code 必须拒绝并带出 code，实际 %v", err)
	}
	if _, err := p.Doc(context.Background(), in, domain.AD); err == nil ||
		!strings.Contains(err.Error(), domain.CodeADAuthorizationRequired) {
		t.Fatalf("未授权时 Doc 必须拒绝并带出 code，实际 %v", err)
	}
	if _, _, err := p.JavaStoryCode(context.Background(), in); err == nil ||
		!strings.Contains(err.Error(), domain.CodeADAuthorizationRequired) {
		t.Fatalf("未授权时 JavaStoryCode 必须拒绝并带出 code，实际 %v", err)
	}

	// 没有阻断时照常生成（默认走企业标准 Java V5，使用假工具链桩不依赖宿主机 JDK）。
	fakeJavaToolchain(t)
	in.AuthorizationBlock = nil
	in.ADContract = &domain.ADContract{
		Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-18 10:00", ExtractedFrom: "1.0.2",
		APIs: []domain.ADAPI{{Method: "GET", Path: "/api/x", Response: "id"}},
	}
	if _, err := p.Doc(context.Background(), in, domain.AD); err != nil {
		t.Fatalf("有授权时不该拦：%v", err)
	}
	if files, err := p.Code(context.Background(), in); err != nil || len(files) == 0 {
		t.Fatalf("有授权时应正常生成：%d 个文件，%v", len(files), err)
	}
}
