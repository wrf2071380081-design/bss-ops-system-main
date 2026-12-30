package supplypg

import (
	"context"
	"database/sql"
	"errors"

	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
)

// ClientRowID is stable across individual saves and attachment to a submission.
type SubmissionRowConfigInput struct {
	ID               int64
	ClientRowID      string
	StandardModelID  int64
	InterfaceModelID string
	BaseURL          string
	APIKey           string
	Coefficient      string
	ResourceType     string
	Region           string
	ParticipateTest  bool
	Protocols        []tpdomain.Protocol
}

// RowConfig returns a supplier's unattached row without reading the secret.
func (s *SubmissionStore) RowConfig(ctx context.Context, supplierID int64, key string) (SubmissionRowRecord, string, error) {
	var row SubmissionRowRecord
	var region string
	var protocols []byte
	err := s.db.QueryRowContext(ctx, `
 SELECT r.id,r.client_row_id::text,r.standard_model_id,m.name,COALESCE(m.official_id,''),r.supplier_model_name,
 COALESCE(r.test_base_url,''),COALESCE(r.test_api_key_enc,'')<>'',r.coefficient::text,COALESCE(r.resource_type,''),r.region,r.protocols
 FROM `+s.table("submission_row_with_config")+` r JOIN `+s.table("standard_model")+` m ON m.id=r.standard_model_id
 WHERE r.supplier_id=$1 AND r.client_row_id=$2::uuid AND r.submission_id IS NULL`, supplierID, key).
		Scan(&row.ID, &row.ClientRowID, &row.StandardModelID, &row.StandardModelName, &row.OfficialID, &row.SupplierModelName,
			&row.TestBaseURL, &row.APIKeyConfigured, &row.Coefficient, &row.ResourceType, &region, &protocols)
	if errors.Is(err, sql.ErrNoRows) {
		err = supply.ErrNotFound
	}
	if err == nil {
		row.Protocols, err = decodeTestConfigProtocols(protocols)
	}
	return row, region, err
}

func (s *SubmissionStore) RowConfigAPIKey(ctx context.Context, supplierID int64, clientRowID string) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `
SELECT r.test_api_key_enc FROM `+s.table("submission_row_with_config")+` r
WHERE r.supplier_id=$1 AND r.client_row_id=$2::uuid AND r.row_status<>'CANCELED'
AND COALESCE(r.test_api_key_enc,'')<>''
AND (r.submission_id IS NULL OR EXISTS (
 SELECT 1 FROM `+s.table("submission")+` h
 WHERE h.id=r.submission_id AND h.supplier_id=$1 AND h.kind='MODEL_NEW'
))`, supplierID, clientRowID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	return key, err
}

func (s *SubmissionStore) SaveRowConfig(ctx context.Context, supplierID, accountID int64, row SubmissionRowConfigInput) (int64, error) {
	return s.writeConfiguredRow(ctx, s.db, supplierID, accountID, 0, 0, row)
}

