package domain

import (
	"fmt"
	"strings"
)

// 本文件是事实里 actor 的解析（#15 第一步）。
//
// 为什么需要它：账本记下了「打 tag 的是 SA 这个角色」，但具体是哪一位、
// 或是哪一个 Agent 的哪一轮派活，现在追不到。白皮书第七节已经把这条
// 当成缺点写出来了——没有主体，最小权限与追责都无从谈起。
//
// 这一步只做「能解析」，不做「能发凭据」：现在没有身份凭据，也没有
// 任何环节能证明「这个人就是 zk」。所以：
//
//   - 旧事实（"BA" / "seed" / "x-fe" / "i3-bff"）照旧解析成「只有角色、
//     没有主体」，重放结果不变（宪法 I：旧事实不改写、不能凭空补主体）；
//   - 新事实可以写成 "BA:zk"、"agent:qa-agent@task-123"；
//   - 解析不了的字符串不猜、不当成角色——如实标成 Bad，让调用方看得见。
//
// 任务级短时凭据（item.run.started 带凭据摘要、过期即停）是 #15 的第二步，
// 不在本文件里。

// Actor 是一条事实的主体：谁写的。
//
// 字符串形态是 `角色[:主体]`：
//
//	"DA"                        → Role=DA，Subject=""（旧事实，只有角色）
//	"DA:zk"                     → Role=DA，Subject="zk"
//	"agent:qa-agent@task-123"   → Role="agent"，Subject="qa-agent@task-123"
type Actor struct {
	// Raw 是账本里记的原始字符串，一字不改。
	Raw string
	// Role 是角色段。人角色是 BA/PA/DA/SA；机器主体是 seed / agent / x-* / i3-* / dapr。
	Role string
	// Subject 是主体段（人是谁、哪一次派活）。空串表示「没记主体」。
	Subject string
	// Bad 表示这个字符串解析不了（空串、只有空白、主体段为空）。调用方应如实显示，不要当成某个角色。
	Bad bool
}

// 机器主体的角色前缀。人角色只有四个（BA/PA/DA/SA），其余统一归到这里。
const ActorAgent = "agent"

// knownHumanRoles 是四个真人角色，和 bff.Role 保持一致。
// 放在 domain 这边是为了让解析不依赖 BFF（账本重放不该知道 HTTP）。
var knownHumanRoles = map[string]bool{"BA": true, "PA": true, "DA": true, "SA": true}

// ParseActor 解析事实里的 actor。
//
// 只按第一个冒号切分：主体里可以再有冒号（"DA:zk@host:22" 应解析成
// Role=DA、Subject="zk@host:22"），角色段不会有冒号。
func ParseActor(raw string) Actor {
	a := Actor{Raw: raw}
	role, subject, cut := strings.Cut(raw, ":")
	a.Role = strings.TrimSpace(role)
	a.Subject = strings.TrimSpace(subject)
	if a.Role == "" || (cut && a.Subject == "") {
		a.Bad = true
	}
	return a
}

// Human 表示这是一个真人角色（BA/PA/DA/SA），而不是机器或未知主体。
func (a Actor) Human() bool { return !a.Bad && knownHumanRoles[a.Role] }

// Machine 表示这是机器主体（seed / agent / x-* / i3-* / dapr）。
//
// 判据是「不是四个真人角色」——账本里机器主体一直在用这些名字，
// 这里不做白名单，免得新加一个 worker 名字就解析成「未知」。
func (a Actor) Machine() bool { return !a.Bad && !knownHumanRoles[a.Role] }

// Anonymous 表示角色认识、但没记主体——旧事实都是这种。
func (a Actor) Anonymous() bool { return !a.Bad && a.Subject == "" }

// String 回写账本形态。解析过的值再拼回去应与 Raw 一致（用 Author 时不会走到这里）。
func (a Actor) String() string {
	if a.Subject == "" {
		return a.Role
	}
	return a.Role + ":" + a.Subject
}

// Display 是给页面看的一行字。
//
// 三种情况分开写，不许混：
//   - 有主体：`DA · zk`
//   - 只有角色：`DA · 未记主体`（旧事实，如实说没有，不拿今天的会话名去反填）
//   - 解析不了：`（无法解析：<原文>）`
func (a Actor) Display() string {
	switch {
	case a.Bad:
		return "（无法解析：" + a.Raw + "）"
	case a.Subject == "":
		return a.Role + " · 未记主体"
	default:
		return a.Role + " · " + a.Subject
	}
}

// Author 拼出一条事实该写的 actor 字符串。
//
// 没有主体时只写角色——这正是今天所有写入点的行为，所以旧代码路径
// 换成 Author 之后账本字节不变（旧账本重放结果才不变）。
// 主体里不许有换行，避免把一行 actor 写成两行。
func Author(role, subject string) (string, error) {
	r := strings.TrimSpace(role)
	s := strings.TrimSpace(subject)
	if r == "" {
		return "", fmt.Errorf("actor 缺角色")
	}
	// 角色段不许带冒号（否则 ParseActor 会把它切进主体）；换行一律不许。
	if strings.ContainsAny(r, ":\n\r") {
		return "", fmt.Errorf("actor 角色段不合法：%q", role)
	}
	if strings.ContainsAny(s, "\n\r") {
		return "", fmt.Errorf("actor 主体不许带换行")
	}
	if s == "" {
		return r, nil
	}
	return r + ":" + s, nil
}
