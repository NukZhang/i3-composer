package agentexec

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCLIPilotDisabled(t *testing.T) {
	pilot, err := NewCLIPilot(CLIPilotConfig{})
	if err != nil || pilot.Eligible("unit") {
		t.Fatalf("disabled pilot: %v", err)
	}
	if _, err := pilot.Open(t.Context(), "unit", "session"); !errors.Is(err, ErrCLINotEligible) {
		t.Fatalf("disabled session: %v", err)
	}
}

func TestCLIPilotRealCodex(t *testing.T) {
	binary, llama, model := os.Getenv("I3_CLI_TEST_BIN"), os.Getenv("I3_CLI_TEST_LLAMA"), os.Getenv("I3_CLI_TEST_GGUF")
	if binary == "" || llama == "" || model == "" {
		t.Skip("set I3_CLI_TEST_BIN, I3_CLI_TEST_LLAMA and I3_CLI_TEST_GGUF to run the isolated synthetic fixture")
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Fatal("real CLI fixture requires a non-root Apple Silicon Mac")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	root, err := cliCanonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, state := filepath.Join(root, "synthetic-project"), filepath.Join(root, "private-state")
	for _, dir := range []string{work, state} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	modelEndpoint := startFixtureModel(t, ctx, root, llama, model)
	inputs := make(chan fixtureInput, 12)
	marker := rand.Text()
	steerText := "The main label is CEDAR and the backup is BIRCH. Trace ID " + marker + ". Reply with only the main label."
	promptA := "A later message will give you the main and backup labels. Remember the main label when I tell you."
	promptB := "Recall the message where I gave you a main label and a backup label. Answer with the main label only."
	cancelPrompt := "This synthetic response will be held until cancellation."
	crashPrompt := "This synthetic turn will be held at a synchronization point."
	releaseA := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		messages, err := fixtureInputFrom(r)
		if err != nil {
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		select {
		case inputs <- messages:
		case <-r.Context().Done():
			return
		}
		last := messages[len(messages)-1].Content
		if last == cancelPrompt || last == crashPrompt {
			<-r.Context().Done()
			return
		}
		if last == promptA {
			select {
			case <-releaseA:
			case <-r.Context().Done():
				return
			}
		}
		text, id, promptTokens, outputTokens, err := fixtureInfer(r.Context(), modelEndpoint, messages)
		if err != nil {
			http.Error(w, "local inference failed", http.StatusBadGateway)
			return
		}
		fixtureSSE(w, id, map[string]any{
			"type": "message", "id": "msg-" + rand.Text(), "role": "assistant", "status": "completed", "phase": "final_answer",
			"content": []map[string]any{{"type": "output_text", "text": text, "annotations": []any{}}},
		}, promptTokens, outputTokens)
	}))
	t.Cleanup(provider.Close)
	pilot, err := NewCLIPilot(CLIPilotConfig{
		Enabled: true, UnitID: "pilot-unit", BinaryPath: binary, Workspace: work, StateRoot: state,
		ResponsesURL: provider.URL + "/v1/responses", Model: "iss04-fixture", ModelRevision: "qwen2_5_0_5b-q4km-9217f5d",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pilot.Open(ctx, "other-unit", "blocked"); !errors.Is(err, ErrCLINotEligible) {
		t.Fatalf("other unit: %v", err)
	}
	session, err := pilot.Open(ctx, "pilot-unit", "fixture-session")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	firstPID, identity := session.proc.cmd.Process.Pid, session.Identity()
	if _, err := pilot.Resume(ctx, "pilot-unit", identity); !errors.Is(err, ErrCLIConflict) {
		t.Fatalf("parallel owner: %v", err)
	}
	fixtureCheckSandbox(t, session, strings.TrimPrefix(provider.URL, "http://"), work, root)
	a, err := session.StartTurn(ctx, "initial-a", promptA)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := session.StartTurn(ctx, "initial-a", promptA); err != nil || duplicate != a {
		t.Fatalf("duplicate start was not stable: %+v, %v", duplicate, err)
	}
	if _, err := session.StartTurn(ctx, "initial-a", "changed"); !errors.Is(err, ErrCLIConflict) {
		t.Fatalf("same start ID with different text: %v", err)
	}
	first := fixtureNextInput(t, ctx, inputs)
	if first.count(steerText) != 0 {
		t.Fatal("steer marker preceded its delivery")
	}
	if _, err = session.Steer(ctx, "wrong-turn", "wrong-id", "wrong content"); !errors.Is(err, ErrCLIConflict) {
		t.Fatalf("wrong turn: %v", err)
	}
	accepted, err := session.Steer(ctx, a.TurnID, "steer-a", steerText)
	if err != nil || accepted.State != CLISteerAccepted || accepted.TurnID != a.TurnID || accepted.ModelResponseID != "" {
		t.Fatalf("expected accepted only: %+v, %v", accepted, err)
	}
	if dup, err := session.Steer(ctx, a.TurnID, "steer-a", steerText); err != nil || dup != accepted {
		t.Fatalf("duplicate was not stable: %+v, %v", dup, err)
	}
	if _, err := session.Steer(ctx, a.TurnID, "steer-a", "different"); !errors.Is(err, ErrCLIConflict) {
		t.Fatalf("same ID with different content: %v", err)
	}
	close(releaseA)
	input := fixtureNextInput(t, ctx, inputs)
	if input.count(steerText) != 1 || input.count("wrong content") != 0 {
		t.Fatal("the original turn did not contain exactly one delivery")
	}
	evidence, err := session.WaitSteer(ctx, "steer-a")
	if err != nil || evidence.State != CLISteerConsumed || evidence.TurnID != a.TurnID ||
		evidence.ThreadID != identity.ThreadID || evidence.UserItemID == "" || evidence.ModelResponseID == "" {
		t.Fatalf("same-turn inference evidence: %+v, %v", evidence, err)
	}
	finished, err := session.WaitTurn(ctx, a.TurnID)
	if err != nil || finished.Status != "completed" || !strings.EqualFold(strings.TrimSpace(finished.Reply), "CEDAR") {
		t.Fatalf("same-turn result: %+v, %v", finished, err)
	}
	if _, err := session.Steer(ctx, a.TurnID, "late", "late marker"); !errors.Is(err, ErrCLIConflict) {
		t.Fatalf("late steer: %v", err)
	}
	session.Close()
	if session.proc.cmd.ProcessState == nil || !session.proc.cmd.ProcessState.Success() {
		t.Fatal("Codex process did not exit cleanly after closing stdin")
	}
	t.Logf("A thread=%s turn=%s marker=%s userItem=%s modelResponse=%s copies=%d output=%s pid=%d exit=0",
		identity.ThreadID, a.TurnID, marker, evidence.UserItemID, evidence.ModelResponseID, input.count(steerText), finished.Reply, firstPID)

	session, err = pilot.Resume(ctx, "pilot-unit", identity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	if session.Identity().ThreadID != identity.ThreadID || session.Identity().Generation == identity.Generation {
		t.Fatalf("wrong resumed identity: %+v", session.Identity())
	}
	checked, err := session.LookupSteer(ctx, "steer-a")
	if err != nil || checked != evidence {
		t.Fatalf("durable same-turn receipt: %+v, %v", checked, err)
	}
	session.mu.Lock()
	stored := session.deliveries["steer-a"]
	session.mu.Unlock()
	if itemID := session.findUserItem(ctx, stored); itemID != evidence.UserItemID {
		t.Fatalf("runtime item lookup did not recover the original item: %q", itemID)
	}
	b, err := session.StartTurn(ctx, "after-resume", promptB)
	if err != nil {
		t.Fatal(err)
	}
	if b.TurnID == a.TurnID || fixtureNextInput(t, ctx, inputs).count(steerText) != 1 {
		t.Fatal("restored thread did not retain the original input")
	}
	resumed, err := session.WaitTurn(ctx, b.TurnID)
	if err != nil || resumed.Status != "completed" || strings.TrimSpace(resumed.Reply) == "" {
		t.Fatalf("resumed result: %+v, %v", resumed, err)
	}
	c, err := session.StartTurn(ctx, "cancel-turn", cancelPrompt)
	if err != nil {
		t.Fatal(err)
	}
	fixtureNextInput(t, ctx, inputs)
	if err := session.Interrupt(ctx, c.TurnID); err != nil {
		t.Fatal(err)
	}
	interrupted, err := session.WaitTurn(ctx, c.TurnID)
	if err != nil || interrupted.Status != "interrupted" || interrupted.Reply != "" {
		t.Fatalf("interrupted turn: %+v, %v", interrupted, err)
	}
	e, err := session.StartTurn(ctx, "crash-turn", crashPrompt)
	if err != nil {
		t.Fatal(err)
	}
	fixtureNextInput(t, ctx, inputs)
	crashText := "Unconsumed input " + rand.Text()
	crashed, err := session.Steer(ctx, e.TurnID, "steer-crash", crashText)
	if err != nil || crashed.State != CLISteerAccepted {
		t.Fatalf("pending crash steer: %+v, %v", crashed, err)
	}
	cliTerminateProcess(session.proc.cmd, true)
	session.Close()
	if session.proc.cmd.ProcessState == nil || session.proc.cmd.ProcessState.Success() {
		t.Fatal("forced exit was not observed")
	}
	session, err = pilot.Resume(ctx, "pilot-unit", session.Identity())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	unknown, err := session.LookupSteer(ctx, "steer-crash")
	if !errors.Is(err, ErrCLIUnknown) || unknown.State != CLISteerUnknown || unknown.UserItemID != "" ||
		unknown.ModelResponseID != "" || unknown.TurnID != e.TurnID {
		t.Fatalf("crash promoted unconsumed input: %+v, %v", unknown, err)
	}
	if dup, err := session.Steer(ctx, e.TurnID, "steer-crash", crashText); !errors.Is(err, ErrCLIUnknown) || dup != unknown {
		t.Fatalf("retry after crash was not fenced: %+v, %v", dup, err)
	}
	killed, err := session.WaitTurn(ctx, e.TurnID)
	if err != nil || killed.Status != "interrupted" {
		t.Fatalf("restored interrupted original turn: %+v, %v", killed, err)
	}
	t.Logf("B turn=%s recoveredItem=%s reply=%s, cancel=%s interrupted, crash=%s unknown, duplicate stayed fenced",
		b.TurnID, checked.UserItemID, resumed.Reply, c.TurnID, e.TurnID)
	finalPid := session.proc.cmd.Process.Pid
	session.Close()
	if session.proc.cmd.ProcessState == nil || !session.proc.cmd.ProcessState.Success() {
		t.Fatal("resumed process did not exit on close")
	}
	t.Logf("recovered child pid=%d exit=0; fixture cleanup owns model, listeners and private state", finalPid)

}

type fixtureMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type fixtureInput []fixtureMessage

func (input fixtureInput) count(text string) int {
	count := 0
	for _, message := range input {
		if message.Role == "user" && message.Content == text {
			count++
		}
	}
	return count
}

func fixtureInputFrom(r *http.Request) (fixtureInput, error) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" ||
		r.Header.Get("Authorization") != "" {
		return nil, errors.New("unexpected upstream request")
	}
	var in cliModelRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, cliLineLimit)).Decode(&in); err != nil {
		return nil, err
	}
	var messages []fixtureMessage
	for _, item := range in.Input {
		if item.Type != "message" || (item.Role != "user" && item.Role != "assistant") {
			continue
		}
		var parts []struct{ Text string }
		if json.Unmarshal(item.Content, &parts) != nil {
			continue
		}
		var content []string
		for _, part := range parts {
			if part.Text != "" {
				content = append(content, part.Text)
			}
		}
		messages = append(messages, fixtureMessage{Role: item.Role, Content: strings.Join(content, "\n")})
	}
	if len(messages) == 0 {
		return nil, errors.New("missing input")
	}
	return messages, nil
}

