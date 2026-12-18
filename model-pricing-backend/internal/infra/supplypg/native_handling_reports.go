package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"model_bss/internal/domain/supply"
	"strconv"
	"strings"
	"time"
)

// NativePair pins two distinct B reports from the exact task slots on one
// approved submission row. It never merges arbitrary latest resource reports.
type NativePair struct {
	Contract       string `json:"contract"`
	ResourceID     string `json:"resource_id"`
	SourceRevision uint64 `json:"source_revision,string"`
	TargetVersion  uint64 `json:"target_version,string"`
	Fingerprint    string `json:"fingerprint"`
	BaselineJob    string `json:"baseline_job"`
	BaselineReport string `json:"baseline_report"`
	StressJob      string `json:"stress_job"`
	StressReport   string `json:"stress_report"`
	ReportID       string `json:"report_id"`
}

func (n *NativeHandling) pair(ctx context.Context, tx *sql.Tx, r *supply.Resource) (NativePair, bool, error) {
	var p NativePair
	a, row, _, err := n.approval(ctx, tx, r.OriginRowID)
	if err != nil {
		return p, false, err
	}
	if a.SourceRevision != r.OriginRowVersion || row.ResourceID != r.ID || row.ModelID != r.StandardModelID || row.Model != r.SupplierModelID || a.SupplierID != r.SupplierID || a.Region != r.Region || row.Fingerprint == "" {
		return p, false, supply.ErrRevisionConflict
	}
	p = NativePair{Contract: "supply.native_report_pair", ResourceID: r.ID, SourceRevision: r.OriginRowVersion, TargetVersion: r.TargetVersion, Fingerprint: row.Fingerprint}
	var currentFP, baselineFP, stressFP, bstatus, sstatus string
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sr.test_fingerprint,''),b.id::text,bp.id::text,st.id::text,sp.id::text,coalesce(b.target_fingerprint,''),coalesce(st.target_fingerprint,''),b.status,st.status
 FROM `+n.State.table("submission_row_with_config")+` sr
 JOIN `+n.State.table("test_job")+` b ON b.id=sr.test_job_id AND b.resource_id=$2 AND b.category IN ('baseline','comprehensive','protocolprobe')
 JOIN `+n.State.table("test_job")+` st ON st.id=sr.stress_job_id AND st.resource_id=$2 AND st.category='stress'
 JOIN LATERAL (SELECT id FROM `+n.State.table("test_report")+` WHERE test_job_id=b.id AND resource_id=$2 ORDER BY id DESC LIMIT 1) bp ON TRUE
 JOIN LATERAL (SELECT id FROM `+n.State.table("test_report")+` WHERE test_job_id=st.id AND resource_id=$2 ORDER BY id DESC LIMIT 1) sp ON TRUE
 WHERE sr.id=$1 AND sr.resource_id=$2`, row.ID, r.ID).Scan(&currentFP, &p.BaselineJob, &p.BaselineReport, &p.StressJob, &p.StressReport, &baselineFP, &stressFP, &bstatus, &sstatus)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, supply.ErrTestEvidenceRequired
	}
	if err != nil {
		return p, false, err
	}
	bi, _ := strconv.ParseUint(p.BaselineReport, 10, 64)
	si, _ := strconv.ParseUint(p.StressReport, 10, 64)
	p.ReportID = p.BaselineReport
	if si > bi {
		p.ReportID = p.StressReport
	}
	valid := currentFP == p.Fingerprint && baselineFP == p.Fingerprint && stressFP == p.Fingerprint && bstatus == "SUCCEEDED" && sstatus == "SUCCEEDED"
	return p, valid, nil
}
func pairReference(r *supply.Resource, p NativePair, valid bool) *ReportEvidenceRef {
	seq, _ := strconv.ParseUint(p.ReportID, 10, 64)
	job := p.BaselineJob
	if p.ReportID == p.StressReport {
		job = p.StressJob
	}
	return &ReportEvidenceRef{ReportID: p.ReportID, JobID: job, ResourceID: r.ID, SupplierID: r.SupplierID, StandardModelID: r.StandardModelID, Region: r.Region, OriginRowID: r.OriginRowID, OriginRowVersion: r.OriginRowVersion, TargetVersion: r.TargetVersion, Sequence: seq, Valid: valid, BaselineReportID: p.BaselineReport, StressReportID: p.StressReport, TargetFingerprint: p.Fingerprint}
}

// SelectedReport returns the persisted exact pair, invalidating it immediately
// when B replaces a designated job/target. It remains readable after completion.
func (n *NativeHandling) SelectedReport(ctx context.Context, tx *sql.Tx, r *supply.Resource) (*ReportEvidenceRef, error) {
	p, found, err := n.selectedPair(ctx, tx, r)
	if err != nil || !found {
		return nil, err
	}
	valid, err := n.State.SelectedReportValid(ctx, tx, r)
	if err != nil {
		return nil, err
	}
	current, currentValid, currentErr := n.pair(ctx, tx, r)
	if currentErr != nil && !errors.Is(currentErr, supply.ErrForbidden) && !errors.Is(currentErr, supply.ErrRevisionConflict) && !errors.Is(currentErr, supply.ErrTestEvidenceRequired) {
		return nil, currentErr
	}
	return pairReference(r, p, valid && currentErr == nil && current == p && currentValid), nil
}

func (n *NativeHandling) selectedPair(ctx context.Context, tx *sql.Tx, r *supply.Resource) (NativePair, bool, error) {
	var p NativePair
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT "after" FROM `+n.State.table("operation_log")+` WHERE entity_type='resource' AND entity_id=$1 AND action='SELECT_REPORT_PAIR' AND "after"->>'report_id'=$2 ORDER BY id DESC LIMIT 1`, r.ID, r.LatestReportID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if json.Unmarshal(raw, &p) != nil || p.Contract != "supply.native_report_pair" || p.ResourceID != r.ID {
		return p, false, supply.ErrReadContract
	}
	return p, true, nil
}

