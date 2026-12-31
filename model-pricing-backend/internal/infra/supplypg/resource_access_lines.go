package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"model_bss/internal/domain/supply"
	tp "model_bss/internal/domain/testplatform"
)

type ResourceAccessLineStore struct{ db *sql.DB }

func NewResourceAccessLineStore(db *sql.DB) *ResourceAccessLineStore {
	return &ResourceAccessLineStore{db: db}
}

type ResourceAccessTarget struct {
	SupplierName string
	CanAdd       bool
	CanSetSupply bool
}

type ResourceAccessLine struct {
	ID                         string        `json:"id"`
	Name                       string        `json:"name"`
	Revision                   string        `json:"revision"`
	SupplierModelID            string        `json:"supplier_model_id"`
	BaseURL                    string        `json:"base_url"`
	Protocols                  []tp.Protocol `json:"protocols"`
	KeySet                     bool          `json:"key_set"`
	CanCopyKey                 bool          `json:"can_copy_key"`
	KeyEncrypted               bool          `json:"-"`
	FormalRegistered           bool          `json:"formal_registered"`
	ConfigurationLocked        bool          `json:"configuration_locked"`
	ConnectionPassed           *bool         `json:"connection_passed"`
	InternalConnectivityPassed bool          `json:"internal_connectivity_passed"`
	LatestInternalConnectivity *bool         `json:"latest_internal_connectivity"`
	HasStressReport            bool          `json:"has_stress_report"`
	TestRunning                bool          `json:"test_running"`
}

type ResourceAccessTest struct {
	JobID            string `json:"job_id"`
	Status           string `json:"status"`
	ConnectionPassed *bool  `json:"connection_passed"`
}

type SaveResourceAccessLine struct {
	ResourceID, ActorID, JobID, Name, Model, BaseURL, SealedKey, Fingerprint string
	Protocols                                                                []tp.Protocol
}

const resourceAccessManageSQL = `s.status='ACTIVE' AND r.state IN ('PENDING_TEST','PENDING_ACCESS','ADMITTED','OFFLINE')
       AND (r.ever_admitted OR EXISTS (
           SELECT 1 FROM public.submission_row_with_config sr
           JOIN public.submission h ON h.id=sr.submission_id
           WHERE sr.resource_id=r.id AND h.supplier_id=r.supplier_id AND sr.standard_model_id=r.standard_model_id
             AND h.region=r.region AND h.kind='MODEL_NEW' AND h.status IN ('PROCESSING','COMPLETED')
             AND sr.decision='APPROVED' AND sr.row_status NOT IN ('REJECTED','CANCELED')
       ))`

const resourceAccessTargetFromSQL = ` FROM public.resource r JOIN public.supplier s ON s.id=r.supplier_id WHERE r.id=$1`

// Existing resources retain their maintenance rules. First admission follows
// the CONFIG assignee of the approved batch.
const resourceAccessAssigneeSQL = `(r.ever_admitted OR COALESCE((
    SELECT n.assignee_id IS NOT DISTINCT FROM $2::bigint AND n.enabled AND n.status='IN_PROGRESS'
    FROM public.onboarding_node n
    WHERE n.flow_id=r.flow_id AND n.node_key='CONFIG' AND EXISTS (
        SELECT 1 FROM public.operation_log l WHERE l.entity_type='submission' AND l.action='APPROVE'
          AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'node_id'=n.id::text
    )
),true))`

const resourceAccessTargetSQL = `SELECT s.name,(` + resourceAccessManageSQL + ` AND ` + resourceAccessAssigneeSQL + `)`

func (s *ResourceAccessLineStore) Target(ctx context.Context, resource, actor string) (ResourceAccessTarget, error) {
	var target ResourceAccessTarget
	err := s.db.QueryRowContext(ctx, resourceAccessTargetSQL+
		`,s.status='ACTIVE' AND r.state='ADMITTED' AND r.ever_admitted`+resourceAccessTargetFromSQL, resource, actor).
		Scan(&target.SupplierName, &target.CanAdd, &target.CanSetSupply)
	if errors.Is(err, sql.ErrNoRows) {
		return target, supply.ErrNotFound
	}
	return target, err
}

