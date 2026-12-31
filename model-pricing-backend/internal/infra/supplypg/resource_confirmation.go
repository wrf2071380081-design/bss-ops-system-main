package supplypg

import (
	"context"
	"database/sql"
	"errors"

	"model_bss/internal/domain/supply"
)

const PendingBusinessStatus = "PENDING_BUSINESS"

var ErrSupplierBusinessPending = errors.New("supplier commercial handling is pending")

func (s *ResourceStateStore) supplierBusinessPending(ctx context.Context, tx *sql.Tx, supplier, platform string) (bool, error) {
	var pending bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS ("+
		supply.SupplierPendingCommercialSQL(s.schema+".", "$1", "$2")+
		") OR NOT ("+supply.SupplierDocumentsSQL(s.table("contract"), s.table("credit_line"), "$1", "$2")+")",
		supplier, platform).Scan(&pending)
	return pending, err
}

type ResourceConfirmation struct {
	state   *ResourceStateStore
	resolve ModelTxResolver
	admit   *supply.ResourceAdmissionService
}

func NewResourceConfirmation(state *ResourceStateStore, resolve ModelTxResolver, admission *supply.ResourceAdmissionService) *ResourceConfirmation {
	return &ResourceConfirmation{state: state, resolve: resolve, admit: admission}
}

// Confirm reuses the admission checks. The commercial wait is detected after
// the assignee, binding and internal test have been validated, before any
// admission effect has been written.
func (s *ResourceConfirmation) Confirm(ctx context.Context, meta supply.WriteMeta, cmd supply.ResourceAdmissionCommand) (_ *supply.Resource, _ bool, err error) {
	tx, err := s.resolve(ctx)
	if err != nil {
		return nil, false, err
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT confirm_resource_access"); err != nil {
		return nil, false, err
	}
	defer func() {
		if err != nil {
			_, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT confirm_resource_access")
			err = errors.Join(err, rollbackErr)
		}
		if _, releaseErr := tx.ExecContext(ctx, "RELEASE SAVEPOINT confirm_resource_access"); releaseErr != nil {
			err = errors.Join(err, releaseErr)
		}
	}()
	r, err := s.admit.Admit(ctx, meta, cmd)
	if !errors.Is(err, ErrSupplierBusinessPending) {
		return r, false, err
	}
	r, err = s.state.Current(ctx, tx, cmd.ResourceID)
	if err != nil {
		return nil, false, err
	}
	line, err := LoadPreparedAccessLine(ctx, tx, r)
	if err != nil {
		return nil, false, err
	}
	if line == nil || !line.InternalConnectivityPassed {
		return nil, false, supply.ErrInternalConnectivityRequired
	}
	changed, err := tx.ExecContext(ctx, `UPDATE `+s.state.table("submission_row_with_config")+`
SET row_status=$3 WHERE id=$1 AND resource_id=$2 AND row_status NOT IN ('ADMITTED','COMPLETED','CANCELED','REJECTED')`, r.OriginRowID, r.ID, PendingBusinessStatus)
	if err != nil {
		return nil, false, err
	}
	if count, err := changed.RowsAffected(); err != nil || count != 1 {
		return nil, false, supply.ErrRevisionConflict
	}
	err = s.recordConfirmation(ctx, tx, r, line.ID, meta, cmd.CompletionNote)
	return r, err == nil, err
}

func (s *ResourceConfirmation) recordConfirmation(ctx context.Context, tx *sql.Tx, r *supply.Resource, line string, meta supply.WriteMeta, note string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO `+s.state.table("operation_log")+`
    (entity_type,entity_id,action,operator_id,operator_name_snapshot,"after",reason,request_id)
VALUES ('resource',$1,'CONFIRM_AWAIT_BUSINESS',$2,(SELECT name FROM `+s.state.table("internal_staff")+` WHERE id=$2),
    jsonb_build_object('source_row_id',$3::text,'formal_config_id',$4::text,'formal_config_revision',$5::text,
                       'line_id',$6::text,'completion_note',$7::text),$8,$9)`,
		r.ID, meta.ActorID, r.OriginRowID, r.FormalConfigID, versionText(r.FormalConfigRevision), line, note, meta.Reason, meta.RequestID)
	return err
}

type pendingResourceConfirmation struct {
	resource, row, actor, config, configRevision, line, note string
}

type pendingResourceConfirmationKey struct{}

// The context is set only when commercial completion resumes a recorded
// technical confirmation. Ordinary writes continue to use the live assignee.
func admissionConfirmationActor(ctx context.Context, resourceID, rowID, assignee string) string {
	confirmation, ok := ctx.Value(pendingResourceConfirmationKey{}).(pendingResourceConfirmation)
	if ok && confirmation.resource == resourceID && confirmation.row == rowID && modelIdentity(confirmation.actor) {
		return confirmation.actor
	}
	return assignee
}

// CompleteBusiness shares the commercial completion transaction and its
// supplier lock. It restores the recorded technical actor, and runs the same
// admission checks again against the current production binding.
func (s *ResourceConfirmation) CompleteBusiness(ctx context.Context, supplier, platform string, meta supply.WriteMeta) error {
	tx, err := s.resolve(ctx)
	if err != nil {
		return err
	}
	pending, err := s.state.supplierBusinessPending(ctx, tx, supplier, platform)
	if err != nil || pending {
		return err
	}
	items, err := s.waitingConfirmations(ctx, tx, supplier, platform)
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := s.admitConfirmed(ctx, tx, item, meta); err != nil {
			return err
		}
	}
	return nil
}

// ResumeAfterCommercialDocuments only reuses an explicit prior confirmation
// for this platform. Saving documents cannot complete a pending CONTRACT node.
func (s *ResourceConfirmation) ResumeAfterCommercialDocuments(ctx context.Context, tx *sql.Tx, supplier, platform string, meta supply.WriteMeta) error {
	var previouslyCompleted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
	SELECT 1 FROM `+s.state.table("onboarding_node")+` n
	JOIN `+s.state.table("onboarding_flow")+` f ON f.id=n.flow_id
	JOIN `+s.state.table("operation_log")+` l ON l.entity_type='submission' AND l.action='APPROVE'
	  AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=f.id::text
	JOIN `+s.state.table("submission")+` sub ON sub.id=l.entity_id AND sub.supplier_id=f.owner_id
	WHERE f.kind='SUPPLIER' AND f.owner_id=$1 AND sub.region=$2
	  AND n.enabled AND n.node_key='CONTRACT' AND n.status='COMPLETED'
	  AND EXISTS (SELECT 1 FROM `+s.state.table("operation_log")+` completed
	    WHERE completed.entity_type='onboarding_node' AND completed.entity_id=n.id AND completed.action='COMPLETE_CONTRACT')
)`, supplier, platform).Scan(&previouslyCompleted); err != nil || !previouslyCompleted {
		return err
	}
	return s.CompleteBusiness(ctx, supplier, platform, meta)
}