// RefreshEvidence is a real handling action. SQL row locks and the authenticated
// actor precede server-side pair selection; no report/boolean is accepted from HTTP.
func (n *NativeHandling) RefreshEvidence(ctx context.Context, meta supply.WriteMeta, id string, expected uint64) (*supply.Resource, error) {
	tx, err := GORMModelTxFromContext(ctx)
	if err != nil {
		return nil, err
	}
	r, _, err := lockResourceUnderSupplier(ctx, tx, n.State, id)
	if err != nil {
		return nil, err
	}
	if r.Revision != expected {
		return nil, supply.ErrRevisionConflict
	}
	// 严格口径：必须是该单 CONFIG 节点的办理人，且节点仍在办。
	// 但「先完成技术办理、再补测」是真实操作顺序（admit 会把 CONFIG 置 COMPLETED），
	// 所以给一个**合规出口**（任务 21 §2.3）：资源已接入、且尚无有效证据时，
	// 允许持 M1:E 的超管补挂一次；每次都会写审计（谁/何时/为什么），证据内容仍由服务端配对决定。
	postAdmission := false
	proof, proofErr := n.Proof(ctx, tx, r)
	if proofErr != nil || proof.AssigneeID != meta.ActorID {
		allowed := meta.CanMaintain && r.EverAdmitted && strings.TrimSpace(r.LatestReportID) == "" &&
			(proofErr == nil || errors.Is(proofErr, supply.ErrForbidden))
		if !allowed {
			if proofErr != nil && !errors.Is(proofErr, supply.ErrForbidden) {
				return nil, proofErr
			}
			return nil, supply.ErrForbidden
		}
		postAdmission = true
	}
	action := "ATTACH_TEST_EVIDENCE"
	if postAdmission {
		action = "ATTACH_TEST_EVIDENCE_POST_ADMISSION"
	}
	p, valid, err := n.pair(ctx, tx, r)
	if err != nil {
		return nil, err
	}
	ref := pairReference(r, p, valid)
	report, err := ReadSelectedReport(ctx, tx, n.State.schema, *ref)
	if err != nil {
		return nil, err
	}
	return n.savePair(ctx, tx, meta, r, p, report, action)
}

// syncAvailableEvidence is used after an internal test completes or by the authorized
// admission stage. The caller holds the supplier and resource locks.
func (n *NativeHandling) syncAvailableEvidence(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, r *supply.Resource, completedJob string) (*supply.Resource, error) {
	if r.FormalConfigID == "" {
		return r, nil
	}
	p, valid, err := n.pair(ctx, tx, r)
	if errors.Is(err, supply.ErrTestEvidenceRequired) || errors.Is(err, supply.ErrForbidden) || errors.Is(err, supply.ErrRevisionConflict) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if !valid || (completedJob != "" && completedJob != p.BaselineJob && completedJob != p.StressJob) {
		return r, nil
	}
	ref := pairReference(r, p, valid)
	if ref.Sequence < r.LatestReportSequence {
		return r, nil
	}
	var internalPass bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+n.State.table("test_report")+`
WHERE id=$1 AND resource_id=$2 AND source='INTERNAL' AND connection_passed IS TRUE)`, p.BaselineReport, r.ID).Scan(&internalPass); err != nil {
		return nil, err
	}
	if !internalPass {
		return r, nil
	}
	if p.ReportID == r.LatestReportID {
		selected, found, err := n.selectedPair(ctx, tx, r)
		if err != nil {
			return nil, err
		}
		if found && selected == p {
			return r, nil
		}
	}
	report, err := ReadSelectedReport(ctx, tx, n.State.schema, *ref)
	if err != nil {
		return nil, err
	}
	if !report.Valid || !report.ConnectivityPassed {
		return r, nil
	}
	action := "ATTACH_TEST_EVIDENCE"
	if r.EverAdmitted {
		action = "ATTACH_TEST_EVIDENCE_POST_ADMISSION"
	}
	return n.savePair(ctx, tx, meta, r, p, report, action)
}

