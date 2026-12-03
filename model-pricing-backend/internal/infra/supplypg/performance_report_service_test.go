package supplypg

import (
	"errors"
	"testing"

	"model_bss/internal/domain/supply"
)

// 平台把 JSON/HTML 错误体当成 200 返回时，绝不能落成 .xlsx 发给客户。
func TestBuildPerformanceReportRejectsNonXLSX(t *testing.T) {
	const jobID = "j_20261202_101551_117e49"
	for name, content := range map[string][]byte{
		"json error": []byte(`{"code":500,"message":"internal error"}`),
		"html page":  []byte(`<!doctype html><html></html>`),
		"empty":      nil,
		"short":      []byte("PK"),
	} {
		if _, err := buildPerformanceReport(jobID, content); !errors.Is(err, supply.ErrReadContract) {
			t.Fatalf("%s: err=%v, want ErrReadContract", name, err)
		}
	}
}

func TestBuildPerformanceReportAcceptsXLSX(t *testing.T) {
	const jobID = "j_20261202_101551_117e49"
	content := append([]byte{'P', 'K', 0x03, 0x04}, []byte("rest-of-zip")...)
	report, err := buildPerformanceReport(jobID, content)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if report.Name != jobID+"_performance-report.xlsx" {
		t.Fatalf("name=%q", report.Name)
	}
	if report.ContentType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("content_type=%q", report.ContentType)
	}
	if string(report.Content) != string(content) {
		t.Fatal("content changed")
	}
}

// 没有平台任务号的报告（手工上传）不该被当成可下载的压测报告。
func TestBuildPerformanceReportRejectsNonPlatformJobID(t *testing.T) {
	for _, jobID := range []string{"", "15", "MANUAL-1", "j_", "j_../../etc/passwd"} {
		if _, err := buildPerformanceReport(jobID, []byte{'P', 'K', 0x03, 0x04}); !errors.Is(err, supply.ErrNotFound) {
			t.Fatalf("jobID=%q err=%v, want ErrNotFound", jobID, err)
		}
	}
}