func (s *ResourceAccessLineStore) List(ctx context.Context, resource, actor string) ([]ResourceAccessLine, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT l.id::text,l.name,l.revision::text,l.supplier_model_id,l.base_url,l.protocols,
       l.sealed_api_key IS NOT NULL,`+accessLineSourceKeySQL+`,
       `+accessLineCopyKeySQL+`,
       l.formal_registered,`+accessLineConfigurationLockedSQL+`,t.connection_passed, `+accessLineTestRunningSQL+`,
       (`+accessLinePassingJobSQL+`) IS NOT NULL, (`+accessLineLatestInternalConnectivitySQL+`), `+accessLineHasStressReportSQL+`
FROM public.resource_access_line l
JOIN public.resource r ON r.id=l.resource_id
`+accessLineCredentialJoins+`
LEFT JOIN LATERAL (
    SELECT p.connection_passed FROM public.test_job j
    JOIN public.test_report p ON p.test_job_id=j.id AND p.resource_id=j.resource_id
    WHERE j.access_line_id=l.id AND j.access_line_test_current AND j.status='SUCCEEDED'
      AND j.category IN ('protocolprobe','baseline','comprehensive','CONNECTIVITY')
      AND p.connection_passed IS NOT NULL
    ORDER BY j.id DESC,p.id DESC LIMIT 1
) t ON true
WHERE l.resource_id=$1 AND l.deleted_at IS NULL ORDER BY l.id`, resource, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ResourceAccessLine, 0)
	for rows.Next() {
		var line ResourceAccessLine
		var protocols []byte
		var sourceKey string
		if err := rows.Scan(&line.ID, &line.Name, &line.Revision, &line.SupplierModelID, &line.BaseURL, &protocols,
			&line.KeyEncrypted, &sourceKey, &line.CanCopyKey, &line.FormalRegistered, &line.ConfigurationLocked,
			&line.ConnectionPassed, &line.TestRunning, &line.InternalConnectivityPassed, &line.LatestInternalConnectivity, &line.HasStressReport); err != nil {
			return nil, err
		}
		line.KeySet = line.KeyEncrypted || usableAccessLineSourceKey(sourceKey) || line.BaseURL == "demo"
		line.CanCopyKey = line.CanCopyKey && (line.KeyEncrypted || usableAccessLineSourceKey(sourceKey))
		line.Protocols, err = decodeTestConfigProtocols(protocols)
		if err != nil {
			return nil, err
		}
		list = append(list, line)
	}
	return list, rows.Err()
}

// Only the resource's current technical assignee can read a saved key. An imported
// formal binding alone is not a grant to copy the underlying legacy credential.
const accessLineCopyKeySQL = `(
    (l.sealed_api_key IS NOT NULL OR (sr.test_api_key_enc IS NOT NULL AND
        (l.legacy_formal_config_id IS NULL OR sr.test_api_key_enc = c.api_key_enc)))
    AND COALESCE((
        SELECT n.enabled AND n.assignee_id = $2 FROM public.onboarding_node n
        WHERE n.flow_id=r.flow_id AND n.node_key='CONFIG'
        ORDER BY n.id DESC LIMIT 1
    ), false)
    AND EXISTS (SELECT 1 FROM public.internal_staff staff WHERE staff.id=$2 AND staff.status='ACTIVE')
) IS TRUE`

const accessLineCredentialJoins = `
LEFT JOIN public.supplier_formal_config c ON c.id=l.legacy_formal_config_id
 AND c.supplier_id=r.supplier_id AND c.region=r.region
 AND c.revision=l.legacy_formal_config_revision AND c.confirmed_revision=c.revision AND c.status='ACTIVE'
LEFT JOIN public.submission_row_with_config sr ON sr.id=l.origin_row_id
 AND sr.resource_id=r.id AND sr.standard_model_id=r.standard_model_id
 AND sr.supplier_id=r.supplier_id AND sr.region=r.region
 AND sr.decision='APPROVED' AND sr.row_status NOT IN ('CANCELED','REJECTED')
 AND EXISTS (
     SELECT 1 FROM public.submission h WHERE h.id=sr.submission_id AND h.supplier_id=r.supplier_id
       AND h.region=r.region AND h.kind='MODEL_NEW' AND h.status IN ('PROCESSING','COMPLETED')
 )`

const accessLineSourceKeySQL = `COALESCE(CASE WHEN l.legacy_formal_config_id IS NULL
    THEN sr.test_api_key_enc ELSE c.api_key_enc END, '')`

func usableAccessLineSourceKey(key string) bool {
	return strings.TrimSpace(key) != "" && !isLegacySealedFormalAPIKey(key)
}

const accessLineTestRunningSQL = `EXISTS (
    SELECT 1 FROM public.test_job active_job
    WHERE active_job.access_line_id=l.id
      AND active_job.status IN ('QUEUED','SCHEDULED','RUNNING','PAUSED')
)`

// The legacy resource-level admission can still be used before line-level formal registration is available.
const accessLineConfigurationLockedSQL = `(
    l.formal_registered OR (
        r.ever_admitted AND l.initial_source IS NOT DISTINCT FROM 'APPROVAL'
        AND NOT EXISTS (
            SELECT 1 FROM public.resource_access_line registered
            WHERE registered.resource_id=r.id AND registered.formal_registered
        )
    )
)`

func lockResourceAccessSupplier(ctx context.Context, tx *sql.Tx, resource string) error {
	var supplierID string
	err := tx.QueryRowContext(ctx, `SELECT s.id::text`+resourceAccessTargetFromSQL+` FOR SHARE OF s`, resource).Scan(&supplierID)
	if errors.Is(err, sql.ErrNoRows) {
		return supply.ErrNotFound
	}
	return err
}

func lockResourceAccessTarget(ctx context.Context, tx *sql.Tx, resource, actor string) error {
	if err := lockResourceAccessSupplier(ctx, tx, resource); err != nil {
		return err
	}
	// Read the assignee in a fresh statement after any concurrent transfer.
	var manageable, assigned bool
	err := tx.QueryRowContext(ctx, `SELECT `+resourceAccessManageSQL+`,`+resourceAccessAssigneeSQL+
		resourceAccessTargetFromSQL+` FOR SHARE OF r`, resource, actor).Scan(&manageable, &assigned)
	if err != nil {
		return err
	}
	if !assigned {
		return supply.ErrForbidden
	}
	if !manageable {
		return supply.ErrRevisionConflict
	}
	return nil
}

func lockAccessLineForTest(ctx context.Context, tx *sql.Tx, resource, actor string, lineID int64, expectedRevision string) error {
	if err := lockResourceAccessTarget(ctx, tx, resource, actor); err != nil {
		return err
	}
	var revision string
	err := tx.QueryRowContext(ctx, `
SELECT l.revision::text FROM public.resource_access_line l
WHERE l.id=$1 AND l.resource_id=$2 AND l.deleted_at IS NULL FOR UPDATE`, lineID, resource).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && revision != expectedRevision) {
		return supply.ErrRevisionConflict
	}
	return err
}

type ResourceAccessLineChange struct {
	ResourceID, LineID, ActorID, ExpectedRevision, Name string
	Connection                                          *ResourceAccessConnection
	Delete                                              bool
}

type ResourceAccessConnection struct {
	Model, BaseURL, SealedKey string
	Protocols                 []tp.Protocol
}

var ErrFormalAccessLine = errors.New("formal access line can only be renamed")

func (s *ResourceAccessLineStore) Change(ctx context.Context, input ResourceAccessLineChange) error {
	if tx, err := GORMModelTxFromContext(ctx); err == nil {
		return changeResourceAccessLine(ctx, tx, input)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changeResourceAccessLine(ctx, tx, input); err != nil {
		return err
	}
	return tx.Commit()
}

func changeResourceAccessLine(ctx context.Context, tx *sql.Tx, input ResourceAccessLineChange) error {
	if err := lockResourceAccessTarget(ctx, tx, input.ResourceID, input.ActorID); err != nil {
		return err
	}

	var name, revision string
	var formal bool
	var deleted sql.NullTime
	// Lock the line before checking for tests or updating its settings.
	err := tx.QueryRowContext(ctx, `
SELECT l.name,l.revision::text,`+accessLineConfigurationLockedSQL+`,l.deleted_at
FROM public.resource_access_line l JOIN public.resource r ON r.id=l.resource_id
WHERE l.id=$1 AND l.resource_id=$2 FOR UPDATE OF l`, input.LineID, input.ResourceID).
		Scan(&name, &revision, &formal, &deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted.Valid) {
		return supply.ErrNotFound
	}
	if err != nil {
		return err
	}
	if revision != input.ExpectedRevision {
		return supply.ErrRevisionConflict
	}

	var model, baseURL string
	var protocolJSON []byte
	var running bool
	err = tx.QueryRowContext(ctx, `
SELECT l.supplier_model_id,l.base_url,l.protocols,`+accessLineTestRunningSQL+`
FROM public.resource_access_line l WHERE l.id=$1`, input.LineID).
		Scan(&model, &baseURL, &protocolJSON, &running)
	if err != nil {
		return err
	}
	action := "RENAME_ACCESS_LINE"
	if input.Delete {
		action = "DELETE_ACCESS_LINE"
		input.Name = name
	}
	if input.Connection != nil {
		current, err := decodeTestConfigProtocols(protocolJSON)
		if err != nil {
			return err
		}
		next := input.Connection
		if next.Model == model && next.BaseURL == baseURL && next.SealedKey == "" &&
			slices.Equal(tp.NormalizeProtocols(current), next.Protocols) {
			input.Connection = nil
		} else {
			action = "UPDATE_ACCESS_LINE"
		}
	}
	if formal && (input.Delete || input.Connection != nil) {
		return ErrFormalAccessLine
	}
	if !input.Delete && input.Connection == nil && input.Name == name {
		return nil
	}
	if running {
		return supply.ErrTestInProgress
	}
	if next := input.Connection; next != nil {
		protocols, err := json.Marshal(next.Protocols)
		if err != nil {
			return err
		}
		// Keep the existing encrypted credential or its original source when the key was left blank.
		if _, err := tx.ExecContext(ctx, `
UPDATE public.resource_access_line SET supplier_model_id=$2, base_url=$3, protocols=$4::jsonb,
    sealed_api_key=COALESCE(NULLIF($5,''),sealed_api_key),
    origin_row_id=CASE WHEN $5='' THEN origin_row_id END,
    origin_row_version=CASE WHEN $5='' THEN origin_row_version END,
    legacy_formal_config_id=CASE WHEN $5='' THEN legacy_formal_config_id END,
    legacy_formal_config_revision=CASE WHEN $5='' THEN legacy_formal_config_revision END
WHERE id=$1`, input.LineID, next.Model, next.BaseURL, string(protocols), next.SealedKey); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE public.test_job SET access_line_test_current=false
WHERE access_line_id=$1 AND access_line_test_current`, input.LineID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE public.resource_access_line SET name=$2, revision=revision+1, updated_at=now(),
    deleted_at=CASE WHEN $3 THEN now() END WHERE id=$1`, input.LineID, input.Name, input.Delete); err != nil {
		return err
	}
	if input.Connection != nil || input.Delete {
		if _, err := tx.ExecContext(ctx, `UPDATE public.submission_row_with_config sr SET row_status='CONFIGURED'
WHERE sr.resource_id=$1 AND sr.row_status=$3 AND $2=(
    SELECT log."after"->>'line_id' FROM public.operation_log log
    WHERE log.entity_type='resource' AND log.entity_id=sr.resource_id AND log.action='CONFIRM_AWAIT_BUSINESS'
      AND log."after"->>'source_row_id'=sr.id::text ORDER BY log.id DESC LIMIT 1
)`, input.ResourceID, input.LineID, PendingBusinessStatus); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO public.operation_log (entity_type,entity_id,action,operator_id,operator_name_snapshot,"before","after",reason)
SELECT 'resource',$1,$3,staff.id,staff.name,
       jsonb_build_object('line_id',$4::text,'line_name',$5::text),
       jsonb_build_object('line_id',$4::text,'line_name',$6::text,'deleted',$7::boolean),
       $6::text
FROM public.internal_staff staff WHERE staff.id=$2`, input.ResourceID, input.ActorID, action, input.LineID,
		name, input.Name, input.Delete)
	return err
}

