package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	errGrant = errors.New("获批的试点会话当前不可用")
	safeID   = regexp.MustCompile(`^[a-zA-Z0-9:_-]{1,128}$`)
)

type scope struct {
	AppID     string `json:"app_id"`
	Tenant    string `json:"tenant_key"`
	OpenID    string `json:"open_id"`
	ChatID    string `json:"chat_id"`
	Project   string `json:"project_id"`
	Principal string `json:"principal"`
	Role      string `json:"role"`
}

func (s scope) valid() bool {
	for _, id := range []string{s.AppID, s.Tenant, s.OpenID, s.ChatID, s.Project, s.Principal} {
		if !safeID.MatchString(id) {
			return false
		}
	}
	return strings.HasPrefix(s.AppID, "cli_") && strings.HasPrefix(s.OpenID, "ou_") &&
		strings.HasPrefix(s.ChatID, "oc_") && (s.Role == "BA" || s.Role == "PA")
}

type grant struct {
	Scope   scope     `json:"scope"`
	Issued  time.Time `json:"issued_at"`
	Expires time.Time `json:"expires_at"`
	Cookie  string    `json:"i3_sess"`
}

func privateFile(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errGrant
	}
	defer root.Close()
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0o027 != 0 {
		return nil, errGrant
	}
	f, err := root.Open(filepath.Base(name))
	if err != nil {
		return nil, errGrant
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || info.Size() > 64<<10 {
		return nil, errGrant
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil || len(b) > 64<<10 {
		return nil, errGrant
	}
	return b, nil
}

func decode(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return errGrant
	}
	return nil
}

func loadScope(dir string) (scope, error) {
	raw, err := privateFile(dir, "scope.json")
	var s scope
	if err != nil || decode(raw, &s) != nil || !s.valid() {
		return scope{}, errGrant
	}
	return s, nil
}

func (g grant) same(other grant) bool {
	return g.Scope == other.Scope && g.Cookie == other.Cookie && g.Issued.Equal(other.Issued) && g.Expires.Equal(other.Expires)
}

func readLease(dir string, expected scope, now time.Time) (grant, error) {
	raw, err := privateFile(dir, "grant.json")
	var g grant
	if err != nil || decode(raw, &g) != nil || !expected.valid() || g.Scope != expected {
		return grant{}, errGrant
	}
	// Cookie 仅由获批的 i3 签发方交付，撤销文件或过期立即停止代理。
	cookie := http.Cookie{Name: "i3_sess", Value: g.Cookie}
	if g.Issued.IsZero() || g.Issued.After(now) || !g.Expires.After(now) ||
		g.Expires.Sub(g.Issued) > 15*time.Minute || len(g.Cookie) > 512 || g.Cookie == "" || cookie.Valid() != nil {
		return grant{}, errGrant
	}
	return g, nil
}
