package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const captureCandidateSelect = `SELECT c.id::text,c.batch_id::text,c.vendor,c.native_id,c.model_name,b.source,
	c.status,c.sync_status,c.sync_message,c.version,b.created_at,c.reviewer,c.reviewed_at,c.profile
	FROM model_catalog.capture_candidates c JOIN model_catalog.capture_batches b ON b.id=c.batch_id`

func captureReadCandidate(scanner interface{ Scan(...any) error }) (captureCandidateRow, error) {
	var candidate captureCandidateRow
	var raw []byte
	err := scanner.Scan(&candidate.ID, &candidate.BatchID, &candidate.Vendor, &candidate.NativeID, &candidate.Name, &candidate.Source,
		&candidate.Status, &candidate.SyncStatus, &candidate.SyncMessage, &candidate.Version, &candidate.CreatedAt,
		&candidate.Reviewer, &candidate.ReviewedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return candidate, errCaptureNotFound
	}
	if err != nil {
		return candidate, err
	}
	return candidate, json.Unmarshal(raw, &candidate.Profile)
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
		"fields": fields, "baseline": baseline, "syncReady": captureSyncReady(row)}
	if detail {
		public["contextFields"] = publicCaptureFields(row.Profile.ContextFields, detail)
	}
	return public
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
		if field.Status == "approved" && field.CanAdopt {
			return true
		}
	}
	return false
}

func (s captureStore) queue(ctx context.Context, page, size int, status, source, batch, vendor string, canStart, canSync bool) (gin.H, error) {
	scope := ` WHERE c.status<>'observed' AND ($1='' OR b.source=$1) AND (nullif($2,'')::uuid IS NULL OR c.batch_id=nullif($2,'')::uuid
		OR (c.profile->'legacyBatchIDs') ? $2) AND ($3='' OR c.vendor=$3)`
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
		string_agg(j.vendor||' · '||coalesce(nullif(j.summary,''),case when j.status='QUEUED' then '排队中' else '抓取中' end),'；' ORDER BY j.vendor),
		jsonb_agg(jsonb_build_object('vendor',j.vendor,'status',j.status,'summary',j.summary) ORDER BY j.vendor)
		FROM model_catalog.capture_batches b JOIN model_catalog.capture_jobs j ON j.batch_id=b.id
		GROUP BY b.id ORDER BY b.created_at DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	running := false
	for rows.Next() {
		var id, source, state, summary string
		var createdAt time.Time
		var completedAt *time.Time
		var vendorRuns json.RawMessage
		if err = rows.Scan(&id, &source, &createdAt, &completedAt, &state, &summary, &vendorRuns); err != nil {
			rows.Close()
			return nil, err
		}
		batch := gin.H{"id": id, "source": source, "createdAt": createdAt, "status": state, "summary": summary, "vendorRuns": vendorRuns}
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
	return gin.H{"protocol": captureProtocol, "rows": list, "total": total, "page": page, "pendingCount": pendingCount,
		"running": running, "batches": batches, "vendors": vendors, "canStart": canStart && len(vendors) > 0, "canSync": canSync}, nil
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

func (s captureStore) decideOne(ctx context.Context, item catalogQueueItem, decision, reason, key string, actor int64, reviewer string) (captureResult, error) {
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
			if decision == "approve" && !f.CanAdopt {
				return captureResult{ID: item.ID, Message: "存在证据待补或无法采纳的字段"}, nil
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
		switch {
		case status == "rejected":
			outcome.Message = "已拒绝"
		case status == "synced":
			outcome.Message = "审核已完成，已入库字段保留"
		case status == "partial" && outcome.SyncVersion != "":
			outcome.Message = "已通过字段可先入库，其余字段继续待审核"
		case status == "approved" && outcome.SyncVersion != "":
			outcome.Message = "已通过 · 待同步"
		case syncStatus == "blocked":
			outcome.Message = syncMessage
		case syncStatus == "pending" && row.Profile.BssID == "":
			outcome.Message = "已保存审核结果，首次入库需确认原厂、官方 ID、名称和类型"
		default:
			outcome.Message = "已处理所选字段，其余仍待审核"
		}
		return outcome, captureSaveReceipt(ctx, tx, row.ID, actor, key, operation, outcome)
	})
}
