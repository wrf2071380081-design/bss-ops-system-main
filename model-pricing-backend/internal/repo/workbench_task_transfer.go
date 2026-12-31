package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/workbench"
	"model_bss/internal/infra/supplypg"
)

type transferNode struct {
	FlowID           int64
	OwnerID          int64
	SubmissionID     int64
	AssigneeID       int64
	Kind             string
	NodeKey          string
	NodeStatus       string
	FlowStatus       string
	SubmissionKind   string
	SubmissionStatus string
	Enabled          bool
}

const taskTransferNodeSQL = `
SELECT f.id AS flow_id, f.kind, f.owner_id, f.status AS flow_status,
       n.node_key, n.status AS node_status, n.enabled, n.assignee_id,
       sb.id AS submission_id, sb.kind AS submission_kind, sb.status AS submission_status
FROM onboarding_node n
JOIN onboarding_flow f ON f.id=n.flow_id
LEFT JOIN LATERAL (
    SELECT s.id,s.kind,s.status FROM operation_log l JOIN submission s ON s.id=l.entity_id AND s.supplier_id=f.owner_id
    WHERE f.kind='SUPPLIER' AND l.entity_type='submission' AND l.action='APPROVE'
      AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=f.id::text
      AND (n.node_key='CONTRACT' OR l."after"->>'node_id'=n.id::text)
    ORDER BY l.id DESC LIMIT 1
) sb ON true
WHERE n.id=? AND n.node_key IN ('CONFIG','CONTRACT')`

const taskTransferStaffSQL = `
SELECT st.name, EXISTS (
    SELECT 1 FROM role_grant g JOIN role r ON r.id=g.role_id
    WHERE g.staff_id=st.id AND r.code IN ('LEADER','PLATFORM_ADMIN')
      AND (g.expires_at IS NULL OR g.expires_at > now())
) AS super_admin
FROM internal_staff st WHERE st.id=? AND st.status='ACTIVE'`

// The same predicate maps pending inbox items and updates the exact customer task.
// Legacy rows can be matched only when a single enabled, open node fits.
const customerTransferTaskMatch = `
n.node_key=CASE WHEN t.biz_type='CUSTOMER_CONTRACT' THEN 'CONTRACT' ELSE 'CONFIG' END
AND n.assignee_id=t.assignee_id AND n.enabled
AND n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR')
AND f.kind='CUSTOMER' AND f.owner_id=t.biz_id AND f.status='PROCESSING'
AND (f.id=t.flow_id OR t.flow_id IS NULL)`

var customerRemainingModelSQL = `m.status='PENDING' AND (SELECT q.action FROM (` +
	customer.LatestTechnicalConfirmationSQL("operation_log", "m.flow_id", "m.id") + `) q) IS DISTINCT FROM 'CONFIRM_TECH'`

const supplierRemainingRowSQL = `r.decision='APPROVED'
  AND r.row_status NOT IN ('ADMITTED','COMPLETED','CANCELED','REJECTED','PENDING_BUSINESS')`

var customerTransferNodeSQL = `
SELECT CASE WHEN count(*)=1 THEN min(n.id) END
FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
WHERE ` + customerTransferTaskMatch + `
AND (n.node_key='CONTRACT' OR EXISTS (
    SELECT 1 FROM customer_onboarding_model m WHERE m.flow_id=f.id AND ` + customerRemainingModelSQL + `
))`

func (r *WorkbenchInboxRepo) TransferTask(ctx context.Context, req workbench.TaskTransferRequest) (*workbench.TaskTransferPreview, error) {
	var preview *workbench.TaskTransferPreview
	err := r.txOf(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		preview, err = transferTask(tx, req)
		return err
	})
	return preview, err
}