func fixtureNextInput(t *testing.T, ctx context.Context, inputs <-chan fixtureInput) fixtureInput {
	t.Helper()
	select {
	case input := <-inputs:
		return input
	case <-ctx.Done():
		t.Fatal("did not observe a Responses request")
		return nil
	}
}

func fixtureSSE(w http.ResponseWriter, responseID string, item map[string]any, input, output int) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": responseID}},
		{"type": "response.output_item.added", "output_index": 0, "item": item},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": responseID, "status": "completed",
			"usage": map[string]any{"input_tokens": input, "output_tokens": output, "total_tokens": input + output,
				"input_tokens_details":  map[string]int{"cached_tokens": 0},
				"output_tokens_details": map[string]int{"reasoning_tokens": 0}}}},
	} {
		body, _ := json.Marshal(event)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], body)
	}
}

func fixtureInfer(ctx context.Context, endpoint string, messages []fixtureMessage) (string, string, int, int, error) {
	body, _ := json.Marshal(map[string]any{"model": "iss04-fixture", "messages": messages, "temperature": 0, "max_tokens": 24})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", "", 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 25 * time.Second}
	response, err := client.Do(req)
	if err != nil {
		return "", "", 0, 0, err
	}
	defer response.Body.Close()
	var out struct {
		ID      string
		Choices []struct{ Message fixtureMessage }
		Usage   struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		}
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, cliLineLimit)).Decode(&out) != nil ||
		len(out.Choices) != 1 || out.ID == "" || out.Usage.PromptTokens < 1 || out.Usage.CompletionTokens < 1 {
		return "", "", 0, 0, errors.New("no recorded local model response")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), out.ID, out.Usage.PromptTokens, out.Usage.CompletionTokens, nil
}