func (n *NativeHandling) savePair(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, r *supply.Resource, p NativePair, report *supply.ResourceReportSummary, action string) (*supply.Resource, error) {
	change, err := supply.ProposeTestEvidence(r, report, time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return nil, err
	}
	if change.Outcome == "IGNORED_OLDER" || change.Outcome == "IGNORED_STALE_TARGET" {
		return nil, supply.ErrRevisionConflict
	}
	raw, _ := json.Marshal(p)
	if err := n.State.log(ctx, tx, ResourceStateLog{EntityType: "resource", EntityID: r.ID, Action: "SELECT_REPORT_PAIR", ActorID: meta.ActorID, Reason: meta.Reason, RequestID: meta.RequestID, After: raw, OccurredAt: time.Now().UTC()}); err != nil {
		return nil, err
	}
	write := resourceWriteContext{TestEvidence: &resourceTestEvidenceData{ReportID: report.ID, Sequence: report.Sequence, OriginRowVersion: report.OriginRowVersion, TargetVersion: report.TargetVersion, Outcome: change.Outcome, Valid: report.Valid}}
	if change.Changed {
		return n.State.updateWithContext(ctx, tx, change.Resource, r.Revision, meta, action, write)
	}
	if err := n.State.appendUnchangedContext(ctx, tx, r, meta, "TEST_NOOP", time.Now().UTC(), write); err != nil {
		return nil, err
	}
	return r, nil
}

func readNativeReportPair(ctx context.Context, tx *sql.Tx, schema string, ref ReportEvidenceRef) (*supply.ResourceReportSummary, error) {
	if !modelIdentity(ref.BaselineReportID) || !modelIdentity(ref.StressReportID) || ref.TargetFingerprint == "" {
		return nil, supply.ErrReadContract
	}
	table := func(s string) string { return `"` + schema + `"."` + s + `"` }
	var baselineJob, stressJob, bfp, sfp, bstatus, sstatus string
	var bp, sp sql.NullBool
	var ms, rps, tps sql.NullString
	var cache ReportCacheRow
	// 2026-12-07：把「平台只上报比率、没有 token 明细」的两列一起读进来。
	// 之前只读 hit/input tokens，压测报告里写了 44% 命中率也会被投影成「未提供」。
	err := tx.QueryRowContext(ctx, `SELECT b.test_job_id::text,s.test_job_id::text,coalesce(bj.target_fingerprint,''),coalesce(sj.target_fingerprint,''),bj.status,sj.status,b.connection_passed,s.stress_passed,b.connection_ms::text,s.rps::text,s.tps::text,s.cache_hit_tokens,s.cache_input_tokens,s.cache_hit_ratio::text,coalesce(s.cache_ratio_available,false),s.scene
 FROM `+table("test_report")+` b JOIN `+table("test_job")+` bj ON bj.id=b.test_job_id AND bj.category IN ('baseline','comprehensive','protocolprobe') AND bj.resource_id=$3
 JOIN `+table("test_report")+` s ON s.id=$2 AND s.resource_id=$3 JOIN `+table("test_job")+` sj ON sj.id=s.test_job_id AND sj.category='stress' AND sj.resource_id=$3
 JOIN `+table("resource")+` r ON r.id=$3 AND r.supplier_id=$4 AND r.standard_model_id=$5 AND r.region=$6
 WHERE b.id=$1 AND b.resource_id=$3`, ref.BaselineReportID, ref.StressReportID, ref.ResourceID, ref.SupplierID, ref.StandardModelID, ref.Region).Scan(&baselineJob, &stressJob, &bfp, &sfp, &bstatus, &sstatus, &bp, &sp, &ms, &rps, &tps, &cache.CacheHitTokens, &cache.CacheInputTokens, &cache.CacheHitRatio, &cache.CacheRatioReady, &cache.Scene)
	if err != nil {
		return nil, err
	}
	anchor, job := ref.BaselineReportID, baselineJob
	bi, _ := strconv.ParseUint(ref.BaselineReportID, 10, 64)
	si, _ := strconv.ParseUint(ref.StressReportID, 10, 64)
	if si > bi {
		anchor, job = ref.StressReportID, stressJob
	}
	if ref.ReportID != anchor || ref.JobID != job {
		return nil, supply.ErrReadContract
	}
	str := func(v sql.NullString) *string {
		if !v.Valid {
			return nil
		}
		s := v.String
		return &s
	}
	return &supply.ResourceReportSummary{ID: ref.ReportID, ResourceID: ref.ResourceID, SupplierID: ref.SupplierID, StandardModelID: ref.StandardModelID, Region: ref.Region, OriginRowID: ref.OriginRowID, OriginRowVersion: ref.OriginRowVersion, TargetVersion: ref.TargetVersion, Sequence: ref.Sequence, ConnectivityPassed: bp.Valid && bp.Bool, PressurePassed: sp.Valid && sp.Bool, Valid: ref.Valid && bp.Valid && sp.Valid && bfp == ref.TargetFingerprint && sfp == ref.TargetFingerprint && bstatus == "SUCCEEDED" && sstatus == "SUCCEEDED", Metrics: supply.ResourceReportMetrics{ConnectionMS: str(ms), RPS: str(rps), TPS: str(tps)}, Cache: cache.DomainCache()}, nil
}
