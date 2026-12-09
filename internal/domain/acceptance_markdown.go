package domain

import (
	"regexp"
	"strings"
)

// TestScopeScaffold 表示测试的证据范围仅限技术脚手架。
const TestScopeScaffold = "scaffold"

// ScaffoldNotice 也写入生成制品，用于识别旧账本中的模板占位。
const ScaffoldNotice = "模板占位，非本单元口径"

var (
	checkHeader = regexp.MustCompile(`^(?:(?:#{1,6}|[-*+])[ \t]+)?((?:AT|AC)-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)(?:[ \t：:]+|$)(.*)$`)
	checkParts  = regexp.MustCompile(`(?i)^(.*?)\bGiven\b[ :：]*(.*?)\bWhen\b[ :：]*(.*?)\bThen\b[ :：]*(.*)$`)
	scaffoldAT  = regexp.MustCompile(`(?m)^[ \t]*>[ \t]*` + ScaffoldNotice)
)

// DeliveryChecksFromAT 要求 AT 正文具备有效条目。脚手架可以提供格式完整的草案，
// 保留占位标识的正文即使另存或上传，也尚不能作为本次交付的验收标准。
func DeliveryChecksFromAT(md string) []Check {
	if scaffoldAT.MatchString(md) {
		return nil
	}
	return ChecksFromAT(md)
}

// ChecksFromAT 读取带编号的 Given/When/Then。任何一条缺项或重复时整份待补，
// 避免把部分清单误当成完整验收；围栏中的示例不参与。
func ChecksFromAT(md string) []Check {
	var checks []Check
	var id string
	var lines []string
	seen := map[string]bool{}
	finish := func() bool {
		if id == "" {
			return true
		}
		parts := checkParts.FindStringSubmatch(strings.Join(lines, " "))
		if parts == nil || seen[id] {
			return false
		}
		for i := 1; i < len(parts); i++ {
			parts[i] = strings.Trim(parts[i], " \t，,；;。")
		}
		if parts[2] == "" || parts[3] == "" || parts[4] == "" {
			return false
		}
		name := parts[1]
		if name == "" {
			name = id
		}
		checks = append(checks, Check{ID: id, N: name, G: parts[2], W: parts[3], T: parts[4], ST: CheckTodo})
		seen[id] = true
		id, lines = "", nil
		return true
	}
	fence := ""
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if !finish() {
				return nil
			}
			fence = line[:3]
			continue
		}
		if header := checkHeader.FindStringSubmatch(line); header != nil {
			if !finish() {
				return nil
			}
			id = header[1]
			lines = append(lines, header[2])
		} else if id != "" {
			if strings.HasPrefix(line, "#") || (line == "" && checkParts.MatchString(strings.Join(lines, " "))) {
				if !finish() {
					return nil
				}
			} else if line != "" {
				lines = append(lines, strings.TrimLeft(line, "-+* \t"))
			}
		}
	}
	if !finish() {
		return nil
	}
	return checks
}
