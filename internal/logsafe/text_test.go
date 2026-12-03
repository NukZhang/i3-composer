package logsafe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTextScrubsCredentialsAndContactDetails(t *testing.T) {
	input := strings.Join([]string{
		"Authorization: Bearer fixture-bearer",
		"authorization: Basic Zml4dHVyZTpmaXh0dXJl",
		"request I3_API_KEY=fixture-key status=403",
		`config client_secret="fixture secret with spaces" debug=true`,
		"provider token ghp_" + strings.Repeat("x", 36),
		"email fixture@example.invalid phone +1 (202) 555-0142",
		"check.go:17: POST /records 返回 400，预期 201",
		"at 2026-12-03T17:10:00Z sha256:" + strings.Repeat("1", 64),
	}, "\n")
	got := Text(input)
	for _, value := range []string{
		"fixture-bearer", "Zml4dHVyZTpmaXh0dXJl", "fixture-key", "fixture secret", "ghp_", "fixture@example.invalid", "555-0142",
	} {
		if strings.Contains(got, value) {
			t.Error("synthetic sensitive value was not redacted")
		}
	}
	for _, text := range []string{
		"Authorization: Bearer ", "status=403", "debug=true",
		"check.go:17: POST /records 返回 400，预期 201", "2026-12-03T17:10:00Z", "sha256:" + strings.Repeat("1", 64),
	} {
		if !strings.Contains(got, text) {
			t.Errorf("lost diagnostic context %q", text)
		}
	}
	if strings.Count(got, "\n") != strings.Count(input, "\n") || Text(got) != got {
		t.Error("redaction must preserve line boundaries and be idempotent")
	}
}

func TestTextScrubsDecodedJSONAndPEM(t *testing.T) {
	input := `{"Action":"output","Output":"contact=fixture\u0040example.invalid password=\"synthetic \\\"quoted\\\" value\"\n"}` + "\n" +
		`{"Action":"output","Output":"-----BEGIN OPENSSH PRIVATE KEY-----\n"}` + "\n" +
		`{"Action":"output","Output":"synthetic-key-body\n"}` + "\n" +
		`{"Action":"output","Output":"-----END OPENSSH PRIVATE KEY-----\n"}` + "\n" +
		`{"Action":"output","Output":"healthy","access_token":"synthetic-json-token"}`
	lines := strings.Split(Text(input), "\n")
	if len(lines) != 5 {
		t.Fatal("JSON line count changed")
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatal("redaction broke JSON framing")
		}
		if strings.Contains(line, "synthetic") || strings.Contains(line, "example.invalid") {
			t.Error("synthetic sensitive text leaked")
		}
	}
	if !strings.Contains(lines[4], "healthy") {
		t.Error("output after the closed private key block was lost")
	}
	got := Text("ok\n-----BEGIN PRIVATE KEY-----\nsynthetic-incomplete-body")
	if !strings.HasPrefix(got, "ok\n") || strings.Contains(got, "synthetic") {
		t.Error("unclosed private key block leaked or removed surrounding logs")
	}
}

func TestTextRemovesURLUserinfoAndKeepsTheDestination(t *testing.T) {
	input := "fetch https://fixture-user:synthetic%40password@example.invalid/repo status=403\n" +
		"dial postgres://fixture-user@db.example.invalid:5432/test"
	want := "fetch https://example.invalid/repo status=403\n" +
		"dial postgres://db.example.invalid:5432/test"
	if got := Text(input); got != want {
		t.Fatal("URL redaction must remove userinfo and preserve the host, path and diagnostic")
	}
}

func TestTestLogPreservesLegacyLineNumbersAndMasksTruncatedTail(t *testing.T) {
	const event = `{"Action":"output","Output":"fixture\u0040example.invalid"}`
	const tail = `{"Action":"output","Output":"synthetic-partial-record`
	input := strings.Repeat(".", TestLogLimit-len(event)-len(tail)-2) + "\n" + event + "\n" + tail
	got := TestLog(input)
	lines := strings.Split(got, "\n")
	if len(lines) != 3 || lines[0] != strings.SplitN(input, "\n", 2)[0] || !json.Valid([]byte(lines[1])) || !json.Valid([]byte(lines[2])) {
		t.Fatal("legacy log redaction must preserve positions and valid events")
	}
	if strings.Contains(got, "example.invalid") || strings.Contains(got, "synthetic") || TestLog(got) != got {
		t.Fatal("legacy redaction leaked synthetic content or was not idempotent")
	}
}

func TestTestLogScrubsCookieHeadersAndURLUserinfo(t *testing.T) {
	input := `{"Action":"output","Output":"fetch https://legacy-user:legacy%40password@example.invalid/path\nCookie: arbitrary=legacy-cookie; second=\"legacy-second\"\nhealthy\n"}` + "\n" +
		`{"Action":"output","Headers":{"sEt-CoOkIe":["different=legacy-set; Secure","extra=legacy-extra"],"Cookie":"unlisted=legacy-json","Content-Type":"application/json"}}` + "\n" +
		`{"Action":"output","Output":"headers={\"Set-Cookie\":[\"nested=legacy-nested; Secure\"],\"Content-Type\":\"text/plain\"}\n"}`
	got := TestLog(input)
	lines := strings.Split(got, "\n")
	if len(lines) != 3 {
		t.Fatal("header redaction changed the line count")
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) || strings.Contains(line, "legacy-") {
			t.Error("historical event is invalid or leaks a synthetic credential")
		}
	}
	for _, value := range []string{"https://example.invalid/path", "healthy", "application/json", "text/plain"} {
		if !strings.Contains(got, value) {
			t.Errorf("lost non-sensitive context %q", value)
		}
	}
	if TestLog(got) != got {
		t.Fatal("historical header redaction is not idempotent")
	}
}
