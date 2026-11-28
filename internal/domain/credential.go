package domain

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 本文件是 #15 的第二步：任务级短时凭据。
//
// 第一步只让事实里的 actor 能被解析成「角色 + 主体」，账本追得到是谁。
// 但那还是「自报」——没有任何东西证明「这一轮执行确实是这个主体发起的」。
// 这一步给每一轮执行发一个**有有效期、有作用域**的凭据：
//
//   - 发起执行时由 BFF 签发（HMAC 签名，不需要外部 IdP）；
//   - 账本里只落**摘要**与作用域、到期时间，不落明文 token；
//   - 执行器每一步都验一次：过期、越作用域、签名不对就停，并落事实说明原因。
//
// 它**不是** SSO/OIDC：不证明这个人是谁，只证明「这一轮派活确实被授权过、
// 授权到什么时候、允许做哪几步」。白皮书把真正的身份认证列为中期。

// 凭据的作用域：一条交付链上的机器步骤。人做的动作（打 tag、拍板）不走凭据，
// 它们的权限仍然只看会话角色——凭据只约束「机器替人跑的那几步」。
const (
	ScopeGenArtifacts = "gen"
	ScopeConverge     = "converge"
	ScopeCommit       = "commit"
	ScopeTest         = "test"
	ScopeBuild        = "build"
)

// DeliveryScopes 是完整交付链的作用域。发起时一次发全——这一轮要跑完五步，
// 不给「先给第一步、再换一个」的机会：令牌越少换，越难被冒用。
var DeliveryScopes = []string{ScopeGenArtifacts, ScopeConverge, ScopeCommit, ScopeTest, ScopeBuild}

// Credential 是凭据的声明部分。它会被签名，所以字段是稳定的 JSON 键。
type Credential struct {
	ID      string    `json:"id"`      // cred-<12 位随机>，账本里用它指代这一枚
	AgentID string    `json:"agentId"` // 执行体：i3-pipeline
	Unit    string    `json:"unit"`    // 交付单元（pbc）
	Item    string    `json:"item"`    // 工作项
	Scopes  []string  `json:"scopes"`  // 允许的步骤
	Issued  time.Time `json:"iat"`     // 签发时间
	Exp     time.Time `json:"exp"`     // 到期时间（UTC）
}

// 凭据错误：调用方据此决定「停」还是「照跑」。
var (
	ErrCredentialExpired = errors.New("凭据已过期")
	ErrCredentialScope   = errors.New("凭据作用域不含这一步")
	ErrCredentialInvalid = errors.New("凭据无效")
)

// NewCredentialID 生成一个可读的凭据号。不需要全局唯一：它的签名绑定了内容。
func NewCredentialID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		// 随机源坏掉时不能发同一枚号：退化成时间戳，宁可撞号也不重复。
		return fmt.Sprintf("cred-%d", time.Now().UnixNano())
	}
	return "cred-" + hex.EncodeToString(b)
}

// IssueCredential 签发一枚凭据。
//
// 返回 token（`payload.signature`，两段 base64url）与摘要。
// **只有摘要能进账本**：token 是凭据本身，写进 append-only 的账本就等于永久泄漏。
func IssueCredential(secret []byte, c Credential) (token, digest string, err error) {
	if len(secret) == 0 {
		return "", "", fmt.Errorf("%w：没有签名密钥", ErrCredentialInvalid)
	}
	if c.ID == "" || c.Unit == "" {
		return "", "", fmt.Errorf("%w：凭据缺 id 或 unit", ErrCredentialInvalid)
	}
	if !c.Exp.After(c.Issued) {
		return "", "", fmt.Errorf("%w：到期时间必须晚于签发时间", ErrCredentialInvalid)
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return "", "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	token = body + "." + base64.RawURLEncoding.EncodeToString(sign(secret, body))
	return token, DigestToken(token), nil
}

// VerifyCredential 验签并验有效期、作用域。
//
// now 由调用方给：activity 里不读时钟是铁律（回放要确定），所以时钟是依赖。
func VerifyCredential(secret []byte, token string, now time.Time, scope string) (Credential, error) {
	var c Credential
	body, sig, ok := strings.Cut(token, ".")
	if !ok || body == "" || sig == "" {
		return c, fmt.Errorf("%w：格式不对", ErrCredentialInvalid)
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return c, fmt.Errorf("%w：签名不是 base64url", ErrCredentialInvalid)
	}
	if !hmac.Equal(got, sign(secret, body)) {
		return c, fmt.Errorf("%w：签名对不上", ErrCredentialInvalid)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return c, fmt.Errorf("%w：载荷不是 base64url", ErrCredentialInvalid)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%w：载荷解析不了", ErrCredentialInvalid)
	}
	// 到期判定用「现在不早于 exp」：在 exp 那一刻已经不能用了。
	if !now.Before(c.Exp) {
		return c, fmt.Errorf("%w：%s 有效期至 %s（已过 %s）", ErrCredentialExpired, c.ID,
			c.Exp.UTC().Format("2006-01-02 15:04"), HumanDuration(now.Sub(c.Exp)))
	}
	if scope != "" && !hasScope(c.Scopes, scope) {
		return c, fmt.Errorf("%w：%s 只有 %s，这一步要 %s", ErrCredentialScope, c.ID,
			strings.Join(c.Scopes, "/"), scope)
	}
	return c, nil
}

// DigestToken 是进账本的摘要。前缀写 sha256，跟别的摘要口径一致。
func DigestToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func sign(secret []byte, body string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(body))
	return m.Sum(nil)
}

func hasScope(scopes []string, want string) bool {
	for _, s := range scopes {
		if s == want {
			return true
		}
	}
	return false
}

// HumanDuration 把「过了多久」写成中文。只用于错误原因，精度到分钟够用。
func HumanDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
}