// Never let an individual PUT overwrite an attached row or move it to another submission.
// Changes to the request invalidate only this row's evidence. Prices and labels do not.
func (s *SubmissionStore) writeConfiguredRow(ctx context.Context, q rowQuerier, supplierID, accountID, submissionID int64, order int, row SubmissionRowConfigInput) (int64, error) {
	var protocols []byte
	if row.Protocols != nil {
		var err error
		protocols, err = encodeTestConfigProtocols(row.Protocols)
		if err != nil {
			return 0, err
		}
	}
	var id int64
	err := q.QueryRowContext(ctx, `
INSERT INTO `+s.table("submission_row_with_config")+` AS saved
 (supplier_id,client_row_id,standard_model_id,supplier_model_name,name,test_base_url,test_api_key_enc,
 coefficient,resource_type,region,updated_by,submission_id,sort_order,participate_test,protocols)
SELECT $1,$2::uuid,m.id,$4::text,left($4,64),$5,$6,$7::numeric,NULLIF($8,''),$9,NULLIF($10::bigint,0),NULLIF($11::bigint,0),$12,$13,COALESCE($15::jsonb,'[]'::jsonb)
FROM `+s.table("standard_model")+` m WHERE m.id=$3
ON CONFLICT (supplier_id,client_row_id) DO UPDATE SET
 submission_id=excluded.submission_id, sort_order=excluded.sort_order, participate_test=excluded.participate_test,
 standard_model_id=excluded.standard_model_id, supplier_model_name=excluded.supplier_model_name,
 name=excluded.name, test_base_url=excluded.test_base_url, test_api_key_enc=excluded.test_api_key_enc,
 coefficient=excluded.coefficient, resource_type=excluded.resource_type, region=excluded.region,
 protocols=CASE WHEN $15::jsonb IS NOT NULL OR saved.supplier_model_name <> excluded.supplier_model_name
                THEN excluded.protocols ELSE saved.protocols END,
 updated_by=excluded.updated_by,updated_at=now(),
 (test_job_id,stress_job_id,test_report_id,test_fingerprint,connectivity_fingerprint,stress_fingerprint,
  connectivity_status,connectivity_note)=(
 SELECT CASE WHEN same_target THEN saved.test_job_id END,
        CASE WHEN same_target THEN saved.stress_job_id END,
        CASE WHEN same_target THEN saved.test_report_id END,
        CASE WHEN same_target THEN saved.test_fingerprint END,
        CASE WHEN same_target THEN saved.connectivity_fingerprint END,
        CASE WHEN same_target THEN saved.stress_fingerprint END,
        CASE WHEN same_target THEN saved.connectivity_status
             WHEN saved.test_job_id IS NOT NULL OR saved.connectivity_status IN ('PASS','FAIL','STALE') THEN 'STALE' END,
        CASE WHEN same_target THEN saved.connectivity_note END
 FROM (SELECT (saved.standard_model_id,saved.supplier_model_name,saved.test_base_url,saved.test_api_key_enc,saved.region)
      IS NOT DISTINCT FROM (excluded.standard_model_id,excluded.supplier_model_name,excluded.test_base_url,excluded.test_api_key_enc,excluded.region)
      AND ($15::jsonb IS NULL OR saved.protocols=excluded.protocols) AS same_target) target)
WHERE saved.submission_id IS NULL OR (saved.submission_id=excluded.submission_id AND saved.id=$14)
RETURNING saved.id`, supplierID, row.ClientRowID, row.StandardModelID, row.InterfaceModelID, row.BaseURL, row.APIKey,
		row.Coefficient, row.ResourceType, row.Region, accountID, submissionID, order, row.ParticipateTest, row.ID, protocols).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, supply.ErrNotFound
	}
	return id, err
}

func (s *SubmissionStore) DeleteRowConfig(ctx context.Context, supplierID int64, clientRowID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM `+s.table("submission_row_with_config")+`
 WHERE supplier_id=$1 AND client_row_id=$2::uuid AND submission_id IS NULL`, supplierID, clientRowID)
	return err
}

func (s *SubmissionStore) DeleteAttachedRowConfig(ctx context.Context, supplierID, submissionID, rowID, expectedRevision int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	table := s.table("submission_row_with_config")
	var revision int64
	err = tx.QueryRowContext(ctx, `UPDATE `+s.table("submission")+` h
 SET revision=h.revision+1, updated_at=now()
 WHERE h.id=$1 AND h.supplier_id=$2 AND h.kind='MODEL_NEW' AND h.revision=$3 AND h.status=ANY($4)
 AND EXISTS(SELECT 1 FROM `+table+` r WHERE r.submission_id=h.id AND r.supplier_id=h.supplier_id AND r.id=$5)
 RETURNING h.revision`, submissionID, supplierID, expectedRevision, editableModelSubmissionStatuses, rowID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, supply.ErrRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	running, err := s.runningTestRows(ctx, tx, table, submissionID)
	if err != nil {
		return 0, err
	}
	if running > 0 {
		return 0, supply.ErrTestInProgress
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE submission_id=$1 AND supplier_id=$2 AND id=$3`, submissionID, supplierID, rowID); err != nil {
		return 0, err
	}
	return revision, tx.Commit()
}