func transferTask(tx *gorm.DB, req workbench.TaskTransferRequest) (*workbench.TaskTransferPreview, error) {
	var node transferNode
	if err := tx.Raw(taskTransferNodeSQL, req.NodeID).Scan(&node).Error; err != nil {
		return nil, err
	}
	switch {
	case node.Kind == "CUSTOMER":
		if err := tx.Exec("SELECT id FROM customer_profile WHERE id=? FOR UPDATE", node.OwnerID).Error; err != nil {
			return nil, err
		}
	case node.Kind == "SUPPLIER" && node.SubmissionID > 0:
		if node.SubmissionKind == "OFFLINE" || node.SubmissionKind == "ONLINE" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", supplypg.SubmissionStateHandlingLockKey(node.SubmissionID)).Error; err != nil {
				return nil, err
			}
		}
		if err := tx.Exec("SELECT id FROM supplier WHERE id=? FOR UPDATE", node.OwnerID).Error; err != nil {
			return nil, err
		}
		if err := tx.Exec("SELECT id FROM submission WHERE id=? FOR UPDATE", node.SubmissionID).Error; err != nil {
			return nil, err
		}
	default:
		return nil, workbench.ErrTransferUnavailable
	}

	// Lock in the same owner-to-node order used by the handling paths.
	node = transferNode{}
	if err := tx.Raw(taskTransferNodeSQL+" FOR UPDATE OF f,n", req.NodeID).Scan(&node).Error; err != nil {
		return nil, err
	}
	if err := tx.Exec("SELECT id FROM internal_staff WHERE id IN (?,?) ORDER BY id FOR SHARE", req.ActorID, req.RecipientID).Error; err != nil {
		return nil, err
	}
	var actor, recipient struct {
		Name       string
		SuperAdmin bool
	}
	if result := tx.Raw(taskTransferStaffSQL, req.ActorID).Scan(&actor); result.Error != nil {
		return nil, result.Error
	} else if result.RowsAffected == 0 || (!actor.SuperAdmin && req.ActorID != node.AssigneeID) {
		return nil, workbench.ErrTransferForbidden
	}
	if node.AssigneeID != req.AssigneeID {
		return nil, workbench.ErrTransferChanged
	}
	if !node.Enabled || node.FlowStatus != "PROCESSING" ||
		(node.NodeStatus != "IN_PROGRESS" && node.NodeStatus != "WAITING_PREDECESSOR") ||
		(node.Kind == "SUPPLIER" && node.SubmissionStatus != "PROCESSING") {
		return nil, workbench.ErrTransferUnavailable
	}
	if req.RecipientID == node.AssigneeID {
		return nil, workbench.ErrTransferRecipient
	}
	if result := tx.Raw(taskTransferStaffSQL, req.RecipientID).Scan(&recipient); result.Error != nil {
		return nil, result.Error
	} else if result.RowsAffected == 0 || recipient.SuperAdmin {
		return nil, workbench.ErrTransferRecipient
	}

	items, err := taskTransferScope(tx, node, req.NodeID)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, workbench.ErrTransferUnavailable
	}
	var revision int64
	if err := tx.Raw(`SELECT COALESCE(max(id),0) FROM assignment_log WHERE entity_type='FLOW_NODE' AND entity_id=? AND field='assignee_id'`, req.NodeID).Scan(&revision).Error; err != nil {
		return nil, err
	}
	var assigneeName string
	if err := tx.Raw("SELECT name FROM internal_staff WHERE id=?", node.AssigneeID).Scan(&assigneeName).Error; err != nil {
		return nil, err
	}
	version := taskTransferVersion(node, revision, req, items)
	preview := &workbench.TaskTransferPreview{
		AssigneeID: node.AssigneeID, AssigneeName: assigneeName, RecipientName: recipient.Name,
		Items: items, Version: version,
	}
	if req.Version == "" {
		return preview, nil
	}
	if req.Version != version {
		return nil, workbench.ErrTransferChanged
	}
	if err := applyTaskTransfer(tx, node, req, preview); err != nil {
		return nil, err
	}
	return preview, nil
}

func taskTransferVersion(node transferNode, revision int64, req workbench.TaskTransferRequest, items []workbench.TaskTransferItem) string {
	// Include the assignment log revision so a transfer away and back invalidates an old preview.
	raw, _ := json.Marshal(items)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d/%s/%s", req.NodeID, node.AssigneeID, req.RecipientID, revision, node.NodeStatus, raw)))
	return hex.EncodeToString(sum[:])
}

