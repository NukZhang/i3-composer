package pipeline

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 只解码白名单字段。Trivy 的 Code、Match、Title 和 Semgrep 的 lines 都可能含源文。
func parseTrivy(raw []byte) ([]domain.SecurityFinding, error) {
	var report struct {
		SchemaVersion int
		Results       []struct {
			Target          string
			Vulnerabilities []struct{ VulnerabilityID, Severity, PkgName, FixedVersion string }
			Secrets         []struct {
				RuleID, Severity, Match string
				StartLine               int
			}
			Misconfigurations []struct {
				ID, Severity, Status string
				CauseMetadata        struct{ StartLine int }
			}
		}
	}
	if json.Unmarshal(raw, &report) != nil || report.SchemaVersion != 2 {
		return nil, errors.New("Trivy 报告格式错误")
	}
	var out []domain.SecurityFinding
	for _, r := range report.Results {
		for _, v := range r.Vulnerabilities {
			out = append(out, domain.SecurityFinding{Tool: "trivy-vuln", ID: v.VulnerabilityID, Severity: v.Severity, Target: v.PkgName, FixedIn: v.FixedVersion})
		}
		for _, s := range r.Secrets {
			mask := "****"
			m := []rune(s.Match)
			if len(m) > 6 {
				mask = string(m[:2]) + "****" + string(m[len(m)-2:])
			}
			out = append(out, domain.SecurityFinding{Tool: "trivy-secret", ID: s.RuleID, Severity: s.Severity, Target: r.Target, Line: s.StartLine, Message: mask})
		}
		for _, m := range r.Misconfigurations {
			if m.Status == "FAIL" {
				out = append(out, domain.SecurityFinding{Tool: "trivy-misconfig", ID: m.ID, Severity: m.Severity, Target: r.Target, Line: m.CauseMetadata.StartLine})
			}
		}
	}
	return out, nil
}

func parseSemgrep(raw []byte) ([]domain.SecurityFinding, error) {
	var report struct {
		Errors  []json.RawMessage
		Results []struct {
			ID    string `json:"check_id"`
			Path  string
			Start struct{ Line int }
			Extra struct {
				Severity, Message string
				Metadata          struct{ CWE json.RawMessage }
			}
		}
	}
	if json.Unmarshal(raw, &report) != nil || report.Results == nil {
		return nil, errors.New("Semgrep 报告格式错误")
	}
	var out []domain.SecurityFinding
	for _, r := range report.Results {
		var cwe []string
		if json.Unmarshal(r.Extra.Metadata.CWE, &cwe) != nil {
			var v string
			if json.Unmarshal(r.Extra.Metadata.CWE, &v) == nil {
				cwe = []string{v}
			}
		}
		out = append(out, domain.SecurityFinding{Tool: "semgrep", ID: r.ID, Target: r.Path, Line: r.Start.Line, Severity: r.Extra.Severity, CWE: cwe, Message: r.Extra.Message})
	}
	if len(report.Errors) > 0 {
		return out, errors.New("Semgrep 扫描不完整")
	}
	return out, nil
}

func verificationTree(files map[string]string) (string, error) {
	if len(files) == 0 {
		return "", errors.New("无提交源码")
	}
	dir, err := os.MkdirTemp("", "i3-verify-*")
	if err != nil {
		return "", err
	}
	for path, body := range files {
		if !filepath.IsLocal(path) || filepath.Clean(path) != path {
			os.RemoveAll(dir)
			return "", errors.New("非法源码路径")
		}
		name := filepath.Join(dir, path)
		if err = os.MkdirAll(filepath.Dir(name), 0755); err == nil {
			err = os.WriteFile(name, []byte(body), 0644)
		}
		if err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

// 禁止自动拉镜像和联网更新。子进程 stderr 可能包含命中行，不能进入日志或错误响应。
func offlineReport(ctx context.Context, tool, dir string) ([]byte, error) {
	prefix := "I3_" + strings.ToUpper(tool)
	image, bin := os.Getenv(prefix+"_IMAGE"), os.Getenv(prefix+"_BIN")
	aux := os.Getenv("I3_TRIVY_CACHE_DIR")
	if tool == "semgrep" {
		aux = os.Getenv("I3_SEMGREP_RULES_DIR")
	}
	if aux == "" && (tool == "semgrep" || image != "") {
		return nil, errors.New("缺少离线目录")
	}
	if aux != "" && !filepath.IsAbs(aux) {
		return nil, errors.New("离线目录须为绝对路径")
	}
	var args []string
	if image != "" {
		bin = "docker"
		name := "i3-scan-" + strings.ToLower(rand.Text())
		defer func() {
			if ctx.Err() != nil {
				clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				dockerProbe(clean, "rm", "-f", name)
			}
		}()
		args = []string{"run", "--name", name, "--rm", "--pull=never", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--mount", "type=bind,src=" + dir + ",dst=/src,readonly", "--mount", "type=bind,src=" + aux + ",dst=/offline,readonly", image}
		dir = "/src"
		aux = "/offline"
	}
	if bin == "" {
		return nil, errors.New("工具未配置")
	}
	if tool == "trivy" {
		args = append(args, "fs", "--format", "json", "--offline-scan", "--skip-db-update", "--skip-java-db-update", "--skip-check-update", "--scanners", "vuln,secret,misconfig")
		if aux != "" {
			args = append(args, "--cache-dir", aux)
		}
	} else {
		args = append(args, "scan", "--json", "--metrics=off", "--disable-version-check", "--config", aux)
	}
	cmd := exec.CommandContext(ctx, bin, append(args, dir)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(stdout, 32<<20))
	stdout.Close()
	if wait := cmd.Wait(); wait != nil {
		return nil, wait
	}
	return data, err
}

func ScanSecurity(ctx context.Context, files map[string]string, scanners ...string) domain.SecurityScanEvidence {
	result := domain.SecurityScanEvidence{Status: "unknown", Scanners: map[string]string{"trivy": "unknown", "semgrep": "unknown"}, Counts: map[string]int{}}
	dir, err := verificationTree(files)
	if err != nil {
		return result
	}
	defer os.RemoveAll(dir)
	for _, tool := range []string{"trivy", "semgrep"} {
		if len(scanners) > 0 && !slices.Contains(scanners, tool) {
			continue
		}
		limit, cancel := context.WithTimeout(ctx, 2*time.Minute)
		data, err := offlineReport(limit, tool, dir)
		cancel()
		if err != nil {
			continue
		}
		var findings []domain.SecurityFinding
		if tool == "trivy" {
			findings, err = parseTrivy(data)
		} else {
			findings, err = parseSemgrep(data)
		}
		if err == nil {
			result.Scanners[tool] = "completed"
		}
		for _, f := range findings {
			result.Counts[f.Severity]++
			result.Findings = append(result.Findings, f)
		}
	}
	// Semgrep 消息可以插值源码。同次检测到密钥时，丢弃动态消息，只保留规则和位置。
	if slices.ContainsFunc(result.Findings, func(f domain.SecurityFinding) bool { return f.Tool == "trivy-secret" }) {
		for i, f := range result.Findings {
			if f.Tool == "semgrep" {
				result.Findings[i].Message = "同轮检出密钥，消息已隐藏"
			}
		}
	}
	if result.Scanners["trivy"] == "completed" && result.Scanners["semgrep"] == "completed" {
		result.Status = "completed"
	}
	return result
}
