package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"model_bss/internal/domain/supply"
	tp "model_bss/internal/domain/testplatform"
)

const accessLinePassingReportSQL = `
    SELECT j.id FROM public.test_job j
    JOIN public.test_report p ON p.test_job_id=j.id AND p.resource_id=j.resource_id
    WHERE j.access_line_id=l.id AND j.resource_id=l.resource_id AND j.access_line_test_current
      AND j.status='SUCCEEDED' AND j.category IN ('protocolprobe','baseline','comprehensive','CONNECTIVITY')
      AND p.source='INTERNAL' AND p.connection_passed IS TRUE
      AND lower(p.verdict) IS DISTINCT FROM 'inconclusive'`

const accessLinePassingJobSQL = accessLinePassingReportSQL + ` ORDER BY j.id DESC LIMIT 1`

const accessLineHasStressReportSQL = `EXISTS (
    SELECT 1 FROM public.test_job j
    JOIN public.test_report p ON p.test_job_id=j.id AND p.resource_id=j.resource_id
    WHERE j.access_line_id=l.id AND j.resource_id=l.resource_id AND j.access_line_test_current
      AND j.category='stress'
)`

type PreparedAccessLine struct {
	ID                         string        `json:"id"`
	Name                       string        `json:"name"`
	SupplierModelID            string        `json:"supplier_model_id"`
	BaseURL                    string        `json:"base_url"`
	Protocols                  []tp.Protocol `json:"protocols"`
	InternalConnectivityPassed bool          `json:"internal_connectivity_passed"`
	HasStressReport            bool          `json:"has_stress_report"`
}

// Lock the resource before reading the line. Connection updates and deletion
// take a shared resource lock first, so the selected target stays stable
// through creation and binding of the production configuration.
func (s *ResourceAccessLineStore) RegistrationTarget(ctx context.Context, tx *sql.Tx, supplier, resource, line, revision string) (SavedAccessLineTarget, string, string, error) {
	var empty SavedAccessLineTarget
	var status, region string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM public.supplier WHERE id=$1 FOR UPDATE`, supplier).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return empty, "", "", supply.ErrNotFound
		}
		return empty, "", "", err
	}
	if status != "ACTIVE" {
		return empty, "", "", supply.ErrInactive
	}
	err := tx.QueryRowContext(ctx, `
SELECT region FROM public.resource WHERE id=$1 AND supplier_id=$2 AND NOT ever_admitted
 AND state IN ('PENDING_TEST','PENDING_ACCESS','PENDING_ADMIT') FOR UPDATE`, resource, supplier).Scan(&region)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, "", "", supply.ErrRevisionConflict
	}
	if err != nil {
		return empty, "", "", err
	}
	target, err := s.TestTarget(ctx, resource, line, revision)
	if err != nil {
		return empty, "", "", err
	}
	var job sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT (`+accessLinePassingJobSQL+`)::text
FROM public.resource_access_line l WHERE l.resource_id=$1 AND l.id=$2 AND l.deleted_at IS NULL`, resource, line).Scan(&job)
	if err != nil {
		return empty, "", "", err
	}
	if !job.Valid {
		return empty, "", "", supply.ErrInternalConnectivityRequired
	}
	return target, region, job.String, nil
}

// Associate the selected line and its proof with the exact production config.
// An edit invalidates the original proof even if the edited line later passes
// another test. The resource must then be configured again from that line.
func RecordPreparedAccessLine(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, resource, config, configRevision, line, job string) error {
	result, err := tx.ExecContext(ctx, `
INSERT INTO public.operation_log (entity_type,entity_id,action,operator_id,operator_name_snapshot,"after",reason,request_id)
SELECT 'resource',$1,'ACCESS_LINE_PREPARED',staff.id,staff.name,
       jsonb_build_object('formal_config_id',$3::text,'formal_config_revision',$4::text,'line_id',$5::text,'test_job_id',$6::text),
       $7,$8
FROM public.internal_staff staff WHERE staff.id=$2`, resource, meta.ActorID, config, configRevision, line, job, meta.Reason, meta.RequestID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return supply.ErrReadContract
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.submission_row_with_config
SET row_status='CONFIGURED' WHERE resource_id=$1 AND row_status=$2`, resource, PendingBusinessStatus)
	return err
}

func LoadPreparedAccessLine(ctx context.Context, tx *sql.Tx, resource *supply.Resource) (*PreparedAccessLine, error) {
	if resource.FormalConfigID == "" {
		return nil, nil
	}
	var result PreparedAccessLine
	var protocols []byte
	err := tx.QueryRowContext(ctx, `
SELECT l.id::text,l.name,l.supplier_model_id,l.base_url,l.protocols,
       EXISTS (`+accessLinePassingReportSQL+` AND j.id::text=prepared."after"->>'test_job_id'),
       `+accessLineHasStressReportSQL+`
FROM public.operation_log prepared
JOIN public.resource_access_line l ON l.id::text=prepared."after"->>'line_id' AND l.resource_id=prepared.entity_id
JOIN public.supplier_formal_config c ON c.id=$2 AND c.supplier_id=$4 AND c.region=$5
 AND c.revision=$3 AND c.confirmed_revision=c.revision AND c.status='ACTIVE'
WHERE prepared.entity_type='resource' AND prepared.entity_id=$1 AND prepared.action='ACCESS_LINE_PREPARED'
 AND prepared."after"->>'formal_config_id'=$2::text AND prepared."after"->>'formal_config_revision'=$3::text
 AND l.deleted_at IS NULL
ORDER BY prepared.id DESC LIMIT 1`, resource.ID, resource.FormalConfigID, resource.FormalConfigRevision,
		resource.SupplierID, resource.Region).Scan(
		&result.ID, &result.Name, &result.SupplierModelID, &result.BaseURL, &protocols, &result.InternalConnectivityPassed, &result.HasStressReport)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result.Protocols, err = decodeTestConfigProtocols(protocols)
	return &result, err
}
