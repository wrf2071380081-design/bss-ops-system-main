package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const captureCandidateSelect = `SELECT c.id::text,c.batch_id::text,c.vendor,c.native_id,c.model_name,b.source,
	c.status,c.sync_status,c.sync_message,c.version,b.created_at,c.reviewer,c.reviewed_at,c.profile,
	coalesce(b.scope->>'kind'='prices',false)
	FROM model_catalog.capture_candidates c JOIN model_catalog.capture_batches b ON b.id=c.batch_id`

func captureReadCandidate(scanner interface{ Scan(...any) error }) (captureCandidateRow, error) {
	var candidate captureCandidateRow
	var raw []byte
	err := scanner.Scan(&candidate.ID, &candidate.BatchID, &candidate.Vendor, &candidate.NativeID, &candidate.Name, &candidate.Source,
		&candidate.Status, &candidate.SyncStatus, &candidate.SyncMessage, &candidate.Version, &candidate.CreatedAt,
		&candidate.Reviewer, &candidate.ReviewedAt, &raw, &candidate.PriceOnly)
	if errors.Is(err, sql.ErrNoRows) {
		return candidate, errCaptureNotFound
	}
	if err != nil {
		return candidate, err
	}
	if err = json.Unmarshal(raw, &candidate.Profile); err != nil {
		return candidate, err
	}
	if capturePending(candidate.Status) {
		for i := range candidate.Profile.Fields {
			captureAddConfirmation(&candidate.Profile.Fields[i])
		}
	}
	return candidate, nil
}

func (s captureStore) candidate(ctx context.Context, db captureSQL, id string, lock bool) (captureCandidateRow, error) {
	query := captureCandidateSelect + " WHERE c.id=$1"
	if lock {
		query += " FOR UPDATE OF c"
	}
	return captureReadCandidate(db.QueryRowContext(ctx, query, id))
}

func publicCaptureFields(fields []captureField, detail bool) []captureField {
	result := make([]captureField, 0, len(fields))
	for _, f := range fields {
		f.Raw = nil
		if !detail {
			f.Current = nil
			f.Candidate.Quote = ""
			f.Candidate.Scope = ""
			f.Candidate.SourceURL = ""
			f.Editor = nil
		}
		result = append(result, f)
	}
	return result
}

func (s captureStore) present(row captureCandidateRow, detail bool) gin.H {
	baseline := "new"
	if row.Profile.BssID != "" {
		baseline = "snapshot"
	}
	summary := "本轮未发现需要审核的字段"
	if len(row.Profile.Fields) > 0 {
		count := 0
		for _, f := range row.Profile.Fields {
			if f.Status == "pending" {
				count++
			}
		}
		summary = "待核对 " + strconv.Itoa(count) + " 项"
		if count == 0 {
			summary = "已处理 " + strconv.Itoa(len(row.Profile.Fields)) + " 项"
		}
	}
	fields := publicCaptureFields(row.Profile.Fields, detail)
	if row.Status == "synced" { // Historical completed rows stored approved fields without marking them as synced.
		for i := range fields {
			if fields[i].Status == "approved" {
				fields[i].Status = "synced"
			}
		}
	}
	public := gin.H{"id": row.ID, "version": strconv.FormatInt(row.Version, 10), "modelName": row.Name, "officialId": row.NativeID,
		"vendor": row.Vendor, "createdAt": row.CreatedAt, "source": row.Source, "batchId": row.BatchID,
		"summary": summary, "pending": capturePending(row.Status), "status": row.Status, "syncStatus": row.SyncStatus,
		"syncMessage": row.SyncMessage, "reviewer": row.Reviewer, "reviewedAt": row.ReviewedAt,
		"fields": fields, "baseline": baseline, "syncReady": captureSyncReady(row), "priceOnly": row.PriceOnly}
	if detail {
		public["contextFields"] = publicCaptureFields(row.Profile.ContextFields, detail)
	}
	return public
}