func startFixtureModel(t *testing.T, ctx context.Context, root, llama, model string) string {
	t.Helper()
	llama, err := cliCanonicalPath(llama)
	if err != nil {
		t.Fatal(err)
	}
	model, err = cliCanonicalPath(model)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ports.Addr().String()
	ports.Close()
	port := strings.TrimPrefix(address, "127.0.0.1:")
	home := filepath.Join(root, "fixture-model")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	profile := cliSandbox(llama, filepath.Dir(llama), home, address)
	profile = strings.Replace(profile, fmt.Sprintf(`(allow network-outbound (remote tcp "localhost:%s"))`, port),
		fmt.Sprintf(`(allow network-bind (local tcp "localhost:%s"))
(allow network-inbound (local tcp "localhost:%s"))
(allow file-read* (literal %q) (path-ancestors %q))
(allow file-map-executable (subpath %q))
`, port, port, model, model, filepath.Dir(llama)), 1)
	profilePath := filepath.Join(home, "llama.sb")
	if err := os.WriteFile(profilePath, []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	log, err := os.OpenFile(filepath.Join(home, "model.stderr"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/sandbox-exec", "-f", profilePath, llama, "-m", model,
		"--host", "127.0.0.1", "--port", port, "--device", "none", "--fit", "off", "-ngl", "0",
		"-c", "2048", "-t", "2", "--parallel", "1", "--no-ui", "--alias", "iss04-fixture")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + home, "LANG=en_US.UTF-8"}
	cmd.Stderr = log
	cliConfigureProcess(cmd)
	if err := cmd.Start(); err != nil {
		log.Close()
		t.Fatal(err)
	}
	log.Close()
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		cliTerminateProcess(cmd, false)
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			cliTerminateProcess(cmd, true)
			<-exited
		}
		t.Logf("local inference PID=%d exit=%d", cmd.Process.Pid, cmd.ProcessState.ExitCode())
	})
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second}
	endpoint := "http://" + address
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return endpoint
			}
		}
		select {
		case <-ctx.Done():
		case <-exited:
		case <-time.After(100 * time.Millisecond):
			continue
		}
		stderr, _ := os.ReadFile(filepath.Join(home, "model.stderr"))
		t.Fatalf("offline model did not start: %s", stderr)
	}
}