func taskTransferScope(tx *gorm.DB, node transferNode, nodeID int64) ([]workbench.TaskTransferItem, error) {
	var items []workbench.TaskTransferItem
	switch {
	case node.Kind == "CUSTOMER" && node.NodeKey == "CONFIG":
		err := tx.Raw(`
SELECT m.id, COALESCE(NULLIF(concat_ws(' · ',NULLIF(sm.name,''),NULLIF(r.supplier_model_name,'')),''),'模型 '||m.id::text) AS label, m.status
FROM customer_onboarding_model m
LEFT JOIN standard_model sm ON sm.id=m.standard_model_id
LEFT JOIN resource r ON r.id=m.resource_id
WHERE m.flow_id=? AND `+customerRemainingModelSQL+`
ORDER BY m.id`, node.FlowID).Scan(&items).Error
		return items, err
	case node.Kind == "SUPPLIER" && node.NodeKey == "CONFIG":
		err := tx.Raw(`
SELECT r.id, COALESCE(NULLIF(r.supplier_model_name,''),r.name) AS label, r.row_status AS status
FROM submission_row_with_config r
JOIN LATERAL (
	SELECT l."after"->'rows' AS rows FROM operation_log l
	WHERE l.entity_type='submission' AND l.entity_id=r.submission_id AND l.action='APPROVE'
	  AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'node_id'=CAST(? AS bigint)::text
	ORDER BY l.id DESC LIMIT 1
) a ON a.rows @> jsonb_build_array(jsonb_build_object('id',r.id::text))
WHERE r.submission_id=? AND `+supplierRemainingRowSQL+`
ORDER BY r.id`, nodeID, node.SubmissionID).Scan(&items).Error
		return items, err
	default:
		// Commercial work is shared. The assignee changes on the one contract node.
		return []workbench.TaskTransferItem{{ID: nodeID, Label: "合同与授信办理", Status: node.NodeStatus}}, nil
	}
}

func applyTaskTransfer(tx *gorm.DB, node transferNode, req workbench.TaskTransferRequest, preview *workbench.TaskTransferPreview) error {
	if node.Kind == "CUSTOMER" {
		result := tx.Exec(`UPDATE todo_task t SET assignee_id=?, flow_id=?
WHERE t.status='OPEN' AND t.biz_type=? AND t.biz_id=? AND t.assignee_id=?
  AND (`+customerTransferNodeSQL+`)=?`,
			req.RecipientID, node.FlowID, customerTaskType(node.NodeKey), node.OwnerID, node.AssigneeID, req.NodeID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return workbench.ErrTransferUnavailable
		}
	}
	if err := tx.Exec("UPDATE onboarding_node SET assignee_id=? WHERE id=?", req.RecipientID, req.NodeID).Error; err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO assignment_log(entity_type,entity_id,field,old_staff_id,new_staff_id,changed_by)
VALUES ('FLOW_NODE',?,'assignee_id',?,?,?)`, req.NodeID, node.AssigneeID, req.RecipientID, req.ActorID).Error; err != nil {
		return err
	}
	items, err := json.Marshal(preview.Items)
	if err != nil {
		return err
	}
	reason := fmt.Sprintf("%s → %s，交接 %d 项", preview.AssigneeName, preview.RecipientName, len(preview.Items))
	return tx.Exec(`INSERT INTO operation_log(entity_type,entity_id,action,operator_id,operator_name_snapshot,before,"after",reason,request_id)
SELECT 'onboarding_node',?,'TRANSFER_TASK',id,name,jsonb_build_object('assignee_id',CAST(? AS bigint)),
       jsonb_build_object('assignee_id',CAST(? AS bigint),'flow_id',CAST(? AS bigint),'remaining_items',CAST(? AS jsonb)),?,NULLIF(?,'')
FROM internal_staff WHERE id=?`, req.NodeID, node.AssigneeID, req.RecipientID, node.FlowID, string(items), reason, req.RequestID, req.ActorID).Error
}

func customerTaskType(key string) string {
	if key == "CONTRACT" {
		return "CUSTOMER_CONTRACT"
	}
	return "CUSTOMER_MODELS"
}
