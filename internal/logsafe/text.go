// Package logsafe masks common sensitive values in diagnostic text.
package logsafe

import (
	"encoding/json"
	"regexp"
	"strings"
)

const (
	mask         = "[REDACTED]"
	TestLogLimit = 256 << 10
)

const secretName = `(?:[a-z0-9]+[-_])*?(?:password|passwd|pwd|secret|(?:access|refresh|auth|id|session|bearer)[-_]?token|token|api[-_]?key|access[-_]?key|private[-_]?key|credentials?)`
const cookieName = `(?:http[-_])?(?:set[-_])?cookie`
const quotedString = `"(?:\\[^\r\n]|[^"\\\r\n])*"`

var (
	secretField  = regexp.MustCompile(`(?i)^` + secretName + `$`)
	cookieField  = regexp.MustCompile(`(?i)^` + cookieName + `$`)
	assignment   = regexp.MustCompile(`(?i)(\b` + secretName + `["']?[ \t]*[:=][ \t]*)("(?:\\[^\r\n]|[^"\\\r\n])*"?|'(?:\\[^\r\n]|[^'\\\r\n])*'?|[^\s"'` + "`" + `,;<>{}\[\]]+)`)
	authHeader   = regexp.MustCompile(`(?i)(\b(?:http_|proxy[-_])?authorization["']?[ \t]*[:=][ \t]*["']?[ \t]*(?:bearer|basic|token)[ \t]+)[a-z0-9._~+/\-=]+`)
	cookieHeader = regexp.MustCompile(`(?i)(\b` + cookieName + `[ \t]*[:=][ \t]*)[^\r\n]+`)
	cookieJSON   = regexp.MustCompile(`(?i)(\b` + cookieName + `"[ \t]*:[ \t]*)(` + quotedString + `|\[(?:` + quotedString + `|[^"\]\r\n])*\])`)
	knownToken   = regexp.MustCompile(`\b(?:(?:gh[pousr]_|github_pat_|glpat-|xox[baprs]-)[A-Za-z0-9_-]{12,}|sk-[A-Za-z0-9_-]{20,}|(?:AKIA|ASIA)[A-Z0-9]{16}|eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{8,})\b`)
	urlUserInfo  = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^\s/@?#"'<>]+@`)
	email        = regexp.MustCompile(`(?i)\b[a-z0-9._%+'-]+@[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.[a-z]{2,}\b`)
	phone        = regexp.MustCompile(`\+1[ .-]?(?:\([2-9][0-9]{2}\)|[2-9][0-9]{2})[ .-]?[0-9]{3}[ .-]?[0-9]{4}\b|\([2-9][0-9]{2}\)[ .-]?[0-9]{3}[ .-][0-9]{4}\b|\b[2-9][0-9]{2}[-. ][0-9]{3}[-. ][0-9]{4}\b|\+86[ -]?1[3-9][0-9]{9}\b|\b1[3-9][0-9]{9}\b`)
	privatePEM   = regexp.MustCompile(`-----(BEGIN|END) ((?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?)-----`)
)

// Text scrubs diagnostic text, including individual JSON or JSONL records.
func Text(text string) string {
	var redactor Redactor
	return redactor.Text(text)
}

// TestLog also replaces an incomplete final record from a legacy byte-capped log.
// It retains the record's line position for existing report links.
func TestLog(text string) string {
	if !strings.HasSuffix(text, "\n") {
		tail := strings.LastIndexByte(text, '\n') + 1
		last := strings.TrimSpace(text[tail:])
		if (len(text) == TestLogLimit || strings.HasPrefix(last, "{")) && !json.Valid([]byte(last)) {
			text = text[:tail] + `{"Action":"output","Output":"[REDACTED incomplete log record]"}`
		}
	}
	return Text(text)
}

// Redactor carries private key boundaries across successive log records.
// Use a separate instance for each ordered stream.
type Redactor struct {
	privateKey string
}