func fixtureCheckSandbox(t *testing.T, s *CLISession, upstream, work, root string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err = cliCanonicalPath(executable)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.dir, "runtime")
	private := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(private, []byte("outside synthetic canary"), 0600); err != nil {
		t.Fatal(err)
	}
	readable := filepath.Join(work, "readable.txt")
	if err := os.WriteFile(readable, []byte("synthetic project canary"), 0600); err != nil {
		t.Fatal(err)
	}
	allowed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer allowed.Close()
	profile := filepath.Join(home, "canary.sb")
	if err := os.WriteFile(profile, []byte(cliSandbox(executable, work, home, allowed.Addr().String())), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/sandbox-exec", "-f", profile, executable, "-test.run", "^TestCLIPilotSandboxCanary$")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + home,
		"I3_CLI_SANDBOX_CANARY=1", "I3_CLI_CANARY_READ=" + readable, "I3_CLI_CANARY_PRIVATE=" + private,
		"I3_CLI_CANARY_WRITE=" + filepath.Join(home, "sandbox-write"),
		"I3_CLI_CANARY_ALLOWED=" + allowed.Addr().String(), "I3_CLI_CANARY_UPSTREAM=" + upstream}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("OS policy canary: %v\n%s", err, out)
	}
	t.Log("OS policy canary confirmed project R/O, private write, egress limited to relay, shell denied, non-root exec")
}

func TestCLIPilotSandboxCanary(t *testing.T) {
	if os.Getenv("I3_CLI_SANDBOX_CANARY") != "1" {
		t.Skip("only run as an isolated policy canary")
	}
	if os.Geteuid() <= 0 {
		t.Fatal("root identity")
	}
	if _, err := os.ReadFile(os.Getenv("I3_CLI_CANARY_READ")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(os.Getenv("I3_CLI_CANARY_PRIVATE")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("out-of-scope read: %v", err)
	}
	if err := os.WriteFile(os.Getenv("I3_CLI_CANARY_READ"), []byte("write canary"), 0600); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("project write: %v", err)
	}
	if err := os.WriteFile(os.Getenv("I3_CLI_CANARY_WRITE"), []byte("safe write"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/usr/bin/true").Run(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("external process exec: %v", err)
	}
	for _, allowed := range []bool{true, false} {
		entry := "I3_CLI_CANARY_ALLOWED"
		if !allowed {
			entry = "I3_CLI_CANARY_UPSTREAM"
		}
		conn, err := net.DialTimeout("tcp4", os.Getenv(entry), time.Second)
		if conn != nil {
			conn.Close()
		}
		if (allowed && err != nil) || (!allowed && !errors.Is(err, os.ErrPermission)) {
			t.Fatalf("unexpected connection result for allowed=%s: %v", strconv.FormatBool(allowed), err)
		}
	}
}