// AttachConfiguredConnectivity verifies the request still belongs to the current row configuration.
// Lock the job before attaching it so a fast completion and the attachment cannot miss each other.
func (s *SubmissionStore) AttachConfiguredConnectivity(ctx context.Context, row *TestRow, jobID int64, fingerprint string) error {
	protocols, err := encodeTestConfigProtocols(row.EffectiveProtocols)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var lockedSubmission int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM `+s.table("submission")+`
WHERE id=$1 AND supplier_id=$2 AND kind='MODEL_NEW' AND status=ANY($3) FOR NO KEY UPDATE`,
		row.SubmissionID, row.SupplierID, editableModelSubmissionStatuses).Scan(&lockedSubmission); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return supply.ErrRevisionConflict
		}
		return err
	}
	var lockedJob int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM `+s.table("test_job")+` WHERE id=$1 FOR UPDATE`, jobID).Scan(&lockedJob); err != nil {
		return err
	}
	table := s.table("submission_row_with_config")
	res, err := tx.ExecContext(ctx, `
UPDATE `+table+`
SET test_job_id=$1, test_fingerprint=$2, connectivity_fingerprint=$2,
    connectivity_status=NULL, connectivity_note=NULL, test_report_id=NULL
WHERE id=$3 AND submission_id=$4 AND supplier_id=$5 AND standard_model_id=$6
 AND supplier_model_name=$7 AND test_base_url=$8 AND test_api_key_enc=$9 AND region=$10 AND protocols=$11::jsonb
 AND (test_job_id IS NULL OR test_job_id <= $1)`,
		jobID, fingerprint, row.RowID, row.SubmissionID, row.SupplierID, row.StandardModelID,
		row.SupplierModelName, row.TestBaseURL, row.SealedAPIKey, row.Region, protocols)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil {
		return err
	} else if count == 0 {
		return supply.ErrRevisionConflict
	}
	if err := writeConfiguredConnectivity(ctx, tx, table, s.table("test_job"), s.table("test_report"), jobID); err != nil {
		return err
	}
	return tx.Commit()
}

func writeConfiguredConnectivity(ctx context.Context, tx *sql.Tx, rows, jobs, reports string, jobID int64) error {
	_, err := tx.ExecContext(ctx, `
UPDATE `+rows+` r
SET connectivity_status=CASE WHEN j.status='SUCCEEDED' AND j.verdict IN ('pass','pass_with_warnings')
                             THEN 'PASS' ELSE 'FAIL' END,
    connectivity_note=CASE WHEN j.status='SUCCEEDED' AND j.verdict IN ('pass','pass_with_warnings')
                           THEN NULL ELSE COALESCE(NULLIF(j.verdict,''),j.status) END,
    test_report_id=(SELECT id FROM `+reports+` WHERE test_job_id=j.id ORDER BY id DESC LIMIT 1)
FROM `+jobs+` j
WHERE j.id=$1 AND r.test_job_id=j.id AND r.resource_id=j.resource_id AND r.connectivity_fingerprint=j.target_fingerprint
 AND j.status IN ('SUCCEEDED','FAILED','ABORTED','CANCELED')`, jobID)
	return err
}

