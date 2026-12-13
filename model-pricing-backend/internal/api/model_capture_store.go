package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"model_bss/internal/domain/supply"
)

var (
	errCaptureInvalid     = errors.New("抓取请求无效")
	errCaptureStale       = errors.New("记录已变化，请刷新后重新核对")
	errCaptureNotFound    = errors.New("未找到采集记录")
	errCaptureUnavailable = errors.New("抓取模块暂不可用")
)

type captureStore struct {
	db   *sql.DB
	deps *SupplyDeps
}

type captureSQL interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Capture tables and their connections are used only by the catalog add-on.
func captureTransaction[T any](ctx context.Context, db *sql.DB, fn func(*sql.Tx) (T, error)) (out T, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out, err = fn(tx)
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func captureJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func captureUUID(value string) bool {
	_, err := uuid.Parse(value)
	return err == nil && len(value) == 36
}

func captureVendors(ctx context.Context, db captureSQL) ([]captureVendor, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,label,to_json(companies),to_json(namespaces) FROM model_catalog.capture_vendors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []captureVendor{}
	for rows.Next() {
		var v captureVendor
		var company, namespaces []byte
		if err = rows.Scan(&v.ID, &v.Label, &company, &namespaces); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(company, &v.Companies); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(namespaces, &v.Namespaces); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func captureVendorCompany(v captureVendor, company string) bool {
	return strings.EqualFold(company, v.ID) || strings.EqualFold(company, v.Label) ||
		slices.ContainsFunc(v.Companies, func(alias string) bool { return strings.EqualFold(alias, company) })
}

type captureTarget struct {
	id, company, officialID, name string
}

func captureTargetList(ctx context.Context, db captureSQL, modelID string) ([]captureTarget, error) {
	query := `SELECT id::text,company,official_id,name FROM public.standard_model`
	args := []any{}
	if modelID != "" {
		query += " WHERE id::text=$1"
		args = append(args, modelID)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []captureTarget
	for rows.Next() {
		var target captureTarget
		if err = rows.Scan(&target.id, &target.company, &target.officialID, &target.name); err != nil {
			return nil, err
		}
		result = append(result, target)
	}
	return result, rows.Err()
}

func captureTargetModelIDs(ctx context.Context, db captureSQL, vendor captureVendor, targets []captureTarget) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT standard_model_id::text,native_id FROM model_catalog.capture_identities WHERE vendor=$1 ORDER BY native_id`, vendor.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	confirmed := map[string][]string{}
	for rows.Next() {
		var id, native string
		if err := rows.Scan(&id, &native); err != nil {
			return nil, err
		}
		confirmed[id] = append(confirmed[id], native)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	modelIDs := []string{}
	for _, target := range targets {
		if aliases := confirmed[target.id]; len(aliases) > 0 {
			modelIDs = append(modelIDs, aliases...)
		} else if captureVendorCompany(vendor, target.company) && target.officialID != "" {
			modelIDs = append(modelIDs, target.officialID)
		}
	}
	slices.Sort(modelIDs)
	return slices.Compact(modelIDs), nil
}

func (s captureStore) start(ctx context.Context, db captureSQL, command captureStart, actor int64) (string, error) {
	if command.Protocol != captureProtocol || command.Kind != "start" || command.Action != "standard-model-update" || !captureUUID(command.RequestID) {
		return "", errCaptureInvalid
	}
	scope := command.Scope
	scope.Vendors = append([]string(nil), scope.Vendors...)
	slices.Sort(scope.Vendors)
	scope.Vendors = slices.Compact(scope.Vendors)
	switch scope.Kind {
	case "all", "discover":
		if scope.ModelID != "" || len(scope.Vendors) > 0 || (scope.Kind == "discover" && actor != 0) {
			return "", errCaptureInvalid
		}
	case "model":
		if scope.ModelID == "" || len(scope.Vendors) > 0 {
			return "", errCaptureInvalid
		}
	case "vendors":
		if scope.ModelID != "" || len(scope.Vendors) == 0 {
			return "", errCaptureInvalid
		}
	default:
		return "", errCaptureInvalid
	}
	if actor != 0 && (command.PlanID != "" || command.ScheduledAt != nil) {
		return "", errCaptureInvalid
	}
	source := "manual"
	if actor == 0 {
		source = "scheduled"
	}
	result, err := db.ExecContext(ctx, `INSERT INTO model_catalog.capture_batches(id,actor,source,scope,plan_id,scheduled_at)
		VALUES($1,$2,$3,$4,nullif($5,''),$6) ON CONFLICT DO NOTHING`,
		command.RequestID, actor, source, captureJSON(scope), command.PlanID, command.ScheduledAt)
	if err != nil {
		return "", err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if inserted == 0 {
		var oldActor int64
		var oldScope captureScope
		var raw []byte
		if err = db.QueryRowContext(ctx, "SELECT actor,scope FROM model_catalog.capture_batches WHERE id=$1", command.RequestID).Scan(&oldActor, &raw); err != nil {
			return "", err
		}
		if err = json.Unmarshal(raw, &oldScope); err != nil {
			return "", err
		}
		if oldActor != actor || !reflect.DeepEqual(oldScope, scope) {
			return "", errCaptureStale
		}
		return command.RequestID, nil
	}
	vendors, err := captureVendors(ctx, db)
	if err != nil {
		return "", err
	}
	if len(vendors) == 0 {
		return "", errCaptureUnavailable
	}
	var targets []captureTarget
	if scope.Kind == "model" || scope.Kind == "all" {
		targets, err = captureTargetList(ctx, db, scope.ModelID)
		if err != nil {
			return "", err
		}
	}
	if scope.Kind == "model" && len(targets) == 0 {
		return "", errCaptureNotFound
	}
	jobs := 0
	for _, v := range vendors {
		if scope.Kind == "vendors" && !slices.Contains(scope.Vendors, v.ID) {
			continue
		}
		modelIDs := []string{}
		if scope.Kind == "all" || scope.Kind == "model" {
			modelIDs, err = captureTargetModelIDs(ctx, db, v, targets)
			if err != nil {
				return "", err
			}
			if len(modelIDs) == 0 {
				continue
			}
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO model_catalog.capture_jobs(batch_id,vendor,model_ids)
			VALUES($1,$2,ARRAY(SELECT jsonb_array_elements_text($3::jsonb)))`, command.RequestID, v.ID, captureJSON(modelIDs)); err != nil {
			return "", err
		}
		jobs++
	}
	if jobs == 0 || (scope.Kind == "vendors" && jobs != len(scope.Vendors)) {
		return "", errCaptureInvalid
	}
	return command.RequestID, nil
}

func (s captureStore) claim(ctx context.Context, registry []captureVendor) (*captureJob, error) {
	return captureTransaction(ctx, s.db, func(tx *sql.Tx) (*captureJob, error) {
		ids := []string{}
		slices.SortFunc(registry, func(a, b captureVendor) int { return strings.Compare(a.ID, b.ID) })
		for _, v := range registry {
			if strings.TrimSpace(v.ID) == "" || strings.TrimSpace(v.Label) == "" || slices.Contains(ids, v.ID) {
				return nil, errCaptureInvalid
			}
			v.Companies = append([]string{}, v.Companies...)
			v.Namespaces = append([]string{}, v.Namespaces...)
			ids = append(ids, v.ID)
			if _, err := tx.ExecContext(ctx, `INSERT INTO model_catalog.capture_vendors (id,label,companies,namespaces)
				VALUES ($1,$2,ARRAY(SELECT jsonb_array_elements_text($3::jsonb)),ARRAY(SELECT jsonb_array_elements_text($4::jsonb)))
				ON CONFLICT(id) DO UPDATE SET label=excluded.label,companies=excluded.companies,namespaces=excluded.namespaces
				WHERE (capture_vendors.label,capture_vendors.companies,capture_vendors.namespaces)
				  IS DISTINCT FROM (excluded.label,excluded.companies,excluded.namespaces)`,
				v.ID, v.Label, captureJSON(v.Companies), captureJSON(v.Namespaces)); err != nil {
				return nil, err
			}
		}
		if len(ids) == 0 {
			return nil, errCaptureInvalid
		}
		job := captureJob{Attempt: uuid.NewString()}
		var scope, models []byte
		err := tx.QueryRowContext(ctx, `WITH next AS (
			SELECT j.batch_id,j.vendor,b.scope FROM model_catalog.capture_jobs j
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id
			WHERE j.vendor IN(SELECT jsonb_array_elements_text($1::jsonb))
				AND (j.status='QUEUED' OR (j.status='RUNNING' AND j.lease_until<=clock_timestamp()))
			ORDER BY b.created_at,j.vendor LIMIT 1 FOR UPDATE OF j SKIP LOCKED
		) UPDATE model_catalog.capture_jobs j SET status='RUNNING',attempt=$2,
			lease_until=clock_timestamp()+interval '8 minutes'
		FROM next WHERE (j.batch_id,j.vendor)=(next.batch_id,next.vendor)
		RETURNING j.batch_id::text,j.vendor,next.scope,to_json(j.model_ids)`,
			captureJSON(ids), job.Attempt).Scan(&job.BatchID, &job.Vendor, &scope, &models)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(scope, &job.Scope); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(models, &job.ModelIDs); err != nil {
			return nil, err
		}
		return &job, nil
	})
}

type captureIdentity struct {
	target *captureTarget
	reason string
}

// An independently documented model ID can be new even when an existing
// ID starts with the same release family name.
func captureDocumentedNativeID(observation captureObservedModel) bool {
	native := observation.NativeID
	if native == "" || observation.Data.OfficialID != native {
		return false
	}
	for _, field := range observation.Fields {
		proof := field.Candidate
		if field.Path != "official_id" || !field.CanAdopt || proof.Value != native ||
			len(proof.SHA256) != 64 || proof.ObservedAt == "" || !strings.HasPrefix(proof.SourceURL, "https://") {
			continue
		}
		if _, err := hex.DecodeString(proof.SHA256); err != nil {
			continue
		}
		for _, literal := range strings.FieldsFunc(proof.Quote, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
				strings.ContainsRune("._-/+:", r))
		}) {
			if literal == native {
				return true
			}
		}
	}
	return false
}

