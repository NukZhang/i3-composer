package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sampleScope() scope {
	return scope{AppID: "cli_fixture", Tenant: "fixture-tenant", OpenID: "ou_fixture", ChatID: "oc_fixture",
		Project: "fixture-project", Principal: "fixture-subject", Role: "PA"}
}

func TestGrantIsBoundShortLivedAndRevocable(t *testing.T) {
	dir := t.TempDir()
	scope := sampleScope()
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	current := grant{Scope: scope, Issued: now.Add(-time.Minute), Expires: now.Add(5 * time.Minute), Cookie: "fixture-role.fixture-signature"}
	file := filepath.Join(dir, "grant.json")
	write := func(g grant) {
		t.Helper()
		data, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(current)
	if lease, err := readLease(dir, scope, now); err != nil || lease.Cookie != current.Cookie {
		t.Fatal("valid approved grant must be usable")
	}
	other := scope
	other.OpenID = "ou_another"
	if _, err := readLease(dir, other, now); err == nil {
		t.Fatal("grant accepted a different Feishu identity")
	}
	if _, err := readLease(dir, scope, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expired grant accepted")
	}
	invalid := current
	invalid.Expires = now.Add(time.Hour)
	write(invalid)
	if _, err := readLease(dir, scope, now); err == nil {
		t.Fatal("long-lived grant accepted")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := readLease(dir, scope, now); err == nil {
		t.Fatal("revoked grant accepted")
	}
}

func TestReadGrantRejectsRedirectsAndUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "grant.json")
	other := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(other, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, file); err != nil {
		t.Fatal(err)
	}
	if _, err := privateFile(dir, "grant.json"); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := privateFile(dir, "grant.json"); err == nil {
		t.Fatal("world-readable secret accepted")
	}
}