// A scoped capture can retain a BssID even when the requested model differed.
// Recheck the explicit alias or unique vendor/official-ID match before disclosure.
func (s captureStore) reviewInternalInfo(ctx context.Context, row captureCandidateRow, checkedAt string, canViewBasis bool) gin.H {
	if strings.TrimSpace(row.NativeID) == "" {
		return nil
	}
	var matched bool
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(i.standard_model_id=$3, (
			SELECT count(*)=1 AND min(m.id)=$3 FROM public.standard_model m
			WHERE m.official_id=$2 AND EXISTS (
				SELECT 1 FROM unnest(v.companies || ARRAY[v.id,v.label]) company
				WHERE lower(company)=lower(m.company)
			)
		),false)
		FROM model_catalog.capture_batches b
		JOIN model_catalog.capture_vendors v ON v.id=$1
		LEFT JOIN model_catalog.capture_identities i ON i.vendor=v.id AND i.native_id=$2
		WHERE b.id=$4 AND (b.scope->>'kind'<>'model' OR b.scope->>'modelId'=$3::bigint::text)`,
		row.Vendor, row.NativeID, row.Profile.BssID, row.BatchID).Scan(&matched)
	if err != nil || !matched {
		return nil
	}
	info := gin.H{"standardModelId": row.Profile.BssID}
	if checkedAt != "" {
		info["checkedAt"] = checkedAt
	}
	if canViewBasis {
		// Only return metadata. Basis sources can include private contract numbers.
		var version, items int
		var currency string
		err = s.db.QueryRowContext(ctx, `SELECT version_no,currency,jsonb_array_length(items)
			FROM public.model_commercial_basis WHERE standard_model_id=$1 AND superseded_at IS NULL`,
			row.Profile.BssID).Scan(&version, &currency, &items)
		if err == nil && items > 0 {
			info["pricingBasis"] = fmt.Sprintf("第 %d 版 · %s · %d 项", version, currency, items)
		}
	}
	return info
}

func capturePending(status string) bool { return status == "pending" || status == "partial" }

func captureReviewState(fields []captureField) (status, sync string) {
	status, sync = "rejected", "none"
	remaining := false
	for _, field := range fields {
		switch field.Status {
		case "pending":
			remaining = true
		case "approved":
			status, sync = "approved", "pending"
		case "synced":
			if sync == "none" {
				status, sync = "synced", "synced"
			}
		}
	}
	if remaining {
		status = "partial"
	}
	return status, sync
}

func captureSyncReady(row captureCandidateRow) bool {
	if (row.Status != "approved" && row.Status != "partial") || (row.SyncStatus != "pending" && row.SyncStatus != "failed") {
		return false
	}
	if row.Profile.BssID == "" {
		_, err := capturePublicationData(nil, row.Profile.Fields)
		return err == nil
	}
	for _, field := range row.Profile.Fields {
		if field.Status == "approved" && captureFieldCanPublish(field) {
			return true
		}
	}
	return false
}

func captureIdentitySyncReady(row captureCandidateRow) bool {
	if row.Profile.BssID != "" {
		return false
	}
	row.Profile.Fields = captureRegistrationFields(row.Profile.Fields)
	return captureSyncReady(row)
}

func (s captureStore) queue(ctx context.Context, page, size int, status, source, batch, vendor string, canStart, canSync bool) (gin.H, error) {
	scope := ` WHERE c.status<>'observed' AND ($3='' OR c.vendor=$3) AND (
		(($1='' OR b.source=$1) AND (nullif($2,'')::uuid IS NULL OR c.batch_id=nullif($2,'')::uuid OR (c.profile->'legacyBatchIDs') ? $2))
		OR (($1<>'' OR $2<>'') AND c.id IN (
			SELECT (linked.profile->>'reviewOf')::uuid FROM model_catalog.capture_candidates linked
			JOIN model_catalog.capture_batches lb ON lb.id=linked.batch_id
			WHERE linked.status='observed' AND linked.profile ? 'reviewOf' AND ($1='' OR lb.source=$1)
			AND (nullif($2,'')::uuid IS NULL OR linked.batch_id=nullif($2,'')::uuid)
		)))`
	filter := scope + " AND (NOT $4 OR c.status IN ('pending','partial'))"
	args := []any{source, batch, vendor, status == "pending"}
	rows, err := s.db.QueryContext(ctx, captureCandidateSelect+filter+" ORDER BY b.created_at DESC,c.vendor,c.model_name,c.id LIMIT $5 OFFSET $6",
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, err
	}
	list := []gin.H{}
	for rows.Next() {
		row, err := captureReadCandidate(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, s.present(row, false))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var total, pendingCount int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE NOT $4 OR c.status IN ('pending','partial')),
		count(*) FILTER (WHERE c.status IN ('pending','partial'))
		FROM model_catalog.capture_candidates c JOIN model_catalog.capture_batches b ON b.id=c.batch_id`+scope, args...).Scan(&total, &pendingCount)
	if err != nil {
		return nil, err
	}
	batches := []gin.H{}
	rows, err = s.db.QueryContext(ctx, `SELECT b.id::text,b.source,b.created_at,
		CASE WHEN NOT bool_or(j.status IN ('QUEUED','RUNNING')) THEN max(j.finished_at) END,
		CASE WHEN bool_or(j.status IN ('QUEUED','RUNNING')) THEN 'running'
			WHEN bool_and(j.status='FAILED') THEN 'failed'
			WHEN bool_or(j.status IN ('FAILED','PARTIAL')) THEN 'partial' ELSE 'completed' END,
		string_agg(coalesce(v.label,j.vendor)||' · '||coalesce(nullif(j.summary,''),case when j.status='QUEUED' then '排队中' else '抓取中' end),'；' ORDER BY j.vendor),
		jsonb_agg(jsonb_build_object('vendor',j.vendor,'status',j.status,'summary',j.summary,'label',coalesce(v.label,j.vendor),
			'autoRetried',j.snapshot->'_firstFailure' IS NOT NULL,
			'progress',j.snapshot->'progress','enriching',j.status='RUNNING' AND j.summary LIKE '补采中 · %',
			'canEnable',$1::boolean AND (v.enabled IS FALSE) AND b.scope->>'kind'='trial' AND j.status IN ('SUCCEEDED','PARTIAL')
				AND coalesce(j.snapshot#>'{sourceProfile,sources}' @> '[{"identityEvidence":true}]'::jsonb,false))
				|| CASE WHEN b.scope->>'kind'='trial' AND j.snapshot ? 'sourceProfile'
					THEN jsonb_build_object('sourceProfile',CASE WHEN v.enabled AND v.onboarding ? 'sources'
						THEN jsonb_build_object('confirmed',true,'sources',v.onboarding->'sources','priceRegion',v.onboarding->'priceRegion')
						ELSE j.snapshot->'sourceProfile' END) ELSE '{}'::jsonb END
				|| CASE WHEN b.scope ? '_inventoryPreview' THEN jsonb_build_object('coverage',j.snapshot->'_coverage')
					ELSE '{}'::jsonb END ORDER BY j.vendor),
		b.scope->'_inventoryPreview'
		FROM model_catalog.capture_batches b JOIN model_catalog.capture_jobs j ON j.batch_id=b.id
		LEFT JOIN model_catalog.capture_vendors v ON v.id=j.vendor
		GROUP BY b.id ORDER BY b.created_at DESC LIMIT 50`, canStart)
	if err != nil {
		return nil, err
	}
	running := false
	for rows.Next() {
		var id, source, state, summary string
		var createdAt time.Time
		var completedAt *time.Time
		var vendorRuns json.RawMessage
		var preview []byte
		if err = rows.Scan(&id, &source, &createdAt, &completedAt, &state, &summary, &vendorRuns, &preview); err != nil {
			rows.Close()
			return nil, err
		}
		batch := gin.H{"id": id, "source": source, "createdAt": createdAt, "status": state, "summary": summary, "vendorRuns": vendorRuns}
		if len(preview) > 0 {
			var runs []struct{ Coverage captureCoverage }
			if err = json.Unmarshal(vendorRuns, &runs); err != nil {
				rows.Close()
				return nil, err
			}
			var total captureCoverage
			for _, run := range runs {
				total.Target += run.Coverage.Target
				total.Succeeded += run.Coverage.Succeeded
				total.Unmatched += run.Coverage.Unmatched
				total.Failed += run.Coverage.Failed
			}
			batch["inventoryPreview"], batch["coverage"] = json.RawMessage(preview), total
		}
		if completedAt != nil {
			batch["completedAt"] = completedAt
		}
		batches = append(batches, batch)
		running = running || state == "running"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var errRun error
	if !running {
		errRun = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM model_catalog.capture_jobs WHERE status IN ('QUEUED','RUNNING'))").Scan(&running)
	}
	if errRun != nil {
		return nil, errRun
	}
	vendors, err := captureVendors(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := gin.H{"protocol": captureProtocol, "rows": list, "total": total, "page": page, "pendingCount": pendingCount,
		"running": running, "batches": batches, "vendors": vendors, "canStart": canStart, "canSync": canSync}
	if canStart {
		// Optional live preview must not block access to historical reviews.
		hints, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if plan, err := captureInventory(hints, s.db); err == nil {
			out["inventoryPreview"] = plan.preview
		}
	}
	return out, nil
}

