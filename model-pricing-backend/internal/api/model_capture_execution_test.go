package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"model_bss/internal/infra/config"
)

func TestCaptureExecutionCredential(t *testing.T) {
	deps := &SupplyDeps{}
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", "https://agent.invalid")
	legacy := strings.Repeat("a", 32)
	t.Setenv("MODEL_BSS_AGENT_CATALOG_TOKEN", legacy)
	for _, token := range []string{"", legacy, strings.Repeat("x", 31), strings.Repeat(" ", 32)} {
		t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", token)
		if deps.captureExecutionAgent() != nil {
			t.Fatal("accepted a missing, shared, or short credential")
		}
	}
	t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", strings.Repeat("x", 32))
	if agent := deps.captureExecutionAgent(); agent == nil || agent.token == legacy {
		t.Fatal("missing dedicated credential")
	}
	for _, origin := range []string{"http://agent.invalid", "http://bss-agent-web-http.invalid", "https://user@agent.invalid", "http://127.0.0.1/path"} {
		t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", origin)
		if deps.captureExecutionAgent() != nil {
			t.Fatalf("accepted invalid origin %s", origin)
		}
	}
	for _, origin := range []string{"http://127.0.0.1:3080", "http://[::1]", "http://bss-agent-web-http:3080"} {
		t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", origin)
		if deps.captureExecutionAgent() == nil {
			t.Fatalf("rejected local origin %s", origin)
		}
	}
}

func TestPreconfiguredAgent(t *testing.T) {
	for _, name := range []string{"MODEL_BSS_AGENT_WEB_ORIGIN", "MODEL_BSS_AGENT_EXECUTION_TOKEN", "MODEL_BSS_AGENT_CATALOG_TOKEN"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	token := strings.Repeat("a", 64)
	deps := &SupplyDeps{BSSAgent: config.BSSAgent{Enable: true, BaseURL: "https://10.19.218.33:8443", ExecutionToken: token}}
	a := deps.captureExecutionAgent()
	if a == nil || a.token != token || a.client.Transport != sharedCaptureTransport() || len(sharedCaptureTransport().TLSClientConfig.RootCAs.Subjects()) != 1 {
		t.Fatal("missing shared configuration or CA")
	}
	deps.BSSAgent.Enable = false
	if deps.captureExecutionAgent() != nil {
		t.Fatal("disabled profile active")
	}
	deps.BSSAgent.Enable = true
	deps.BSSAgent.BaseURL = "http://127.0.0.1:3080"
	if deps.captureExecutionAgent() != nil {
		t.Fatal("insecure YAML profile")
	}
	deps.BSSAgent.BaseURL = "https://agent.invalid"
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", "http://bss-agent-web-http:3080")
	if deps.captureExecutionAgent() != nil {
		t.Fatal("mixed local address and shared token")
	}
	t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", strings.Repeat("b", 64))
	local := deps.captureExecutionAgent()
	if local == nil || local.token == token || local.client.Transport != nil {
		t.Fatal("local override failed")
	}
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", "")
	if deps.captureExecutionAgent() != nil {
		t.Fatal("mixed shared address and local token")
	}
}

func TestCaptureExecutionRejectsInvalidResponses(t *testing.T) {
	e := captureExecution{Attempt: uuid.NewString(), BatchID: uuid.NewString(), Vendor: "beta", Accepted: true}
	part := captureDelivery{Attempt: e.Attempt, BatchID: e.BatchID, Vendor: e.Vendor, Status: "PARTIAL", Models: []captureObservedModel{{NativeID: "alpha"}}}
	for _, tc := range []struct {
		name     string
		code     int
		response string
		result   bool
		want     error
	}{
		{"rate limit", 429, "", false, errCaptureBackoff},
		{"wrong id", 200, `{"status":"SUCCEEDED","count":0,"taskId":"other"}`, false, errCaptureInvalid},
		{"missing task", 404, "", false, nil},
		{"conflict", 409, "", false, nil},
		{"redirect", 307, "", false, nil},
		{"missing page", 200, captureJSON(map[string]any{"result": part}), true, errCaptureInvalid},
		{"repeated offset", 200, captureJSON(map[string]any{"result": part, "nextOffset": 0}), true, errCaptureInvalid},
		{"wrong attempt", 200, strings.Replace(captureJSON(map[string]any{"result": part, "nextOffset": 1}), e.Attempt, uuid.NewString(), 1), true, errCaptureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("accepted attempt resubmitted")
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.response)
			}))
			defer server.Close()
			a := configuredCaptureAgent(server.URL, uuid.NewString(), "/internal/bss/model-capture")
			var err error
			if tc.result {
				_, err = a.executionResult(t.Context(), e, captureExecutionStatus{TaskID: e.Attempt, Status: part.Status, Count: 2})
			} else {
				_, err = a.pollExecution(t.Context(), e)
			}
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("invalid response accepted: %v", err)
			}
		})
	}
}