type ResourceAccessLineDeletion struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	DeletedAt time.Time `json:"deleted_at"`
}

type SavedAccessLineTarget struct {
	LineID                               int64
	Revision                             string
	Model, BaseURL, SealedKey, SourceKey string
	Protocols                            []tp.Protocol
}

func (s *ResourceAccessLineStore) TestTarget(ctx context.Context, resource, line, expectedRevision string) (SavedAccessLineTarget, error) {
	var q rowQuerier = s.db
	if tx, err := GORMModelTxFromContext(ctx); err == nil {
		q = tx
	}
	var target SavedAccessLineTarget
	var protocols []byte
	err := q.QueryRowContext(ctx, `
SELECT l.id,l.revision::text,l.supplier_model_id,l.base_url,l.protocols,COALESCE(l.sealed_api_key,''),
       `+accessLineSourceKeySQL+`
FROM public.resource_access_line l
JOIN public.resource r ON r.id=l.resource_id
`+accessLineCredentialJoins+`
WHERE l.id=$1 AND l.resource_id=$2 AND l.deleted_at IS NULL`, line, resource).
		Scan(&target.LineID, &target.Revision, &target.Model, &target.BaseURL, &protocols, &target.SealedKey, &target.SourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return target, supply.ErrNotFound
	}
	if err != nil {
		return target, err
	}
	if target.Revision != expectedRevision {
		return target, supply.ErrRevisionConflict
	}
	if !usableAccessLineSourceKey(target.SourceKey) {
		target.SourceKey = ""
	}
	target.Protocols, err = decodeTestConfigProtocols(protocols)
	return target, err
}

