package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"model_bss/internal/infra/config"
)

const captureExecutionProtocol = "capture-execution-v1"

func (deps *SupplyDeps) captureExecutionConfig() (string, string) {
	origin, hasOrigin := os.LookupEnv("MODEL_BSS_AGENT_WEB_ORIGIN")
	token, hasToken := os.LookupEnv("MODEL_BSS_AGENT_EXECUTION_TOKEN")
	// An incomplete override must never send the YAML credential to another host.
	if !hasOrigin && !hasToken && deps != nil && deps.BSSAgent.Enable {
		origin, token = deps.BSSAgent.BaseURL, deps.BSSAgent.ExecutionToken
		if !strings.HasPrefix(origin, "https://") {
			return "", ""
		}
	}
	target, err := url.Parse(origin)
	if err != nil || target.Hostname() == "" || target.ForceQuery {
		return "", ""
	}
	// Only permit cleartext over loopback or the private Compose link.
	host := strings.ToLower(target.Hostname())
	if target.Scheme == "http" && host != "localhost" && host != "bss-agent-web-http" && !net.ParseIP(host).IsLoopback() {
		return "", ""
	}
	if len(token) > 480 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 || token == os.Getenv("MODEL_BSS_AGENT_CATALOG_TOKEN") {
		token = ""
	}
	return origin, token
}

func (deps *SupplyDeps) captureExecutionAgent() *captureAssistant {
	origin, token := deps.captureExecutionConfig()
	return configuredCaptureAgent(origin, token, "/internal/bss/model-capture")
}

// CheckCaptureConnection verifies the same credentials and TLS as the dispatcher without opening the database.
func CheckCaptureConnection(ctx context.Context, cfg config.BSSAgent) error {
	agent := (&SupplyDeps{BSSAgent: cfg}).captureExecutionAgent()
	if agent == nil {
		return errors.New("Agent capture disabled or configuration incomplete")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := agent.capabilities(ctx)
	return err
}

type captureCapabilities struct {
	Protocol              string          `json:"protocol"`
	Vendors               []captureVendor `json:"vendors"`
	SupportsVendorSources bool            `json:"supportsVendorSources"`
}

type captureExecutionStatus struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
	Count  int    `json:"count"`
}

var errCaptureBackoff = errors.New("采集服务暂时繁忙")

// Never return upstream error bodies or request headers to logs or the queue.
func (a *captureAssistant) executionRequest(ctx context.Context, method, path, body string, out any, limit int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.endpoint+path, strings.NewReader(body))
	if err != nil {
		return 0, errCaptureInvalid
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return 0, errCaptureBackoff
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 429 || res.StatusCode == 408 || res.StatusCode >= 500:
		return 0, errCaptureBackoff
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return 0, fmt.Errorf("采集服务请求失败（HTTP %d）", res.StatusCode)
	case out == nil:
		return 0, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return 0, errCaptureBackoff
	}
	if int64(len(data)) > limit {
		return 0, errCaptureInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF {
		return 0, errCaptureInvalid
	}
	return int64(len(data)), nil
}

func (a *captureAssistant) capabilities(ctx context.Context) (captureCapabilities, error) {
	var caps captureCapabilities
	_, err := a.executionRequest(ctx, http.MethodGet, "/capabilities", "", &caps, 128<<10)
	if err == nil && (caps.Protocol != captureExecutionProtocol || len(caps.Vendors) == 0 || !caps.SupportsVendorSources) {
		err = errCaptureInvalid
	}
	return caps, err
}

// Frozen before the first network write. Store the exact JSON string because
// PostgreSQL jsonb normalizes key order. No credential is part of this record.
type captureExecution struct {
	BatchID  string    `json:"batchId"`
	Vendor   string    `json:"vendor"`
	Attempt  string    `json:"attempt"`
	Endpoint string    `json:"endpoint"`
	Body     string    `json:"body"`
	Deadline time.Time `json:"deadline"`
	Accepted bool      `json:"accepted"`
	Failure  string    `json:"failure,omitempty"`
}

func (e captureExecution) path() string {
	return "/execute/" + e.Attempt
}

func (a *captureAssistant) pollExecution(ctx context.Context, e captureExecution) (captureExecutionStatus, error) {
	status := captureExecutionStatus{Count: -1}
	method, path, body := http.MethodGet, e.path(), ""
	if !e.Accepted {
		method, path, body = http.MethodPost, "/execute", e.Body
	}
	if _, err := a.executionRequest(ctx, method, path, body, &status, 16<<10); err != nil {
		return status, err
	}
	if status.TaskID != e.Attempt || status.Count < 0 {
		return status, errCaptureInvalid
	}
	switch status.Status {
	case "QUEUED", "RUNNING", "SUCCEEDED", "PARTIAL", "FAILED", "CANCELLED":
		return status, nil
	}
	return status, errCaptureInvalid
}

func (a *captureAssistant) executionResult(ctx context.Context, e captureExecution, status captureExecutionStatus) (captureDelivery, error) {
	var result captureDelivery
	remaining := int64(64 << 20)
	for offset := 0; ; {
		var page struct {
			Result     captureDelivery `json:"result"`
			NextOffset *int            `json:"nextOffset"`
		}
		n, err := a.executionRequest(ctx, http.MethodGet, e.path()+"/result?offset="+strconv.Itoa(offset), "", &page, min(4<<20, remaining))
		if err != nil {
			return captureDelivery{}, err
		}
		remaining -= n
		part := page.Result
		if part.BatchID != e.BatchID || part.Vendor != e.Vendor || part.Attempt != e.Attempt ||
			part.Status != status.Status || part.Models == nil || len(part.Models) > status.Count-offset {
			return captureDelivery{}, errCaptureInvalid
		}
		if offset == 0 {
			result = part
		} else {
			if len(part.Snapshot) != 0 || part.Summary != "" {
				return captureDelivery{}, errCaptureInvalid
			}
			result.Models = append(result.Models, part.Models...)
		}
		offset += len(part.Models)
		if page.NextOffset == nil {
			if offset != status.Count {
				return captureDelivery{}, errCaptureInvalid
			}
			return result, nil
		}
		if *page.NextOffset != offset || len(part.Models) == 0 || offset >= status.Count {
			return captureDelivery{}, errCaptureInvalid
		}
	}
}
