package gitcred

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

// Git 访问凭据（#230）。
//
// Token 不落账本、不明文入库：密文用 AES-GCM 加密后写进 Dapr 状态存储，
// 密钥来自环境 I3_SECRET_KEY（32 字节，base64 / hex / 原文均可）。账本里只留
// 「哪个凭据、什么提供方、掩码、谁在何时配置/吊销」的元数据事实。
//
// 这样开源用户接到自己的 GitHub/GitLab 时，凭据有地方配、能轮换、能吊销，
// 且审计时翻账本也看不到明文。

// ErrNoKey 表示没有配置加密密钥，拒绝保存明文凭据。
var ErrNoKey = errors.New("未配置 I3_SECRET_KEY（32 字节），无法安全保存 Git 凭据")

// ErrNotFound 表示凭据不存在或已被吊销。
var ErrNotFound = errors.New("凭据不存在")

// ProviderConnector 是通用连接器凭据的提供方名（Gitee #IL2RJ7）。
//
// 它不进 NormalizeProvider：连接器凭据不参与 Git 仓库访问，也不允许通过
// Git 凭据接口轮换成 github/gitlab/gitee。加密、读取与掩码复用本包同一份实现。
const ProviderConnector = "connector"

// ProviderMiddleware 仅用于环境连接，不参与 Git 提供方解析。
const ProviderMiddleware = "middleware"

// 发布凭据仅供目标适配器读取，不能作为 Git Provider 使用。
const ProviderReleaseTarget = "release-target"

// 监控凭据同样不参与 Git 提供方校验。
const ProviderObservability = "observability"

// ProviderWebhookSecret 与连接器共用 AES-GCM 存储，不进入 NormalizeProvider，避免被当作 Git 访问令牌。
const ProviderWebhookSecret = "webhook-secret"

// Meta 是凭据的公开元数据（可进账本）。永远不含 token。
//
// 本包同时也是全仓唯一的加密凭据存储：Git 凭据（github/gitlab/gitee）
// 与通用连接器凭据（ProviderConnector）走同一套 AES-GCM 状态存储与掩码，
// 不另写第二套加密。连接器的账本事实只引用 id 和 mask，密文只在这里。
type Meta struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	BaseURL  string `json:"baseUrl,omitempty"`
	Mask     string `json:"mask"`
	By       string `json:"by"`
	At       string `json:"at"`
	Revoked  bool   `json:"revoked,omitempty"`
}

