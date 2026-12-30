package testplatform

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ReportDiagnostics contains only displayable facts. Upstream error bodies,
// response snippets and headers may echo credentials and must stay private.
type ReportDiagnostics struct {
	DurationMS *int64             `json:"duration_ms,omitempty"`
	Error      string             `json:"error,omitempty"`
	Probes     []ReportProbe      `json:"probes,omitempty"`
	Errors     []ReportErrorCount `json:"errors,omitempty"`
}

type ReportErrorCount struct {
	Label string `json:"label"`
	Count int64  `json:"count"`
}

type ReportProbe struct {
	Protocol   string   `json:"protocol"`
	Verdict    string   `json:"verdict"`
	HTTPStatus int      `json:"http_status,omitempty"`
	LatencyMS  *float64 `json:"latency_ms,omitempty"`
	Error      string   `json:"error,omitempty"`
}

type diagnosticProbe struct {
	ID         string          `json:"probe_id"`
	Verdict    string          `json:"verdict"`
	HTTPStatus int             `json:"http_status"`
	LatencyMS  *float64        `json:"latency_ms"`
	Error      json.RawMessage `json:"error_raw"`
	Detail     string          `json:"detail"`
}

func ExtractReportDiagnostics(state JobState, archived []byte) *ReportDiagnostics {
	var summary struct {
		Probes []diagnosticProbe `json:"protocolprobe"`
	}
	_ = json.Unmarshal(state.Summary, &summary)
	var report struct {
		Details []diagnosticProbe `json:"details"`
		Error   json.RawMessage   `json:"error"`
		JobMeta struct {
			StartedAt  *time.Time `json:"started_at"`
			FinishedAt *time.Time `json:"finished_at"`
			DurationMS *int64     `json:"duration_ms"`
		} `json:"job_meta"`
	}
	_ = json.Unmarshal(archived, &report)
	if state.StartedAt == nil || state.FinishedAt == nil {
		state.StartedAt, state.FinishedAt = report.JobMeta.StartedAt, report.JobMeta.FinishedAt
	}
	details := ReportDiagnostics{Error: ReportError(string(state.Error))}
	if details.Error == "" {
		details.Error = ReportError(string(report.Error))
	}
	if state.StartedAt != nil && state.FinishedAt != nil && state.FinishedAt.After(*state.StartedAt) {
		ms := state.FinishedAt.Sub(*state.StartedAt).Milliseconds()
		details.DurationMS = &ms
	} else if report.JobMeta.DurationMS != nil && *report.JobMeta.DurationMS >= 0 {
		details.DurationMS = report.JobMeta.DurationMS
	}
	probes := summary.Probes
	if len(probes) == 0 {
		probes = report.Details
	}
	protocolNames := make(map[string]string, len(builtinProtocols))
	for _, protocol := range builtinProtocols {
		protocolNames[protocol.ID] = protocol.Name
	}
	for _, probe := range probes {
		name, known := protocolNames[probe.ID]
		if probe.ID == "" {
			continue
		}
		if !known {
			name = "其他协议"
		}
		result := ReportProbe{Protocol: name, Verdict: strings.ToLower(strings.TrimSpace(probe.Verdict))}
		switch result.Verdict {
		case "pass", "fail", "inconclusive":
		case "pass_with_warnings":
			result.Verdict = "pass"
		default:
			continue
		}
		if probe.HTTPStatus >= 100 && probe.HTTPStatus <= 599 {
			result.HTTPStatus = probe.HTTPStatus
		}
		if probe.LatencyMS != nil && *probe.LatencyMS >= 0 && *probe.LatencyMS < float64(math.MaxInt64) {
			result.LatencyMS = probe.LatencyMS
		}
		if result.Verdict != "pass" {
			result.Error = reportHTTPError(result.HTTPStatus)
			if result.Error == "" {
				result.Error = ReportError(string(probe.Error) + " " + probe.Detail)
			}
		}
		details.Probes = append(details.Probes, result)
		if len(details.Probes) == ProtocolMaxCount {
			break
		}
	}
	tier := bestTier(decodeObject(state.Summary), decodeObject(archived))
	counts, _ := tier["error_counts"].(map[string]any)
	byReason := make(map[string]int64)
	for kind, rawCount := range counts {
		count, ok := integerValue(rawCount)
		if !ok || count <= 0 {
			continue
		}
		label := ReportError(kind)
		if code, err := strconv.Atoi(kind); err == nil && code >= 400 && code <= 599 {
			label = reportHTTPError(code)
		}
		if label == "" {
			label = "其他上游错误"
		}
		if count <= math.MaxInt64-byReason[label] {
			byReason[label] += count
		}
	}
	for label, count := range byReason {
		details.Errors = append(details.Errors, ReportErrorCount{Label: label, Count: count})
	}
	sort.Slice(details.Errors, func(i, j int) bool { return details.Errors[i].Label < details.Errors[j].Label })
	if details.DurationMS == nil && details.Error == "" && len(details.Probes) == 0 && len(details.Errors) == 0 {
		return nil
	}
	return &details
}

var reportHTTPStatus = regexp.MustCompile(`(?i)\b(?:HTTP(?:/\d+(?:\.\d+)?)?|status(?:_code| code)?)[\s_:="]+([45]\d\d)\b`)

func ReportError(text string) string {
	if parsed := reportHTTPStatus.FindStringSubmatch(text); len(parsed) == 2 {
		code, _ := strconv.Atoi(parsed[1])
		return reportHTTPError(code)
	}
	text = strings.ToLower(text)
	switch {
	case strings.Contains(text, "timeout"), strings.Contains(text, "timed out"), strings.Contains(text, "deadline exceeded"):
		return "请求超时"
	case strings.Contains(text, "unauthorized"), strings.Contains(text, "invalid_api_key"), strings.Contains(text, "authentication_error"):
		return "鉴权失败"
	case strings.Contains(text, "rate limit"), strings.Contains(text, "rate_limit"), strings.Contains(text, "quota"):
		return "请求受限或额度不足"
	case strings.Contains(text, "connection refused"), strings.Contains(text, "connection reset"), strings.Contains(text, "no such host"):
		return "无法连接上游接口"
	default:
		return ""
	}
}

func reportHTTPError(code int) string {
	switch {
	case code == 400, code == 422:
		return "上游拒绝请求参数"
	case code == 401, code == 403:
		return "鉴权失败"
	case code == 404:
		return "上游找不到接口或模型"
	case code == 408, code == 504:
		return "请求超时"
	case code == 429:
		return "请求受限或额度不足"
	case code >= 500:
		return "上游服务异常"
	case code >= 400:
		return "上游拒绝请求"
	default:
		return ""
	}
}
