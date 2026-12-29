package supplypg

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type SubmissionResourceConflict struct {
	RowID  string `json:"row_id"`
	Line   int    `json:"line"`
	Model  string `json:"standard_model"`
	Type   string `json:"resource_type"`
	Reason string `json:"reason"`
}

type SubmissionResourceConflictsError struct {
	Conflicts []SubmissionResourceConflict
}

func (e *SubmissionResourceConflictsError) Error() string {
	messages := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		label := conflict.Model
		if conflict.Type != "" {
			label += " · " + conflict.Type
		}
		messages = append(messages, fmt.Sprintf("第 %d 行（%s）%s", conflict.Line, label, conflict.Reason))
	}
	return strings.Join(messages, "；") + "。"
}

// CheckSubmissionResourceConflicts runs after locking the supplier and the
// submission. A nil row selection checks every effective row at submission.
// Resource types come from the controlled origin row or an unambiguous legacy
// link. A test-only resource carries no reservation until its row is submitted.
func CheckSubmissionResourceConflicts(ctx context.Context, tx *sql.Tx, schema string, supplierID, submissionID int64, approvedRowIDs []int64) error {
	submissions, rowsTable := schema+".submission", schema+".submission_row_with_config"
	resources, logs := schema+".resource", schema+".operation_log"
	rows, err := tx.QueryContext(ctx, `
WITH current_rows AS (
    SELECT sr.id, sr.standard_model_id, sr.resource_type, sr.resource_id, h.region, sr.row_status,
           row_number() OVER (ORDER BY sr.sort_order, sr.id) AS line
    FROM `+rowsTable+` sr
    JOIN `+submissions+` h ON h.id=sr.submission_id
    WHERE h.id=$2 AND h.supplier_id=$1 AND h.kind='MODEL_NEW'
), selected_rows AS (
    SELECT *, count(*) OVER (PARTITION BY standard_model_id, resource_type) AS same_type,
           count(*) OVER (PARTITION BY resource_id) AS same_target
    FROM current_rows
    WHERE row_status NOT IN ('CANCELED','REJECTED') AND ($3::bigint[] IS NULL OR id=ANY($3))
), existing_resources AS (
    SELECT res.id, res.standard_model_id, res.state, origin.resource_type
    FROM `+resources+` res
    LEFT JOIN LATERAL (
        SELECT l.id, l."after"->'resource'->>'origin_row_id' AS row_id
        FROM `+logs+` l
        WHERE l.entity_type='resource' AND l.entity_id=res.id AND l.action='RESOURCE_REVISION'
        ORDER BY l.id DESC LIMIT 1
    ) control ON TRUE
    JOIN LATERAL (
        SELECT sr.resource_type, count(*) OVER () AS origin_count
        FROM `+rowsTable+` sr
        JOIN `+submissions+` h ON h.id=sr.submission_id
        WHERE sr.resource_id=res.id AND sr.supplier_id=$1 AND h.supplier_id=$1
          AND sr.standard_model_id=res.standard_model_id AND h.kind='MODEL_NEW'
          AND (sr.id::text=control.row_id OR (control.row_id IS NULL
               AND h.status NOT IN ('DRAFT','WITHDRAWN','REJECTED','PENDING_APPROVAL')
               AND sr.decision<>'REJECTED' AND sr.row_status NOT IN ('CANCELED','REJECTED')
               AND (res.state<>'PENDING_TEST' OR sr.decision='APPROVED')))
    ) origin ON origin.origin_count=1
    WHERE res.supplier_id=$1 AND res.state IN ('PENDING_TEST','PENDING_ACCESS','ADMITTED','OFFLINE')
      AND EXISTS (SELECT 1 FROM selected_rows sr WHERE sr.standard_model_id=res.standard_model_id)
)
SELECT sr.id::text, sr.line, m.name, COALESCE(sr.resource_type,''), pending.id, existing.id, existing.state,
       COALESCE(sr.resource_type=ANY($4),false) AND sr.same_type>1,
       $3 IS NOT NULL AND sr.resource_id IS NOT NULL AND (sr.same_target>1 OR NOT EXISTS (
           SELECT 1 FROM `+resources+` target
           WHERE target.id=sr.resource_id AND target.supplier_id=$1 AND target.standard_model_id=sr.standard_model_id
             AND target.region=sr.region AND target.state='PENDING_TEST' AND NOT target.ever_admitted
             AND NOT EXISTS (SELECT 1 FROM `+logs+` l
                             WHERE l.entity_type='resource' AND l.entity_id=target.id AND l.action='RESOURCE_REVISION')
       ))
FROM selected_rows sr
JOIN `+schema+`.standard_model m ON m.id=sr.standard_model_id
LEFT JOIN LATERAL (
    SELECT h.id
    FROM `+submissions+` h JOIN `+rowsTable+` other ON other.submission_id=h.id
    WHERE h.supplier_id=$1 AND h.id<>$2 AND h.kind='MODEL_NEW' AND h.status='PENDING_APPROVAL'
      AND other.supplier_id=$1 AND other.standard_model_id=sr.standard_model_id AND other.resource_type=sr.resource_type
      AND other.decision<>'REJECTED' AND other.row_status NOT IN ('CANCELED','REJECTED')
    ORDER BY h.id LIMIT 1
) pending ON TRUE
LEFT JOIN LATERAL (
    SELECT res.id, res.state FROM existing_resources res
    WHERE res.standard_model_id=sr.standard_model_id AND res.resource_type=sr.resource_type
    ORDER BY (res.state='OFFLINE') DESC, res.id LIMIT 1
) existing ON TRUE
ORDER BY sr.line`, supplierID, submissionID, approvedRowIDs, submissionResourceTypes)
	if err != nil {
		return err
	}
	defer rows.Close()
	result := &SubmissionResourceConflictsError{}
	for rows.Next() {
		var c SubmissionResourceConflict
		var pendingID, resourceID sql.NullInt64
		var resourceState sql.NullString
		var duplicateType, invalidTarget bool
		if err := rows.Scan(&c.RowID, &c.Line, &c.Model, &c.Type, &pendingID, &resourceID, &resourceState, &duplicateType, &invalidTarget); err != nil {
			return err
		}
		switch {
		case resourceState.String == "OFFLINE":
			c.Reason = fmt.Sprintf("已有下架资源（#%d），请在原资源申请上架", resourceID.Int64)
		case resourceID.Valid:
			c.Reason = fmt.Sprintf("已有供货资源（#%d），请使用原资源办理或发起采购改价", resourceID.Int64)
		case pendingID.Valid:
			c.Reason = fmt.Sprintf("已有待审批申报（#%d）", pendingID.Int64)
		case duplicateType:
			c.Reason = "在本单重复，请保留一行"
		case invalidTarget:
			c.Reason = "关联的测试资源重复或状态已变化，请核对原申报"
		default:
			continue
		}
		result.Conflicts = append(result.Conflicts, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(result.Conflicts) > 0 {
		return result
	}
	return nil
}
