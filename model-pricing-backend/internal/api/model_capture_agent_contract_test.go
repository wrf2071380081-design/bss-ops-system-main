package api

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Opt in with the absolute path to the companion enterprise/agent-platform checkout.
// No database or external website is used. Exercise the actual Go and Node wire formats.
func TestCaptureAgentHTTPContract(t *testing.T) {
	dir := os.Getenv("CAPTURE_AGENT_TEST_DIR")
	if dir == "" {
		t.Skip("set CAPTURE_AGENT_TEST_DIR to run the two-repository HTTP contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token := uuid.NewString()
	other := uuid.NewString()
	cmd := exec.CommandContext(ctx, "node", filepath.Join(dir, "tests", "fixtures", "capture-http.ts"), t.TempDir())
	cmd.Env = append(os.Environ(), "CAPTURE_TEST_CLIENTS="+captureJSON(map[string]string{"dev": token, "test": other}))
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	origin := strings.TrimSpace(line)
	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		t.Fatal("fixture must use loopback")
	}
	agent := configuredCaptureAgent(origin, token, "/internal/bss/model-capture")
	caps, err := agent.capabilities(ctx)
	if err != nil || len(caps.Vendors) == 0 {
		t.Fatalf("capabilities: %v", err)
	}
	job := captureJob{BatchID: uuid.NewString(), Vendor: "deepseek", Attempt: uuid.NewString(), ModelIDs: []string{},
		Scope: captureScope{Kind: "vendors", Vendors: []string{"deepseek"}}, SupportsProgress: true}
	e := captureExecution{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: job.Attempt,
		Body: captureJSON(map[string]any{"protocol": captureExecutionProtocol, "job": job})}
	for i := 0; i < 2; i++ {
		if _, err := agent.pollExecution(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	e.Accepted = true
	unauthorized := configuredCaptureAgent(origin, other, "/internal/bss/model-capture")
	if _, err := unauthorized.pollExecution(ctx, e); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unexpected cross-client response: %v", err)
	}
	for {
		state, err := agent.pollExecution(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		if state.Status == "RUNNING" || state.Status == "QUEUED" {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		result, err := agent.executionResult(ctx, e, state)
		if err != nil || len(result.Models) != 21 || len(result.Snapshot) == 0 || result.Summary == "" {
			t.Fatalf("state=%+v, models=%d, snapshot bytes=%d, err=%v", state, len(result.Models), len(result.Snapshot), err)
		}
		break
	}
}