// RestartModelSubmission copies form inputs into a new draft without carrying over workflow or test state.
func (s *SubmissionStore) RestartModelSubmission(ctx context.Context, supplierID, accountID, sourceID int64, region string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var reason string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(reason,'') FROM `+s.table("submission")+`
WHERE id=$1 AND supplier_id=$2 AND kind='MODEL_NEW' AND status IN ('REJECTED','WITHDRAWN')
FOR SHARE`, sourceID, supplierID).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, supply.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	id, err := s.insertDraftHeader(ctx, tx, supplierID, "MODEL_NEW", region, reason)
	if err != nil {
		return 0, err
	}
	table := s.table("submission_row_with_config")
	result, err := tx.ExecContext(ctx, `INSERT INTO `+table+`
(submission_id,supplier_id,client_row_id,standard_model_id,supplier_model_name,name,
 region,coefficient,resource_type,test_base_url,test_api_key_enc,protocols,participate_test,sort_order,updated_by)
SELECT $1,supplier_id,gen_random_uuid(),standard_model_id,supplier_model_name,left(supplier_model_name,64),
 $2,coefficient,resource_type,test_base_url,test_api_key_enc,protocols,participate_test,sort_order,NULLIF($3::bigint,0)
FROM `+table+` WHERE submission_id=$4 AND supplier_id=$5
ORDER BY sort_order,id`, id, region, accountID, sourceID, supplierID)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, supply.ErrNotFound
	}
	return id, tx.Commit()
}

// SaveConfiguredDraft atomically attaches previously saved rows and synchronizes
// the complete form. The header revision serializes edits and deletion of omitted rows.
func (s *SubmissionStore) SaveConfiguredDraft(ctx context.Context, supplierID, accountID, id, expected int64, region, reason string, rows []SubmissionRowConfigInput) (int64, error) {
	if len(rows) == 0 {
		return 0, supply.ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	table := s.table("submission_row_with_config")
	if id == 0 {
		id, err = s.insertDraftHeader(ctx, tx, supplierID, "MODEL_NEW", region, reason)
		if err != nil {
			return 0, err
		}
	} else {
		var oldRegion string
		err = tx.QueryRowContext(ctx, `SELECT region FROM `+s.table("submission")+` h
 WHERE id=$1 AND supplier_id=$2 AND kind='MODEL_NEW' AND revision=$3 AND status=ANY($4)
 FOR UPDATE`,
			id, supplierID, expected, editableModelSubmissionStatuses).Scan(&oldRegion)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, supply.ErrRevisionConflict
		}
		if err != nil {
			return 0, err
		}
		running, err := s.runningTestRows(ctx, tx, table, id)
		if err != nil {
			return 0, err
		}
		if running > 0 {
			return 0, supply.ErrTestInProgress
		}
		if _, err = tx.ExecContext(ctx, `UPDATE `+s.table("submission")+` SET reason=$2,region=$3,revision=revision+1,updated_at=now() WHERE id=$1`, id, reason, region); err != nil {
			return 0, err
		}
		if oldRegion != region {
			if err = writeSubmissionSnapshot(ctx, tx, s.table("submission"), s.table("supplier"), id, supplierID, region); err != nil {
				return 0, err
			}
		}
	}
	keep := make([]int64, 0, len(rows))
	savedIDs := make(map[int64]bool, len(rows))
	for i, row := range rows {
		row.Region = region
		if row.ID != 0 {
			var key, secret string
			err = tx.QueryRowContext(ctx, `SELECT client_row_id::text,COALESCE(test_api_key_enc,'') FROM `+table+`
       WHERE supplier_id=$1 AND submission_id=$2 AND id=$3 FOR UPDATE`, supplierID, id, row.ID).Scan(&key, &secret)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, supply.ErrNotFound
			}
			if err != nil {
				return 0, err
			}
			if row.ClientRowID != "" && key != row.ClientRowID {
				return 0, supply.ErrNotFound
			}
			row.ClientRowID = key
			if row.APIKey == "" {
				row.APIKey = secret
			}
		}
		if row.APIKey == "" || row.ClientRowID == "" {
			return 0, supply.ErrRevisionConflict
		}
		rowID, err := s.writeConfiguredRow(ctx, tx, supplierID, accountID, id, i, row)
		if err != nil {
			return 0, err
		}
		if savedIDs[rowID] {
			return 0, supply.ErrRevisionConflict
		}
		savedIDs[rowID] = true
		keep = append(keep, rowID)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE supplier_id=$1 AND submission_id=$2 AND NOT(id=ANY($3::bigint[]))`, supplierID, id, keep); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
