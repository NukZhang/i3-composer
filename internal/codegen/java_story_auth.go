package codegen

import (
	"fmt"
	"regexp"
	"strings"
)

type javaListAuth struct {
	Login, Me string
	Rules     map[string]string
	Evidence  map[string]string
}

func (a javaListAuth) Signed() bool { return a.Login != "" }

var (
	javaAuthPath   = regexp.MustCompile(`(/api/(?:[a-z0-9][a-z0-9-]*/)+(?:login|me))(?:$|[^a-zA-Z0-9_/-])`)
	javaStoryRole  = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*(?:-[A-Za-z0-9]+)+\b`)
	javaListDenial = regexp.MustCompile(`(?:拒绝|禁止|不返回|不得读取|暂停)[^\n。；]{0,36}(?:业务数据|清单|列表)`)
)

// javaAuthForStory binds authentication to paths explicitly declared in AD.
// An applicable phase AT can narrow general PRD rights before plan validation.
func javaAuthForStory(src JavaListSources) (javaListAuth, error) {
	var out javaListAuth
	for line := range strings.SplitSeq(src.AD, "\n") {
		low := strings.ToLower(line)
		if !strings.Contains(low, "hmac") || !strings.Contains(low, "bearer") {
			continue
		}
		for _, match := range javaAuthPath.FindAllStringSubmatch(line, -1) {
			route := match[1]
			field := &out.Me
			if strings.HasSuffix(route, "/login") {
				field = &out.Login
			}
			if *field != "" && *field != route {
				return out, fmt.Errorf("冻结 AD 中的签名会话路径不唯一")
			}
			*field = route
		}
	}
	if (out.Login == "") != (out.Me == "") {
		return out, fmt.Errorf("冻结 AD 的 HMAC Bearer 会话缺少成对的登录或身份路径")
	}
	if !out.Signed() {
		return out, nil
	}
	if strings.TrimSuffix(out.Login, "/login") != strings.TrimSuffix(out.Me, "/me") {
		return out, fmt.Errorf("冻结 AD 的登录与身份路径不属于同一会话接口")
	}
	out.Rules = map[string]string{}
	out.Evidence = map[string]string{}
	backlog, aliases := javaListBacklogScope(src)
	known := javaListDeclaredRoles(src.PRD)
	restricted := map[string]bool{}
	for line := range strings.SplitSeq(strings.Join(src.Accept, "\n")+"\n"+backlog, "\n") {
		if javaListOtherStory(line, aliases) || !javaListHas(line, "清单", "列表") {
			continue
		}
		for _, clause := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("。；;|", r) }) {
			if !javaListHas(clause, "全部", "全量", "所有") || !javaListHas(clause, "读", "查", "可见", "看到", "访问", "展示") {
				continue
			}
			if javaListHas(strings.ReplaceAll(clause, "本人身份", ""), "不得", "不能", "不允许", "不可", "禁止", "拒绝", "无权", "本人", "本部门", "所属", "本组", "本区域", "本团队", "本单位", "仅限", "自己") {
				for _, role := range javaListRolesIn(clause, known) {
					restricted[role] = true
				}
				continue
			}
			for _, role := range javaListRolesIn(clause, known) {
				out.Rules[role], out.Evidence[role] = "all", strings.TrimSpace(line)
			}
		}
	}
	for _, line := range storyATLines(src.AT, aliases) {
		if !strings.Contains(line, "阶段") || !javaListDenial.MatchString(line) ||
			(!strings.Contains(line, "登录") && !strings.Contains(line, "身份")) {
			continue
		}
		if roles := javaListRolesIn(line, known); len(roles) == 1 {
			out.Rules[roles[0]], out.Evidence[roles[0]] = "deny", strings.TrimSpace(line)
		}
	}
	for role := range restricted {
		if out.Rules[role] == "all" {
			return out, fmt.Errorf("角色 %s 同时存在全量与受限清单声明，请核对当前 Story", role)
		}
	}
	return out, nil
}

// JavaListPhaseRules supplies the planner with the executable limits found in
// the frozen materials. Code generation independently validates the result.
func JavaListPhaseRules(src JavaListSources) (map[string]string, bool, error) {
	auth, err := javaAuthForStory(src)
	return auth.Rules, auth.Signed(), err
}

func configureJavaListAuth(files map[string]string, root, story string, auth javaListAuth) error {
	session := javaSourceDir + strings.ReplaceAll(root, ".", "/") + "/common/SessionController.java"
	base, err := javaNeutralFiles(root)
	if err != nil {
		return err
	}
	_, helpers, found := strings.Cut(base[session], "  public static String passwordHash(")
	if !found {
		return fmt.Errorf("会话模板缺少密码校验函数")
	}
	helpers, _, _ = strings.Cut(helpers, "  private static ResponseStatusException forbidden(")
	signed, err := renderJavaStory("BearerSession.java", struct {
		Root, PasswordHelpers string
		Auth                  javaListAuth
	}{root, "  public static String passwordHash(" + helpers, auth})
	if err != nil {
		return err
	}
	if files[session] != signed {
		if files[session] != base[session] {
			return fmt.Errorf("现有会话控制器与冻结 AD 的签名会话契约冲突，保留原实现")
		}
		for path, raw := range files {
			if strings.HasPrefix(path, javaStoryReceiptDir) && readJavaStoryReceipt(raw).Story != story {
				return fmt.Errorf("签名会话变更会影响已生成的其他 Story，保留原实现")
			}
		}
	}
	app := "frontend/src/App.vue"
	baseApp := base[app]
	glob := "./stories/*.json"
	if files["frontend/stories/index.html"] != "" {
		app = "frontend/src/i3-story/App.vue"
		baseApp = javaStoryEntry(base)[app]
		glob = "../stories/*.json"
	}
	script, err := renderJavaStory("BearerApp.vue", struct {
		Auth      javaListAuth
		StoryGlob string
	}{auth, glob})
	if err != nil {
		return err
	}
	_, markup, found := strings.Cut(baseApp, "<template>")
	if !found {
		return fmt.Errorf("会话模板缺少清单页面入口")
	}
	markup = strings.Replace(markup, `<div v-else>`, `<div v-else>
      <p>{{ identity?.username }} · {{ identity?.role }}</p>`, 1)
	appText := script + "\n<template>" + markup
	if files[app] != baseApp && files[app] != appText {
		return fmt.Errorf("现有页面与冻结 AD 的签名会话契约冲突，保留原实现")
	}
	files[session] = signed
	files[app] = appText
	return nil
}
