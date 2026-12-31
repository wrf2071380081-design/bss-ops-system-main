package supplypg

import (
	"context"
	"database/sql"
	"errors"

	"model_bss/internal/domain/supply"
)

var (
	ErrLastSupplyLine             = errors.New("the last supplying line cannot be stopped")
	ErrSupplyLineRiskConfirmation = errors.New("the current connectivity result requires confirmation")
	ErrSupplyLineConfig           = errors.New("a production address and saved credential are required")
)

const accessLineConnectivityVerdictSQL = `CASE WHEN lower(p.verdict) IS DISTINCT FROM 'inconclusive' THEN p.connection_passed END`

// Both supply summaries and line warnings use the latest finished internal test
// for the saved target.
func latestAccessLineConnectivitySQL(jobTable, reportTable, columns string) string {
	return `
    SELECT ` + columns + `
    FROM ` + jobTable + ` j
    JOIN ` + reportTable + ` p ON p.test_job_id=j.id AND p.resource_id=j.resource_id
    WHERE j.access_line_id=l.id AND j.resource_id=l.resource_id AND j.access_line_test_current
      AND j.status='SUCCEEDED' AND j.category IN ('protocolprobe','baseline','comprehensive','CONNECTIVITY')
      AND p.source='INTERNAL'
    ORDER BY j.id DESC,p.id DESC LIMIT 1`
}

var accessLineLatestInternalConnectivitySQL = latestAccessLineConnectivitySQL("public.test_job", "public.test_report", accessLineConnectivityVerdictSQL)

type ResourceAccessLineSupplyChange struct {
	ResourceID, LineID, ExpectedRevision      string
	Enable, RiskAcknowledged, CanOpenSavedKey bool
}

func (s *ResourceAccessLineStore) SetSupply(ctx context.Context, meta supply.WriteMeta, input ResourceAccessLineSupplyChange) error {
	if tx, err := GORMModelTxFromContext(ctx); err == nil {
		return setResourceAccessLineSupply(ctx, tx, meta, input)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setResourceAccessLineSupply(ctx, tx, meta, input); err != nil {
		return err
	}
	return tx.Commit()
}

func setResourceAccessLineSupply(ctx context.Context, tx *sql.Tx, meta supply.WriteMeta, input ResourceAccessLineSupplyChange) error {
	var supplier, supplierStatus string
	err := tx.QueryRowContext(ctx, `SELECT s.id::text,s.status FROM public.resource r
JOIN public.supplier s ON s.id=r.supplier_id WHERE r.id=$1 FOR SHARE OF s`, input.ResourceID).
		Scan(&supplier, &supplierStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return supply.ErrNotFound
	}
	if err != nil {
		return err
	}
	if supplierStatus != "ACTIVE" {
		return supply.ErrInactive
	}
	// Serialize all supply changes for this resource, including changes to
	// different lines, before checking how many will remain enabled.
	var state string
	var admitted bool
	if err := tx.QueryRowContext(ctx, `SELECT state,ever_admitted FROM public.resource
WHERE id=$1 AND supplier_id=$2 FOR UPDATE`, input.ResourceID, supplier).Scan(&state, &admitted); err != nil {
		return err
	}
	if state != "ADMITTED" || !admitted {
		return supply.ErrRevisionConflict
	}
	var revision, sourceKey, baseURL string
	var enabled, sealed bool
	var passed sql.NullBool
	err = tx.QueryRowContext(ctx, `SELECT l.revision::text,l.formal_registered,l.sealed_api_key IS NOT NULL,
       `+accessLineSourceKeySQL+`,l.base_url,(`+accessLineLatestInternalConnectivitySQL+`)
FROM public.resource_access_line l JOIN public.resource r ON r.id=l.resource_id
`+accessLineCredentialJoins+`
WHERE l.resource_id=$1 AND l.id=$2 AND l.deleted_at IS NULL FOR UPDATE OF l`,
		input.ResourceID, input.LineID).Scan(&revision, &enabled, &sealed, &sourceKey, &baseURL, &passed)
	if errors.Is(err, sql.ErrNoRows) {
		return supply.ErrNotFound
	}
	if err != nil {
		return err
	}
	if revision != input.ExpectedRevision {
		return supply.ErrRevisionConflict
	}
	if enabled == input.Enable {
		return nil
	}
	action := "DISABLE_ACCESS_LINE"
	if input.Enable {
		action = "ENABLE_ACCESS_LINE"
		if baseURL == "demo" || (!usableAccessLineSourceKey(sourceKey) && !(sealed && input.CanOpenSavedKey)) {
			return ErrSupplyLineConfig
		}
		if (!passed.Valid || !passed.Bool) && !input.RiskAcknowledged {
			return ErrSupplyLineRiskConfirmation
		}
	} else {
		var otherEnabled bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM public.resource_access_line
WHERE resource_id=$1 AND id<>$2 AND formal_registered AND deleted_at IS NULL)`, input.ResourceID, input.LineID).
			Scan(&otherEnabled); err != nil {
			return err
		}
		if !otherEnabled {
			return ErrLastSupplyLine
		}
	}
	result, err := tx.ExecContext(ctx, `WITH actor AS (
    SELECT id,name FROM public.internal_staff WHERE id=$5 AND status='ACTIVE'
), changed AS (
    UPDATE public.resource_access_line SET formal_registered=$3,revision=revision+1,updated_at=now()
    WHERE resource_id=$1 AND id=$2 AND EXISTS (SELECT 1 FROM actor)
    RETURNING id,name,formal_registered
)
INSERT INTO public.operation_log (entity_type,entity_id,action,operator_id,operator_name_snapshot,"after",reason,request_id)
SELECT 'resource',$1,$4,actor.id,actor.name,
       jsonb_build_object('line_id',changed.id::text,'line_name',changed.name,
                          'formal_registered',changed.formal_registered,'risk_acknowledged',$8::boolean),$6,$7
FROM changed CROSS JOIN actor`, input.ResourceID, input.LineID, input.Enable, action, meta.ActorID, meta.Reason,
		meta.RequestID, input.Enable && (!passed.Valid || !passed.Bool) && input.RiskAcknowledged)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return supply.ErrForbidden
	}
	return nil
}