func (r *Redactor) Text(text string) string {
	return mapLines(text, r.line)
}

func mapLines(text string, transform func(string) string) string {
	if !strings.ContainsRune(text, '\n') {
		return transform(text)
	}
	var out strings.Builder
	for len(text) > 0 {
		line, rest, newline := strings.Cut(text, "\n")
		out.WriteString(transform(line))
		if newline {
			out.WriteByte('\n')
		}
		text = rest
	}
	return out.String()
}

func (r *Redactor) line(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') || !json.Valid([]byte(trimmed)) {
		return r.plainLine(line)
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return r.plainLine(line)
	}
	scrubbed, changed := redactJSON(value, r.plain)
	if !changed {
		return line
	}
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return `{"Action":"output","Output":"[REDACTED]"}`
	}
	start := strings.Index(line, trimmed)
	return line[:start] + string(encoded) + line[start+len(trimmed):]
}

func redactJSON(value any, output func(string) string) (any, bool) {
	switch node := value.(type) {
	case string:
		var local Redactor
		scrubbed := local.plain(node)
		return scrubbed, scrubbed != node
	case map[string]any:
		changed := false
		for key, child := range node {
			switch {
			case child != nil && (secretField.MatchString(key) || cookieField.MatchString(key) || strings.EqualFold(key, "authorization") ||
				strings.EqualFold(key, "proxy-authorization")):
				if child != mask {
					node[key], changed = mask, true
				}
			case key == "Output" && output != nil:
				if text, ok := child.(string); ok {
					scrubbed := output(text)
					node[key], changed = scrubbed, changed || scrubbed != text
				}
			default:
				scrubbed, updated := redactJSON(child, nil)
				node[key], changed = scrubbed, changed || updated
			}
		}
		return node, changed
	case []any:
		changed := false
		for i, child := range node {
			scrubbed, updated := redactJSON(child, nil)
			node[i], changed = scrubbed, changed || updated
		}
		return node, changed
	default:
		return value, false
	}
}

func (r *Redactor) plain(text string) string {
	return mapLines(text, r.plainLine)
}

func (r *Redactor) plainLine(line string) string {
	markers := privatePEM.FindAllStringSubmatchIndex(line, -1)
	if len(markers) == 0 {
		return r.plainSegment(line)
	}
	var out strings.Builder
	start := 0
	for _, marker := range markers {
		out.WriteString(r.plainSegment(line[start:marker[0]]))
		out.WriteString(line[marker[0]:marker[1]])
		action, label := line[marker[2]:marker[3]], line[marker[4]:marker[5]]
		if action == "BEGIN" {
			r.privateKey = label
		} else if r.privateKey == label {
			r.privateKey = ""
		}
		start = marker[1]
	}
	out.WriteString(r.plainSegment(line[start:]))
	return out.String()
}

func (r *Redactor) plainSegment(text string) string {
	if r.privateKey != "" {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return text
		}
		start := strings.Index(text, trimmed)
		return text[:start] + mask + text[start+len(trimmed):]
	}
	text = urlUserInfo.ReplaceAllString(text, "${1}")
	text = authHeader.ReplaceAllString(text, "${1}"+mask)
	text = replaceValues(text, cookieJSON)
	text = cookieHeader.ReplaceAllString(text, "${1}"+mask)
	text = replaceValues(text, assignment)
	text = knownToken.ReplaceAllString(text, mask)
	text = email.ReplaceAllString(text, mask)
	return phone.ReplaceAllString(text, mask)
}

func replaceValues(text string, pattern *regexp.Regexp) string {
	return pattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := pattern.FindStringSubmatch(match)
		prefix, value := parts[1], parts[2]
		switch quote := value[0]; quote {
		case '"', '\'':
			return prefix + string(quote) + mask + string(quote)
		case '[':
			return prefix + `["` + mask + `"]`
		default:
			return prefix + mask
		}
	})
}