func (s *ResourceConfirmation) waitingConfirmations(ctx context.Context, tx *sql.Tx, supplier, platform string) ([]pendingResourceConfirmation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id::text,sr.id::text,COALESCE(confirmation.operator_id::text,''),
    COALESCE(confirmation."after"->>'formal_config_id',''),COALESCE(confirmation."after"->>'formal_config_revision',''),
    COALESCE(confirmation."after"->>'line_id',''),COALESCE(confirmation."after"->>'completion_note','')
FROM `+s.state.table("resource")+` r
JOIN `+s.state.table("submission_row_with_config")+` sr ON sr.resource_id=r.id
JOIN `+s.state.table("submission")+` sub ON sub.id=sr.submission_id AND sub.supplier_id=r.supplier_id
JOIN LATERAL (
    SELECT log.operator_id,log."after" FROM `+s.state.table("operation_log")+` log
    WHERE log.entity_type='resource' AND log.entity_id=r.id AND log.action='CONFIRM_AWAIT_BUSINESS'
      AND log."after"->>'source_row_id'=sr.id::text ORDER BY log.id DESC LIMIT 1
) confirmation ON true
WHERE r.supplier_id=$1 AND NOT r.ever_admitted AND sr.row_status=$2
  AND sub.kind='MODEL_NEW' AND sub.status='PROCESSING' AND r.region=$3 AND sub.region=$3
ORDER BY r.id`, supplier, PendingBusinessStatus, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []pendingResourceConfirmation
	for rows.Next() {
		var item pendingResourceConfirmation
		if err := rows.Scan(&item.resource, &item.row, &item.actor, &item.config, &item.configRevision, &item.line, &item.note); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *ResourceConfirmation) admitConfirmed(ctx context.Context, tx *sql.Tx, item pendingResourceConfirmation, business supply.WriteMeta) error {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT admit_after_commercial"); err != nil {
		return err
	}
	r, err := s.state.ForUpdate(ctx, tx, item.resource)
	if err == nil {
		if item.note == "" || !modelIdentity(item.actor) || r.OriginRowID != item.row || r.FormalConfigID != item.config || versionText(r.FormalConfigRevision) != item.configRevision {
			err = supply.ErrRevisionConflict
		} else if line, loadErr := LoadPreparedAccessLine(ctx, tx, r); loadErr != nil {
			err = loadErr
		} else if line == nil || line.ID != item.line {
			err = supply.ErrRevisionConflict
		} else {
			meta := supply.WriteMeta{ActorID: item.actor, Reason: "商务办理完成后自动接入", RequestID: business.RequestID}
			resume := context.WithValue(ctx, pendingResourceConfirmationKey{}, item)
			_, err = s.admit.Admit(resume, meta, supply.ResourceAdmissionCommand{
				ResourceID: r.ID, ExpectedRevision: r.Revision, ExternalConfirmed: true, CompletionNote: item.note,
			})
		}
	}
	switch {
	case err == nil:
	case errors.Is(err, supply.ErrRevisionConflict), errors.Is(err, supply.ErrInternalConnectivityRequired),
		errors.Is(err, supply.ErrForbidden), errors.Is(err, supply.ErrNotFound), errors.Is(err, supply.ErrInactive),
		errors.Is(err, supply.ErrReadContract):
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT admit_after_commercial"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.state.table("submission_row_with_config")+`
SET row_status='CONFIGURED' WHERE id=$1 AND row_status=$2`, item.row, PendingBusinessStatus); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.state.table("operation_log")+`
(entity_type,entity_id,action,operator_id,operator_name_snapshot,"after",reason,request_id)
SELECT 'resource',$1,'RESUME_ACCESS_REVIEW',id,name,jsonb_build_object('source_row_id',$2::text,'status','CONFIGURED'),
       '配置、测试或原办理记录需要复核',$4
FROM `+s.state.table("internal_staff")+` WHERE id=$3`,
			item.resource, item.row, business.ActorID, business.RequestID); err != nil {
			return err
		}
	default:
		return err
	}
	_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT admit_after_commercial")
	return err
}
