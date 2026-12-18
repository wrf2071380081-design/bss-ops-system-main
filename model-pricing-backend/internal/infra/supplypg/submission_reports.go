package supplypg

import (
	"context"
	"database/sql"
	"time"

	"model_bss/internal/domain/supply"
)

type SubmissionReport struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Size         int64     `json:"size"`
	Uploader     string    `json:"uploader"`
	UploadedAt   time.Time `json:"uploaded_at"`
	SubmissionID int64     `json:"submission_id,string"`
	RowID        int64     `json:"row_id,string"`
	Revision     int64     `json:"revision,string"`
	ObjectKey    string    `json:"-"`
}

// SubmitWithReports publishes the submission and its immutable attachment references together.
func (s *SubmissionStore) SubmitWithReports(ctx context.Context, supplierID, submissionID, expected int64, from []string, to, uploader string, accountID int64, reports []SubmissionReport, upload func() error) (int64, error) {
	beforeCommit := func(tx *sql.Tx, revision int64) error {
		for _, report := range reports {
			result, err := tx.ExecContext(ctx, `
INSERT INTO `+s.table("supplier_submission_report")+`
(id, submission_id, row_id, supplier_id, submitted_revision, object_key, file_name, size_bytes, uploaded_by, uploader_name, uploaded_at)
SELECT $1,h.id,r.id,h.supplier_id,$2,$3,$4,$5,$6,$7,h.submitted_at
FROM `+s.table("submission")+` h JOIN `+s.table("submission_row_with_config")+` r
ON r.submission_id=h.id AND r.supplier_id=h.supplier_id
WHERE h.id=$8 AND h.supplier_id=$9 AND h.kind='MODEL_NEW' AND r.id=$10 AND r.row_status<>'CANCELED'`,
				report.ID, revision, report.ObjectKey, report.Name, report.Size, accountID, uploader, submissionID, supplierID, report.RowID)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return supply.ErrRevisionConflict
			}
		}
		return upload()
	}
	return s.transition(ctx, supplierID, submissionID, expected, from, to, true, uploader, accountID, beforeCommit)
}

func (s *SubmissionStore) SubmissionReportCommitted(ctx context.Context, reportID string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+s.table("supplier_submission_report")+" WHERE id=$1)", reportID).Scan(&exists)
	return exists, err
}

// SubmissionReports scopes query and file lookup identically. The resource route
// follows the model-new source row and the submission version powering the resource.
func (s *SubmissionStore) SubmissionReports(ctx context.Context, supplierID, submissionID, rowID, resourceID int64, fileID string) ([]SubmissionReport, error) {
	q := `SELECT a.id::text,a.file_name,a.size_bytes,a.uploader_name,a.uploaded_at,
 a.submission_id,a.row_id,a.submitted_revision,a.object_key
 FROM ` + s.table("supplier_submission_report") + ` a`
	var args []any
	if resourceID != 0 {
		q += ` JOIN ` + s.table("submission_row_with_config") + ` r ON (r.id,r.submission_id,r.supplier_id)=(a.row_id,a.submission_id,a.supplier_id)
 JOIN ` + s.table("submission") + ` h ON h.id=a.submission_id AND h.kind='MODEL_NEW' AND h.submitted_at=a.uploaded_at
 JOIN ` + s.table("resource") + ` res ON res.id=r.resource_id AND res.supplier_id=a.supplier_id AND res.standard_model_id=r.standard_model_id
 AND res.supplier_model_name=r.supplier_model_name AND res.region=r.region
 WHERE res.id=$1 AND r.row_status<>'CANCELED'`
		args = []any{resourceID}
	} else {
		q += ` WHERE a.submission_id=$1 AND ($2::bigint=0 OR a.row_id=$2) AND ($3::bigint=0 OR a.supplier_id=$3)`
		args = []any{submissionID, rowID, supplierID}
	}
	if fileID != "" {
		q += " AND a.id::text=$" + itoa(len(args)+1)
		args = append(args, fileID)
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY a.uploaded_at DESC,a.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]SubmissionReport, 0)
	for rows.Next() {
		var a SubmissionReport
		if err := rows.Scan(&a.ID, &a.Name, &a.Size, &a.Uploader, &a.UploadedAt, &a.SubmissionID, &a.RowID, &a.Revision, &a.ObjectKey); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
