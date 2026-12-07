package api

import (
	"testing"

	"model_bss/internal/infra/supplypg"
)

// 申报结果推导（供应商门户「结果」tag 的来源）。
//
// 2026-12-07 之前 PARTIAL 是死分支：审批只写 decision、不写 row_status，
// 被拒行永远停在 PENDING，于是 approved>0 且 rejected==0 → 一律判「通过」。
// 现在审批会把被拒行的 row_status 置 REJECTED，这三条用例守着这份契约。
func TestDeriveSubmissionResult(t *testing.T) {
	rows := func(statuses ...string) []supplypg.SubmissionRowRecord {
		out := make([]supplypg.SubmissionRowRecord, 0, len(statuses))
		for _, status := range statuses {
			out = append(out, supplypg.SubmissionRowRecord{RowStatus: status})
		}
		return out
	}
	cases := []struct {
		name   string
		status string
		rows   []supplypg.SubmissionRowRecord
		want   string
	}{
		{"全部接入 → 通过", "PROCESSING", rows("ADMITTED", "ADMITTED"), "APPROVED"},
		{"部分接入 + 部分被拒 → 部分通过", "PROCESSING", rows("ADMITTED", "REJECTED"), "PARTIAL"},
		{"全部被拒 → 不通过", "REJECTED", rows("REJECTED", "REJECTED"), "REJECTED"},
		{"还没接入 → 办理中", "PROCESSING", rows("PENDING", "PENDING"), "IN_PROGRESS"},
		{"待审批 → 办理中", "PENDING_APPROVAL", rows("PENDING"), "IN_PROGRESS"},
	}
	for _, c := range cases {
		if got := deriveSubmissionResult(c.status, c.rows); got != c.want {
			t.Fatalf("%s：got %s，want %s", c.name, got, c.want)
		}
	}
}
