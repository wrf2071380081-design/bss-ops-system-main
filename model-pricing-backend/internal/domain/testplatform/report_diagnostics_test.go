package testplatform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestExtractReportDiagnosticsKeepsOnlySafeFacts(t *testing.T) {
	start := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	finish := start.Add(2 * time.Second)
	data := ExtractReportDiagnostics(JobState{StartedAt: &start, FinishedAt: &finish}, []byte(`{
	  "details":[
	    {"probe_id":"openai-chat","verdict":"fail","latency_ms":42.5,"http_status":401,"error_raw":{"message":"secret-token"}},
	    {"probe_id":"openai-responses","verdict":"inconclusive","detail":"context deadline exceeded: secret-token"},
	    {"probe_id":"anthropic-messages","verdict":"pass","latency_ms":120,"response_snippet":"secret-token"}
	  ],
	  "job_meta":{"api_key":"secret-token"}
	}`))
	if data == nil || data.DurationMS == nil || *data.DurationMS != 2000 || len(data.Probes) != 3 {
		t.Fatal("duration and protocol results were not projected")
	}
	if probe := data.Probes[0]; probe.HTTPStatus != 401 || probe.LatencyMS == nil || *probe.LatencyMS != 42.5 || probe.Error != "鉴权失败" {
		t.Fatalf("unexpected HTTP failure projection: %+v", probe)
	}
	if data.Probes[1].Error != "请求超时" || data.Probes[2].Error != "" {
		t.Fatal("timeout should be shown only for the affected protocol")
	}
	wire, err := json.Marshal(data)
	if err != nil || strings.Contains(string(wire), "secret-token") {
		t.Fatal("diagnostics included upstream request or credential contents")
	}
}

func TestExtractReportDiagnosticsUsesSamePressureTierAsMetrics(t *testing.T) {
	data := ExtractReportDiagnostics(JobState{}, []byte(`{
	  "job_meta":{"duration_ms":60000},
	  "metrics":{"performance_tiers":[
	    {"outcome":"completed","summary":{"concurrency":1,"error_counts":{"http_500":2}}},
	    {"outcome":"completed","summary":{"concurrency":10,"error_counts":{"http_429":3,"secret-token":2}}},
	    {"outcome":"failed","summary":{"concurrency":50,"error_counts":{"http_500":99}}}
	  ]}
	}`))
	if data == nil || data.DurationMS == nil || *data.DurationMS != 60000 || len(data.Errors) != 2 {
		t.Fatal("pressure diagnostics must use the selected completed tier")
	}
	counts := map[string]int64{}
	for _, entry := range data.Errors {
		counts[entry.Label] = entry.Count
	}
	if counts["请求受限或额度不足"] != 3 || counts["其他上游错误"] != 2 {
		t.Fatalf("unexpected pressure error categories: %v", counts)
	}
}