func (s *ResourceAccessLineStore) CopyField(ctx context.Context, input ResourceAccessLineChange, field string, openKey func(string, string) (string, error)) (string, error) {
	if tx, err := GORMModelTxFromContext(ctx); err == nil {
		return copyAccessLineField(ctx, tx, input, field, openKey)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	value, err := copyAccessLineField(ctx, tx, input, field, openKey)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return value, nil
}

func copyAccessLineField(ctx context.Context, tx *sql.Tx, input ResourceAccessLineChange, field string, openKey func(string, string) (string, error)) (string, error) {
	if err := lockResourceAccessTarget(ctx, tx, input.ResourceID, input.ActorID); err != nil {
		return "", err
	}

	var revision, model, baseURL, sealedKey, sourceKey string
	var canCopyKey bool
	err := tx.QueryRowContext(ctx, `
SELECT l.revision::text,l.supplier_model_id,l.base_url,COALESCE(l.sealed_api_key,''),`+accessLineSourceKeySQL+`,`+accessLineCopyKeySQL+`
FROM public.resource_access_line l JOIN public.resource r ON r.id=l.resource_id
`+accessLineCredentialJoins+`
WHERE l.resource_id=$1 AND l.id=$3 AND l.deleted_at IS NULL FOR SHARE OF l`,
		input.ResourceID, input.ActorID, input.LineID).Scan(&revision, &model, &baseURL, &sealedKey, &sourceKey, &canCopyKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if revision != input.ExpectedRevision {
		return "", supply.ErrRevisionConflict
	}

	var value string
	switch field {
	case "supplier_model_id":
		value = model
	case "base_url":
		value = baseURL
	case "api_key":
		if !canCopyKey {
			return "", supply.ErrForbidden
		}
		if sealedKey != "" {
			value, err = openKey(input.ResourceID, sealedKey)
			if err != nil {
				return "", err
			}
		} else if usableAccessLineSourceKey(sourceKey) {
			value = sourceKey
		}
	}
	if strings.TrimSpace(value) == "" {
		return "", supply.ErrForbidden
	}
	logResult, err := tx.ExecContext(ctx, `
INSERT INTO public.operation_log (entity_type,entity_id,action,operator_id,operator_name_snapshot,"after")
SELECT 'resource',$1,'COPY_ACCESS_LINE_FIELD',staff.id,staff.name,
       jsonb_build_object('line_id',$3::text,'field',$4::text)
FROM public.internal_staff staff WHERE staff.id=$2 AND staff.status='ACTIVE'`, input.ResourceID, input.ActorID, input.LineID, field)
	if err != nil {
		return "", err
	}
	count, err := logResult.RowsAffected()
	if err != nil {
		return "", err
	}
	if count != 1 {
		return "", supply.ErrForbidden
	}
	return value, nil
}

func (s *ResourceAccessLineStore) Deleted(ctx context.Context, resource string) ([]ResourceAccessLineDeletion, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT l.id::text,l.name,l.deleted_at FROM public.resource_access_line l
WHERE l.resource_id=$1 AND l.deleted_at IS NOT NULL ORDER BY l.deleted_at DESC,l.id DESC`, resource)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	deleted := make([]ResourceAccessLineDeletion, 0)
	for rows.Next() {
		var line ResourceAccessLineDeletion
		if err := rows.Scan(&line.ID, &line.Name, &line.DeletedAt); err != nil {
			return nil, err
		}
		deleted = append(deleted, line)
	}
	return deleted, rows.Err()
}

const resourceAccessTestSQL = `
SELECT j.id::text,j.status,t.connection_passed,COALESCE(j.target_fingerprint,''),j.access_line_id
FROM public.test_job j
LEFT JOIN LATERAL (
    SELECT p.connection_passed FROM public.test_report p
    WHERE p.test_job_id=j.id AND p.resource_id=j.resource_id AND p.connection_passed IS NOT NULL
    ORDER BY p.id DESC LIMIT 1
) t ON true
WHERE j.id=$1 AND j.resource_id=$2 AND j.created_by=$3
  AND j.category='protocolprobe' AND j.request_payload->>'source'=$4`

func (s *ResourceAccessLineStore) Test(ctx context.Context, resource, job, actor string) (ResourceAccessTest, error) {
	var test ResourceAccessTest
	var fingerprint string
	var savedLineID sql.NullInt64
	err := s.db.QueryRowContext(ctx, resourceAccessTestSQL, job, resource, actor, tp.SourceAccessLineDraft).
		Scan(&test.JobID, &test.Status, &test.ConnectionPassed, &fingerprint, &savedLineID)
	if errors.Is(err, sql.ErrNoRows) {
		return test, supply.ErrNotFound
	}
	return test, err
}

func (s *ResourceAccessLineStore) Save(ctx context.Context, input SaveResourceAccessLine) (string, error) {
	if tx, err := GORMModelTxFromContext(ctx); err == nil {
		return saveResourceAccessLine(ctx, tx, input)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	lineID, err := saveResourceAccessLine(ctx, tx, input)
	if err != nil {
		return "", err
	}
	return lineID, tx.Commit()
}

func saveResourceAccessLine(ctx context.Context, tx *sql.Tx, input SaveResourceAccessLine) (string, error) {
	if err := lockResourceAccessTarget(ctx, tx, input.ResourceID, input.ActorID); err != nil {
		return "", err
	}
	var test ResourceAccessTest
	var fingerprint string
	var savedLineID sql.NullInt64
	err := tx.QueryRowContext(ctx, resourceAccessTestSQL+` FOR UPDATE OF j`,
		input.JobID, input.ResourceID, input.ActorID, tp.SourceAccessLineDraft).
		Scan(&test.JobID, &test.Status, &test.ConnectionPassed, &fingerprint, &savedLineID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if test.Status != "SUCCEEDED" || test.ConnectionPassed == nil || fingerprint != input.Fingerprint {
		return "", supply.ErrRevisionConflict
	}
	var lineID string
	if savedLineID.Valid {
		err = tx.QueryRowContext(ctx, `
SELECT l.id::text FROM public.resource_access_line l WHERE l.id=$1 AND l.name=$2 AND l.deleted_at IS NULL`,
			savedLineID.Int64, input.Name).Scan(&lineID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", supply.ErrRevisionConflict
		}
		return lineID, err
	}
	protocols, err := json.Marshal(input.Protocols)
	if err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, `
INSERT INTO public.resource_access_line(resource_id,name,supplier_model_id,base_url,protocols,sealed_api_key)
VALUES ($1,$2,$3,$4,$5::jsonb,$6) RETURNING id::text`,
		input.ResourceID, input.Name, input.Model, input.BaseURL, string(protocols), input.SealedKey).Scan(&lineID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.test_job SET access_line_id=$2, access_line_test_current=true WHERE id=$1`,
		input.JobID, lineID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO public.operation_log (entity_type,entity_id,action,operator_id,operator_name_snapshot,"after")
SELECT 'resource',r.id,'ADD_ACCESS_LINE',staff.id,staff.name,
       jsonb_build_object('line_id',$3::text,'line_name',$4::text,'test_job_id',$5::text)
FROM public.resource r CROSS JOIN public.internal_staff staff WHERE r.id=$1 AND staff.id=$2`,
		input.ResourceID, input.ActorID, lineID, input.Name, input.JobID); err != nil {
		return "", err
	}
	return lineID, nil
}