func capturePrior(ctx context.Context, db captureSQL, id string, actor int64, key, operation string) (*captureResult, error) {
	var raw []byte
	var same bool
	err := db.QueryRowContext(ctx, `SELECT operation=$4::jsonb,result FROM model_catalog.capture_receipts
		WHERE candidate_id=$1 AND actor=$2 AND request_id=$3`, id, actor, key, operation).Scan(&same, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !same {
		return nil, errCaptureStale
	}
	var result captureResult
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func captureSaveReceipt(ctx context.Context, db captureSQL, id string, actor int64, key, operation string, result captureResult) error {
	_, err := db.ExecContext(ctx, `INSERT INTO model_catalog.capture_receipts(candidate_id,actor,request_id,operation,result)
		VALUES($1,$2,$3,$4,$5)`, id, actor, key, operation, captureJSON(result))
	return err
}

func (s captureStore) decideOne(ctx context.Context, item captureDecisionItem, decision, reason, key string, actor int64, reviewer string) (captureResult, error) {
	fail := captureResult{ID: item.ID}
	return captureTransaction(ctx, s.db, func(tx *sql.Tx) (captureResult, error) {
		row, err := s.candidate(ctx, tx, item.ID, true)
		if err != nil {
			return fail, err
		}
		operation := captureJSON(gin.H{"decision": decision, "reason": reason, "item": item})
		if prior, err := capturePrior(ctx, tx, item.ID, actor, key, operation); err != nil {
			return fail, err
		} else if prior != nil {
			return *prior, nil
		}
		if strconv.FormatInt(row.Version, 10) != item.Version || !capturePending(row.Status) {
			return fail, errCaptureStale
		}
		picks := map[string]*captureField{}
		for i := range row.Profile.Fields {
			field := &row.Profile.Fields[i]
			if field.Status == "pending" {
				picks[field.ID] = field
			}
		}
		for _, id := range item.FieldIDs {
			f := picks[id]
			if f == nil {
				return fail, errCaptureStale
			}
			if decision == "approve" {
				if message := captureApprovalMessage(*f, slices.Contains(item.AcknowledgedFieldIDs, id)); message != "" {
					return captureResult{ID: item.ID, Message: message}, nil
				}
			}
		}
		for _, edit := range item.Edits {
			field := picks[edit.FieldID]
			if field == nil || editCaptureField(*field, edit.Value) != nil {
				return captureResult{ID: item.ID, Message: "修订值不符合该字段格式"}, nil
			}
			field.Correction = edit.Value
		}
		outcome := captureResult{ID: item.ID, OK: true}
		if decision == "recollect" {
			scope := captureScope{Kind: "vendors", Vendors: []string{row.Vendor}}
			if row.Profile.BssID != "" {
				scope = captureScope{Kind: "model", ModelID: row.Profile.BssID}
			}
			id, err := s.start(ctx, tx, captureStart{Kind: "start", Action: "standard-model-update", Protocol: captureProtocol,
				RequestID: uuid.NewString(), Scope: scope}, actor)
			if err != nil {
				return fail, err
			}
			outcome.TaskID = id
			outcome.Message = "重新抓取已受理"
			return outcome, captureSaveReceipt(ctx, tx, row.ID, actor, key, operation, outcome)
		}
		now := time.Now().UTC()
		for _, id := range item.FieldIDs {
			field := picks[id]
			if decision == "approve" {
				field.Status = "approved"
				field.WarningConfirmed = field.RequiresConfirmation
			} else {
				field.Status = "rejected"
			}
			field.Reviewer = reviewer
			field.ReviewedAt = &now
			field.Note = reason
		}
		status, syncStatus := captureReviewState(row.Profile.Fields)
		syncMessage := ""
		if syncStatus == "pending" && (row.SyncStatus == "blocked" || row.SyncStatus == "failed") {
			syncStatus, syncMessage = row.SyncStatus, row.SyncMessage
		}
		_, err = tx.ExecContext(ctx, `UPDATE model_catalog.capture_candidates SET profile=$2,version=version+1,status=$3,
			sync_status=$4,reviewer=$5,reviewed_at=$6,sync_message=$7 WHERE id=$1`, row.ID, captureJSON(row.Profile), status, syncStatus, reviewer, now, syncMessage)
		if err != nil {
			return fail, err
		}
		row.Status, row.SyncStatus = status, syncStatus
		if captureSyncReady(row) {
			outcome.SyncVersion = strconv.FormatInt(row.Version+1, 10)
		}
		if captureIdentitySyncReady(row) {
			outcome.IdentitySyncVersion = strconv.FormatInt(row.Version+1, 10)
		}
		switch {
		case status == "rejected":
			outcome.Message = "已拒绝"
		case status == "synced":
			outcome.Message = "审核已完成，已入库字段保留"
		case status == "partial" && outcome.SyncVersion != "":
			outcome.Message = "已通过字段可先入库，其余字段继续待审核"
		case status == "approved" && outcome.SyncVersion != "":
			outcome.Message = "已通过 · 待同步"
		case outcome.IdentitySyncVersion != "":
			outcome.Message = "建档信息已通过，可先建档，其余资料可后续处理"
		case syncStatus == "blocked":
			outcome.Message = syncMessage
		case syncStatus == "pending" && row.Profile.BssID == "":
			outcome.Message = "已保存审核结果，首次入库需确认原厂、官方 ID 和名称"
		default:
			outcome.Message = "已处理所选字段，其余仍待审核"
		}
		return outcome, captureSaveReceipt(ctx, tx, row.ID, actor, key, operation, outcome)
	})
}