func (s captureStore) identify(ctx context.Context, vendor captureVendor, observation captureObservedModel, targets []captureTarget) (captureIdentity, error) {
	native := observation.NativeID
	if strings.TrimSpace(native) == "" {
		return captureIdentity{reason: "未取得可核对的原厂模型 ID"}, nil
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT standard_model_id::text FROM model_catalog.capture_identities WHERE vendor=$1 AND native_id=$2`, vendor.ID, native).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return captureIdentity{}, err
	}
	if id != "" {
		for _, target := range targets {
			if target.id == id {
				return captureIdentity{target: &target}, nil
			}
		}
		return captureIdentity{reason: "已确认的正式模型暂时不可读"}, nil
	}
	var exact []captureTarget
	var sameCanonicalID, relatedID bool
	slashPart := func(value string) string {
		prefix, rest, ok := strings.Cut(value, "/")
		if ok && (strings.EqualFold(prefix, vendor.ID) || slices.ContainsFunc(vendor.Namespaces, func(x string) bool { return strings.EqualFold(prefix, x) })) {
			return rest
		}
		return value
	}
	for _, target := range targets {
		if !captureVendorCompany(vendor, target.company) {
			continue
		}
		if target.officialID == native {
			exact = append(exact, target)
			continue
		}
		a, b := slashPart(target.officialID), slashPart(native)
		sameCanonicalID = sameCanonicalID || strings.EqualFold(a, b)
		relatedID = relatedID || strings.HasPrefix(a, b+"-") || strings.HasPrefix(b, a+"-")
	}
	switch {
	case len(exact) > 1:
		return captureIdentity{reason: "同一原厂模型 ID 对应多个正式模型"}, nil
	case len(exact) == 1:
		return captureIdentity{target: &exact[0]}, nil
	case sameCanonicalID || relatedID && !captureDocumentedNativeID(observation):
		return captureIdentity{reason: "已有模型的命名空间或版本不同，请先核对模型映射"}, nil
	default:
		return captureIdentity{}, nil
	}
}

func (s captureStore) prepare(ctx context.Context, vendor captureVendor, observed captureObservedModel, targets []captureTarget, scopedID string) captureProfile {
	profile := captureProfile{Observation: &observed}
	identity, err := s.identify(ctx, vendor, observed, targets)
	var current *supply.StandardModel
	if err != nil {
		identity.reason = "暂未读取正式资料，可重新抓取后核对"
	}
	if identity.target != nil {
		profile.BssID = identity.target.id
		profile.DisplayName = identity.target.name
		if s.deps != nil && s.deps.Reader != nil {
			current, err = s.deps.Reader.Get(ctx, identity.target.id)
		}
		if err != nil || current == nil {
			identity.reason = "正式资料暂不可用，可重新抓取后核对"
		}
	}
	if scopedID != "" && profile.BssID != scopedID {
		identity.reason = "抓取型号与指定的正式模型尚未确认对应关系"
	}
	if current != nil {
		profile.Revision = current.Revision
		profile.DisplayName = current.Data.Name
	}
	profile.Fields, profile.ContextFields = compareModelCapture(observed, current, identity.reason)
	return profile
}

func (s captureStore) deliver(ctx context.Context, d captureDelivery) error {
	if !captureUUID(d.BatchID) || !captureUUID(d.Attempt) || d.Vendor == "" ||
		!slices.Contains([]string{"SUCCEEDED", "PARTIAL", "FAILED"}, d.Status) {
		return errCaptureInvalid
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(captureJSON(d))))
	readJob := func(db captureSQL, lock bool) (captureVendor, captureScope, string, string, string, error) {
		var v captureVendor
		var scope captureScope
		var attempt, status, storedDigest string
		var cj, nj, sj []byte
		query := `SELECT v.id,v.label,to_json(v.companies),to_json(v.namespaces),b.scope,coalesce(j.attempt::text,''),j.status,coalesce(j.result_digest,'')
			FROM model_catalog.capture_jobs j JOIN model_catalog.capture_vendors v ON v.id=j.vendor
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id WHERE j.batch_id=$1 AND j.vendor=$2`
		if lock {
			query += " FOR UPDATE OF j"
		}
		err := db.QueryRowContext(ctx, query, d.BatchID, d.Vendor).Scan(&v.ID, &v.Label, &cj, &nj, &sj, &attempt, &status, &storedDigest)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				err = errCaptureNotFound
			}
			return v, scope, "", "", "", err
		}
		for _, pair := range []struct {
			raw []byte
			dst any
		}{{cj, &v.Companies}, {nj, &v.Namespaces}, {sj, &scope}} {
			if err = json.Unmarshal(pair.raw, pair.dst); err != nil {
				return v, scope, "", "", "", err
			}
		}
		return v, scope, attempt, status, storedDigest, nil
	}
	v, scope, attempt, status, storedDigest, err := readJob(s.db, false)
	if err != nil {
		return err
	}
	if d.Attempt != attempt {
		return errCaptureStale
	}
	if status != "RUNNING" {
		if storedDigest != digest {
			return errCaptureStale
		}
		return nil
	} // A response can be lost after committing the result.
	targets, readErr := captureTargetList(ctx, s.db, "")
	models := make([]captureProfile, 0, len(d.Models))
	nativeCount := map[string]int{}
	for _, observed := range d.Models {
		nativeCount[observed.NativeID]++
	}
	for _, observed := range d.Models {
		var profile captureProfile
		switch {
		case observed.NativeID != "" && nativeCount[observed.NativeID] > 1:
			profile.Observation = &observed
			profile.Fields, profile.ContextFields = compareModelCapture(observed, nil, "本轮发现多个相同官方 ID，请核对来源")
		case readErr != nil:
			profile.Observation = &observed
			profile.Fields, profile.ContextFields = compareModelCapture(observed, nil, "暂未读取正式资料，可重新抓取后核对")
		default:
			profile = s.prepare(ctx, v, observed, targets, scope.ModelID)
		}
		models = append(models, profile)
	}
	_, err = captureTransaction(ctx, s.db, func(tx *sql.Tx) (bool, error) {
		_, _, current, state, storedDigest, err := readJob(tx, true)
		if err != nil {
			return false, err
		}
		if current != d.Attempt {
			return false, errCaptureStale
		}
		if state != "RUNNING" {
			if storedDigest != digest {
				return false, errCaptureStale
			}
			return false, nil
		}
		for _, profile := range models {
			state := "observed"
			if len(profile.Fields) > 0 {
				state = "pending"
			}
			o := profile.Observation
			name := profile.DisplayName
			if name == "" {
				name = o.ModelName
			}
			if name == "" {
				name = o.NativeID
			}
			if name == "" {
				name = "待核对模型"
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO model_catalog.capture_candidates(id,batch_id,vendor,native_id,model_name,profile,status)
				VALUES($1,$2,$3,$4,$5,$6,$7)`, uuid.NewString(), d.BatchID, d.Vendor, o.NativeID, name, captureJSON(profile), state); err != nil {
				return false, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE model_catalog.capture_jobs SET status=$3,summary=$4,finished_at=clock_timestamp(),snapshot=$5,result_digest=$6
			WHERE batch_id=$1 AND vendor=$2`, d.BatchID, d.Vendor, d.Status, d.Summary, captureJSON(d.Snapshot), digest); err != nil {
			return false, fmt.Errorf("save vendor result: %w", err)
		}
		return true, nil
	})
	return err
}