// Run inside the existing isolated capture-store fixture, before other tests
// create leftover queued jobs.
func testCaptureDispatch(t *testing.T, store captureStore, registry []captureVendor) {
	ctx := t.Context()
	token := uuid.NewString()
	var posts, cancels, pages atomic.Int32
	var refused atomic.Bool
	const prefix = "/internal/bss/model-capture"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong execution credential")
		}
		path := strings.TrimPrefix(r.URL.Path, prefix)
		reply := json.NewEncoder(w)
		switch {
		case r.Method == "GET" && path == "/capabilities":
			if refused.Load() {
				http.Error(w, "sensitive", http.StatusForbidden)
				return
			}
			reply.Encode(captureCapabilities{Protocol: captureExecutionProtocol, Vendors: registry, SupportsVendorSources: true})
		case r.Method == "POST" && path == "/execute":
			posts.Add(1)
			var request struct {
				Protocol string     `json:"protocol"`
				Job      captureJob `json:"job"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Protocol != captureExecutionProtocol || !captureUUID(request.Job.Attempt) || request.Job.Vendor != "beta" {
				t.Error("malformed dispatch")
			}
			reply.Encode(captureExecutionStatus{TaskID: request.Job.Attempt, Status: "RUNNING", Count: 2})
		case r.Method == "POST" && strings.HasSuffix(path, "/cancel"):
			cancels.Add(1)
			w.WriteHeader(204)
		case r.Method == "GET" && strings.HasPrefix(path, "/execute/"):
			attempt, suffix, _ := strings.Cut(strings.TrimPrefix(path, "/execute/"), "/")
			if suffix == "" {
				reply.Encode(captureExecutionStatus{TaskID: attempt, Status: "PARTIAL", Count: 2})
				return
			}
			if suffix != "result" {
				t.Error("unexpected endpoint")
			}
			var batch string
			if err := store.db.QueryRowContext(ctx, "SELECT batch_id::text FROM model_catalog.capture_jobs WHERE attempt=$1", attempt).Scan(&batch); err != nil {
				t.Error(err)
			}
			offset := r.URL.Query().Get("offset")
			part := captureDelivery{BatchID: batch, Attempt: attempt, Vendor: "beta", Status: "PARTIAL", Models: []captureObservedModel{{NativeID: "dispatch-" + offset}}}
			pages.Add(1)
			if offset == "0" {
				part.Summary = "first page"
				part.Snapshot = json.RawMessage(`{"_execution":{"forged":true},"progress":{"models":2}}`)
				reply.Encode(map[string]any{"result": part, "nextOffset": 1})
			} else {
				reply.Encode(map[string]any{"result": part})
			}
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer server.Close()
	a := configuredCaptureAgent(server.URL, token, prefix)
	var refresh time.Time
	next := func() captureExecution {
		t.Helper()
		e, err := store.nextExecution(ctx, a, &refresh)
		if err != nil || e == nil {
			t.Fatalf("claim: %v %v", e, err)
		}
		return *e
	}
	start := func() captureExecution {
		t.Helper()
		cmd := captureStart{Kind: "start", Protocol: captureProtocol, RequestID: uuid.NewString(), Action: "standard-model-update", Scope: captureScope{Kind: "vendors", Vendors: []string{"beta"}}}
		if _, err := store.start(ctx, store.db, cmd, 7); err != nil {
			t.Fatal(err)
		}
		e := next()
		if e.BatchID != cmd.RequestID || e.Endpoint != a.endpoint || strings.Contains(captureJSON(e), token) {
			t.Fatal("invalid saved dispatch")
		}
		return e
	}
	resume := func(original captureExecution) captureExecution {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `UPDATE model_catalog.capture_jobs SET lease_until=now() WHERE attempt=$1`, original.Attempt); err != nil {
			t.Fatal(err)
		}
		e := next()
		if e.Attempt != original.Attempt || e.Body != original.Body || !e.Deadline.Equal(original.Deadline) {
			t.Fatal("resume changed attempt")
		}
		return e
	}
	e := start()
	e = resume(e)
	local, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- store.runExecution(local, a, e) }()
	defer stop()
	until := time.Now().Add(time.Second)
	for {
		var summary string
		if err := store.db.QueryRowContext(ctx, `SELECT summary FROM model_catalog.capture_jobs WHERE attempt=$1`, e.Attempt).Scan(&summary); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(summary, "已发现 2 个型号") {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("missing progress: %s", summary)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown: %v", err)
	}
	e = resume(e)
	if !e.Accepted {
		t.Fatal("lost acceptance")
	}
	if err := store.runExecution(ctx, a, e); err != nil {
		t.Fatal(err)
	}
	var summary string
	var n int
	if err := store.db.QueryRowContext(ctx, `SELECT summary,(SELECT count(*) FROM model_catalog.capture_candidates WHERE batch_id=$1)
		FROM model_catalog.capture_jobs WHERE batch_id=$1 AND status='PARTIAL' AND NOT(snapshot ? '_execution')`, e.BatchID).Scan(&summary, &n); err != nil || summary != "first page" || n != 2 {
		t.Fatalf("settlement: %s %d %v", summary, n, err)
	}
	if err := store.deliver(ctx, captureDelivery{Attempt: e.Attempt, BatchID: e.BatchID, Vendor: e.Vendor, Status: "FAILED"}); !errors.Is(err, errCaptureStale) {
		t.Fatalf("late receipt: %v", err)
	}
	e = start()
	e.Deadline = time.Now().Add(-time.Minute)
	if err := store.runExecution(ctx, a, e); err != nil {
		t.Fatal(err)
	}
	e = start()
	e.Endpoint = "https://another.invalid"
	if err := store.runExecution(ctx, a, e); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 || pages.Load() != 2 || cancels.Load() != 1 {
		t.Fatalf("posts=%d pages=%d cancels=%d", posts.Load(), pages.Load(), cancels.Load())
	}
	refused.Store(true)
	e = start()
	if err := store.runExecution(ctx, a, e); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT summary FROM model_catalog.capture_jobs WHERE attempt=$1 AND status='FAILED'`, e.Attempt).Scan(&summary); err != nil ||
		!strings.Contains(summary, "403") || strings.Contains(summary, "sensitive") || posts.Load() != 1 {
		t.Fatalf("unexpected capabilities refusal: %q %v", summary, err)
	}
}