// secret 是状态存储里的密文记录。
type secret struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"baseUrl,omitempty"`
	Token    string `json:"token"` // AES-GCM 密文的 base64
	Revision string `json:"revision,omitempty"`
}

// Store 负责凭据密文的加密与持久化。
type Store struct {
	Client     *dapr.Client
	StateStore string
	Key        []byte
}

func New(client *dapr.Client, stateStore string, key []byte) *Store {
	return &Store{Client: client, StateStore: stateStore, Key: key}
}

// KeyFromEnv 读取 I3_SECRET_KEY；没有配置时返回 ErrNoKey。
func KeyFromEnv() ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv("I3_SECRET_KEY"))
	if raw == "" {
		return nil, ErrNoKey
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(raw) == 32 {
		return []byte(raw), nil
	}
	return nil, errors.New("I3_SECRET_KEY 需为 32 字节：base64、hex 或 32 个字符的原文字符串")
}

func credentialKey(id string) string { return "gitcred-" + id }

func credentialRevisionKey(id, revision string) string {
	return credentialKey(id) + ":" + revision
}

// Save 加密并写入凭据密文；同 id 写入即轮换。
func (s *Store) Save(ctx context.Context, id, provider, baseURL, token string) error {
	enc, err := s.encryptToken(token)
	if err != nil {
		return err
	}
	key := credentialKey(id)
	rec := secret{Provider: provider, BaseURL: baseURL, Token: enc}
	// SetState 用 first-write 并发：轮换时 key 已存在，必须带上看过的 etag 做 CAS，
	// 否则会被当成「并发首写」直接拒绝（etag conflict）。
	_, etag, err := s.Client.GetState(ctx, s.StateStore, key)
	if err != nil {
		return err
	}
	_, err = s.Client.SetState(ctx, s.StateStore, key, rec, etag)
	return err
}

// SaveReleaseTarget 将多字段凭据整体加密。专用入口只允许 release-target，
// 不扩大 Git 仓库或 Webhook 的提供方白名单。带密钥的短指纹不暴露原文首尾。
func (s *Store) SaveReleaseTarget(ctx context.Context, id string, data []byte) (string, error) {
	if err := s.Save(ctx, id, ProviderReleaseTarget, "", string(data)); err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.Key)
	mac.Write([]byte(ProviderReleaseTarget + "\x00"))
	mac.Write(data)
	return "****" + hex.EncodeToString(mac.Sum(nil)[:6]), nil
}

// StageGitee 只写新修订的密文。账本 CAS 成功后，读者才会选择该修订。
func (s *Store) StageGitee(ctx context.Context, id, token, revision string) error {
	enc, err := s.encryptToken(token)
	if err != nil {
		return err
	}
	rec := secret{Provider: GiteeProvider, Token: enc, Revision: revision}
	_, err = s.Client.SetState(ctx, s.StateStore, credentialRevisionKey(id, revision), rec, "0")
	return err
}

func (s *Store) encryptToken(token string) (string, error) {
	if len(s.Key) != 32 {
		return "", ErrNoKey
	}
	return encrypt(s.Key, []byte(token))
}

// Load 读取并解密凭据；不存在时返回 ErrNotFound。
func (s *Store) Load(ctx context.Context, id string) (secret, error) {
	return s.load(ctx, credentialKey(id), "")
}

// LoadRevision 按账本选定的版本读取。旧版的带修订密文仍可能存放在原键上。
func (s *Store) LoadRevision(ctx context.Context, id, revision string) (secret, error) {
	if revision == "" {
		return s.Load(ctx, id)
	}
	rec, err := s.load(ctx, credentialRevisionKey(id, revision), revision)
	if errors.Is(err, ErrNotFound) {
		return s.load(ctx, credentialKey(id), revision)
	}
	return rec, err
}

func (s *Store) load(ctx context.Context, key, revision string) (secret, error) {
	raw, _, err := s.Client.GetState(ctx, s.StateStore, key)
	if err != nil {
		return secret{}, err
	}
	if len(raw) == 0 {
		return secret{}, ErrNotFound
	}
	var rec secret
	if err := json.Unmarshal(raw, &rec); err != nil {
		return secret{}, fmt.Errorf("读取凭据失败：%w", err)
	}
	if revision != "" && rec.Revision != revision {
		return secret{}, ErrNotFound
	}
	token, err := decrypt(s.Key, rec.Token)
	if err != nil {
		return secret{}, err
	}
	rec.Token = string(token)
	return rec, nil
}

func encrypt(key, plain []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, plain, nil)
	return base64.StdEncoding.EncodeToString(out), nil
}

func decrypt(key []byte, encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("凭据密文损坏：%w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("凭据密文损坏：长度不足")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// NormalizeProvider 校验并归一化提供方名。
func NormalizeProvider(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "github":
		return "github", nil
	case "gitlab":
		return "gitlab", nil
	case GiteeProvider:
		return GiteeProvider, nil
	default:
		return "", errors.New("提供方只能是 github、gitlab 或 gitee")
	}
}

// APIBase 给出调用 API 的根地址：
//   - GitHub 默认 https://api.github.com；自建 GitHub Enterprise 传 baseURL。
//   - GitLab 必须给 baseURL（如 https://gitlab.example.com），API 根是 <base>/api/v4。
func APIBase(provider, baseURL string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	switch provider {
	case "github":
		if base == "" {
			return "https://api.github.com", nil
		}
		return base, nil
	case "gitlab":
		if base == "" {
			return "", errors.New("GitLab 需要填写实例地址（如 https://gitlab.example.com）")
		}
		return base + "/api/v4", nil
	case GiteeProvider:
		if base != "" {
			return "", errors.New("Gitee 使用固定的官方 API 地址，请留空实例地址")
		}
		return GiteeAPIBase, nil
	default:
		return "", errors.New("提供方只能是 github、gitlab 或 gitee")
	}
}

// Mask 只露头尾各 4 位，列表里用来辨认是哪一把凭据而不泄露内容。
func Mask(token string) string {
	r := []rune(strings.TrimSpace(token))
	if len(r) <= 8 {
		return "****"
	}
	return string(r[:4]) + "****" + string(r[len(r)-4:])
}

// TestConnection 用凭据访问提供方的当前用户接口，验证网络与权限。
// 只回「能不能用」，不回任何 token。
func TestConnection(ctx context.Context, client *http.Client, provider, baseURL, token string) error {
	base, err := APIBase(provider, baseURL)
	if err != nil {
		return err
	}
	if provider == GiteeProvider {
		return testGiteeConnection(ctx, client, base, token)
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/user", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	switch provider {
	case "github":
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	case "gitlab":
		req.Header.Set("PRIVATE-TOKEN", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连不上 %s：%w", base, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("凭据无权限或已过期（HTTP %d）", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("接口地址不存在（HTTP 404），检查 baseURL：%s", base)
	default:
		return fmt.Errorf("测试失败（HTTP %d）：%s", resp.StatusCode, bytes.TrimSpace(body))
	}
}

func testGiteeConnection(ctx context.Context, client *http.Client, base, token string) error {
	resp, err := GiteeGET(ctx, client, base+"/user", token)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Gitee 凭据检查失败（HTTP %d）", resp.StatusCode)
	}
	var user struct {
		ID int64 `json:"id"`
	}
	const maxUserResponse = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUserResponse+1))
	if err != nil || len(raw) > maxUserResponse || json.Unmarshal(raw, &user) != nil || user.ID <= 0 {
		return errors.New("Gitee 未返回可核验的授权用户")
	}
	return nil
}
