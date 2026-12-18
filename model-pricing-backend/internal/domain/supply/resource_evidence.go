package supply

import (
	"errors"
	"math"
	"time"
)

type ResourceEvidenceChange struct {
	Resource *Resource
	Outcome  string
	Changed  bool
}

// ErrTestEvidenceRequired 表示登记接入缺少可用的测试证据：
// 报告不存在、未通过，或测试目标已变化（指纹不符导致报告失效）。
// ErrTestInProgress 表示该资源/申报行还有测试在跑，此时不允许改动测试目标或撤回。
var ErrTestInProgress = errors.New("test is in progress")

var ErrTestEvidenceRequired = errors.New("test evidence is required and must still be valid")

var ErrInternalConnectivityRequired = errors.New("a passing internal connectivity test is required before admission")

// ErrBusinessPreconditionRequired 是本批（任务 13 / D11-c）新增的商务前置：
// 规则 14「已有供应商只有现行商务资料有效且适用于本次接入时才沿用；资料缺失/无效/不适用时
// 须明确必要商务事项和办理人」。接入（自动已接入）前若不满足，必须拦住并给出商务事项。
var ErrBusinessPreconditionRequired = errors.New("business precondition (valid contract or credit) is required before admission")

func ProposeTestEvidence(r *Resource, report *ResourceReportSummary, now time.Time) (*ResourceEvidenceChange, error) {
	if r == nil {
		return nil, ErrNotFound
	}
	if report == nil {
		return nil, ErrDependencyUnavailable
	}
	if !validID(r.ID) || !validID(r.SupplierID) || !validID(r.StandardModelID) || !validID(r.OriginRowID) || (r.Region != "CN" && r.Region != "OVERSEAS") || !resourceStateKnown(r.State) || r.EverAdmitted != (r.State == "ADMITTED" || r.State == "OFFLINE") || now.IsZero() {
		return nil, ErrReadContract
	}
	for _, version := range []uint64{r.Revision, r.OriginRowVersion, r.TargetVersion, report.Sequence, report.OriginRowVersion, report.TargetVersion} {
		if version == 0 || version > math.MaxInt64 {
			return nil, ErrReadContract
		}
	}
	if (r.LatestReportID == "") != (r.LatestReportSequence == 0) || r.LatestReportSequence > math.MaxInt64 || (r.LatestReportID != "" && !validID(r.LatestReportID)) {
		return nil, ErrReadContract
	}
	if !validID(report.ID) || (report.ResourceID != "" && report.ResourceID != r.ID) || report.SupplierID != r.SupplierID || report.StandardModelID != r.StandardModelID || report.Region != r.Region || report.OriginRowID != r.OriginRowID {
		return nil, ErrReadContract
	}
	if report.TargetVersion > r.TargetVersion || report.OriginRowVersion > r.OriginRowVersion {
		return nil, ErrRevisionConflict
	}
	copy := *r
	result := &ResourceEvidenceChange{Resource: &copy}
	if report.ID == r.LatestReportID && report.Sequence != r.LatestReportSequence {
		return nil, ErrReadContract
	}
	if report.Sequence == r.LatestReportSequence && report.ID != r.LatestReportID {
		return nil, ErrReadContract
	}
	if report.TargetVersion < r.TargetVersion || report.OriginRowVersion < r.OriginRowVersion {
		result.Outcome = "IGNORED_STALE_TARGET"
		return result, nil
	}
	if report.Sequence < r.LatestReportSequence {
		result.Outcome = "IGNORED_OLDER"
		return result, nil
	}
	if report.ID == r.LatestReportID {
		result.Outcome = "NOOP"
		return result, nil
	}
	if r.Revision >= math.MaxInt64 {
		return nil, ErrRevisionConflict
	}
	copy.LatestReportID = report.ID
	copy.LatestReportSequence = report.Sequence
	copy.Revision++
	copy.UpdatedAt = now.UTC()
	if !r.EverAdmitted {
		copy.State = "PENDING_TEST"
		// 只看连通：压测平台对 stress 门类不返回 verdict，pressure_passed 恒为 false
		// （supply/resource.go 的 QuoteReadiness 也是同一口径）。这里若仍要求
		// PressurePassed，信号通过的报告永远升不到「待接入」，
		// 而 ProposeAdmission 又硬要求 state=PENDING_ACCESS，准入链会死锁。
		if report.Valid && report.ConnectivityPassed {
			copy.State = "PENDING_ACCESS"
		}
	}
	result.Outcome = "SELECTED"
	result.Changed = true
	return result, nil
}
