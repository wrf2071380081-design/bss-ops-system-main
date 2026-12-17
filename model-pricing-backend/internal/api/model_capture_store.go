package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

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
	rows, err := db.QueryContext(ctx, `SELECT id,label,to_json(companies),to_json(namespaces),onboarding FROM model_catalog.capture_vendors WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []captureVendor{}
	for rows.Next() {
		var v captureVendor
		var company, namespaces, onboarding []byte
		if err = rows.Scan(&v.ID, &v.Label, &company, &namespaces, &onboarding); err != nil {
			return nil, err
		}
		if len(onboarding) > 0 {
			if err = json.Unmarshal(onboarding, &v.onboarding); err != nil {
				return nil, err
			}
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
	scope.VendorName = strings.TrimSpace(scope.VendorName)
	scope.OfficialURL = strings.TrimSpace(scope.OfficialURL)
	scope.CatalogURL = strings.TrimSpace(scope.CatalogURL)
	scope.PricingURL = strings.TrimSpace(scope.PricingURL)
	var trial captureVendorSource
	if scope.Kind != "trial" && (scope.VendorName != "" || scope.OfficialURL != "" || scope.CatalogURL != "" || scope.PricingURL != "") {
		return "", errCaptureInvalid
	}
	switch scope.Kind {
	case "prices":
		if actor <= 0 || scope.ModelID != "" || len(scope.Vendors) != 0 {
			return "", errCaptureInvalid
		}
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
	case "trial":
		source, err := captureTrialSource(scope)
		if err != nil || actor == 0 {
			return "", errCaptureInvalid
		}
		trial = source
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
	if scope.Kind == "trial" {
		return command.RequestID, captureSaveTrial(ctx, db, command.RequestID, trial)
	}
	if scope.Kind == "all" && source == "manual" {
		return command.RequestID, captureStartInventory(ctx, db, command.RequestID)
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
	return s.claimWithVendorSources(ctx, registry, false)
}

func (s captureStore) claimWithVendorSources(ctx context.Context, registry []captureVendor, supportsVendorSources bool) (*captureJob, error) {
	return s.claimVendor(ctx, registry, captureClaimOptions{supportsVendorSources: supportsVendorSources})
}

type captureClaimOptions struct {
	supportsVendorSources bool
	dispatch              bool
	expiredOnly           bool
}

// The dispatcher also owns failures when an Agent is unavailable or no
// longer supports a queued vendor. No other worker can pick up those jobs.
func (s captureStore) claimVendor(ctx context.Context, registry []captureVendor, options captureClaimOptions) (*captureJob, error) {
	job, err := captureTransaction(ctx, s.db, func(tx *sql.Tx) (*captureJob, error) {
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
				WHERE capture_vendors.onboarding IS NULL AND (capture_vendors.label,capture_vendors.companies,capture_vendors.namespaces)
				  IS DISTINCT FROM (excluded.label,excluded.companies,excluded.namespaces)`,
				v.ID, v.Label, captureJSON(v.Companies), captureJSON(v.Namespaces)); err != nil {
				return nil, err
			}
		}
		if len(ids) == 0 && !options.supportsVendorSources && !options.dispatch {
			return nil, errCaptureInvalid
		}
		job := captureJob{Attempt: uuid.NewString(), SupportsProgress: true}
		var scope, models, vendorSource, inventory []byte
		err := tx.QueryRowContext(ctx, `WITH next AS (
			SELECT j.batch_id,j.vendor,b.scope,v.onboarding FROM model_catalog.capture_jobs j
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id
			LEFT JOIN model_catalog.capture_vendors v ON v.id=j.vendor
			WHERE ((v.onboarding IS NULL AND ($4::boolean OR j.vendor IN(SELECT jsonb_array_elements_text($1::jsonb))))
				OR (($3::boolean OR $4::boolean) AND v.onboarding IS NOT NULL AND (v.enabled OR b.scope->>'kind'='trial')))
				AND (NOT $5::boolean OR b.created_at<=clock_timestamp()-interval '8 minutes')
				AND (j.status='QUEUED' OR (j.status='RUNNING' AND j.lease_until<=clock_timestamp()
					AND j.snapshot->'_execution' IS NULL))
			ORDER BY b.created_at,j.vendor LIMIT 1 FOR UPDATE OF j SKIP LOCKED
		) UPDATE model_catalog.capture_jobs j SET status='RUNNING',attempt=$2,
			summary=CASE WHEN j.snapshot ? '_firstFailure' THEN '自动重抓中' ELSE '' END,
			lease_until=clock_timestamp()+interval '30 seconds'
		FROM next WHERE (j.batch_id,j.vendor)=(next.batch_id,next.vendor)
		RETURNING j.batch_id::text,j.vendor,next.scope,to_json(j.model_ids),next.onboarding,j.snapshot->'_inventory'`,
			captureJSON(ids), job.Attempt, options.supportsVendorSources, options.dispatch, options.expiredOnly).
			Scan(&job.BatchID, &job.Vendor, &scope, &models, &vendorSource, &inventory)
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
		if job.Scope.Kind == "all" && len(inventory) > 0 {
			if err = json.Unmarshal(inventory, &job.inventory); err != nil {
				return nil, err
			}
		}
		if len(vendorSource) > 0 {
			if err = json.Unmarshal(vendorSource, &job.VendorSource); err != nil {
				return nil, err
			}
		}
		if job.Scope.Kind == "vendors" || job.Scope.Kind == "discover" {
			var previous []byte
			err = tx.QueryRowContext(ctx, `WITH prior AS (
				SELECT j.batch_id FROM model_catalog.capture_jobs j
				JOIN model_catalog.capture_batches b ON b.id=j.batch_id
				WHERE j.vendor=$1 AND j.status IN ('SUCCEEDED','PARTIAL') AND b.scope->>'kind' IN ('vendors','discover')
				AND EXISTS (SELECT 1 FROM model_catalog.capture_candidates observed
					WHERE observed.batch_id=j.batch_id AND observed.vendor=j.vendor AND observed.native_id<>'')
				ORDER BY j.finished_at DESC NULLS LAST,b.created_at DESC LIMIT 1
			) SELECT json_agg(DISTINCT c.native_id ORDER BY c.native_id)
				FROM prior p JOIN model_catalog.capture_candidates c ON c.batch_id=p.batch_id
				WHERE c.vendor=$1 AND c.native_id<>''`, job.Vendor).Scan(&previous)
			if err != nil {
				return nil, err
			}
			if len(previous) > 0 {
				if err = json.Unmarshal(previous, &job.PreviousModelIDs); err != nil {
					return nil, err
				}
			}
		}
		return &job, nil
	})
	if err == nil && job != nil && job.Scope.Kind == "model" {
		// The lease is already committed. Optional hints must never invalidate a claim.
		job.TargetModel = s.captureModelHint(ctx, job.Scope.ModelID, job.Vendor)
	}
	if err == nil && job != nil && len(job.inventory) > 0 {
		job.TargetModels = s.captureInventoryHints(ctx, job)
	}
	// An unavailable baseline is different from an empty catalog. Never narrow a discovery
	// job to the formal IDs or hold the claim transaction open while reading optional hints.
	if err == nil && job != nil && (job.Scope.Kind == "discover" || job.Scope.Kind == "vendors" || job.Scope.Kind == "prices") {
		hints, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		vendors := registry
		if job.VendorSource != nil {
			vendors, _ = captureVendors(hints, s.db)
		}
		for _, vendor := range vendors {
			if vendor.ID != job.Vendor {
				continue
			}
			if targets, readErr := captureTargetList(hints, s.db, ""); readErr == nil {
				if ids, idErr := captureTargetModelIDs(hints, s.db, vendor, targets); idErr == nil {
					job.FormalModelIDs = &ids
				}
			}
			break
		}
	}
	if err == nil && job != nil && job.Scope.Kind != "trial" {
		ids := job.ModelIDs
		if job.FormalModelIDs != nil {
			ids = *job.FormalModelIDs
		}
		if len(ids) > 0 {
			hints, cancel := context.WithTimeout(ctx, 2*time.Second)
			job.GapHints = s.captureGapHints(hints, job.Vendor, ids)
			cancel()
		}
	}
	return job, err
}

// Send only missing field names. Optional hints never affect the lease or official model writes.
func (s captureStore) captureGapHints(ctx context.Context, vendor string, ids []string) []captureGapHint {
	rows, err := s.db.QueryContext(ctx, `SELECT coalesce(i.native_id,m.official_id), coalesce(m.model_type,''),
		jsonb_build_object('input',cardinality(m.input_modalities),'output',cardinality(m.output_modalities),
			'capacity',m.capacity,'abilities',m.abilities,'prices',m.price_items,'api',m.api_access,'lifecycle',m.lifecycle)
		FROM public.standard_model m LEFT JOIN model_catalog.capture_identities i ON i.standard_model_id=m.id AND i.vendor=$1
		JOIN model_catalog.capture_vendors v ON v.id=$1
		WHERE (i.native_id IS NOT NULL OR lower(m.company) IN (SELECT lower(company) FROM unnest(v.companies) AS company))
			AND coalesce(i.native_id,m.official_id) IN (SELECT jsonb_array_elements_text($2::jsonb))`, vendor, captureJSON(ids))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var result []captureGapHint
	for rows.Next() {
		var h captureGapHint
		var raw []byte
		if rows.Scan(&h.OfficialID, &h.ModelType, &raw) != nil {
			return nil
		}
		if h.MissingFields = captureMissingFields(h.ModelType, raw); len(h.MissingFields) > 0 {
			result = append(result, h)
		}
	}
	return result
}

func captureMissingFields(kind string, raw []byte) []string {
	var data map[string]json.RawMessage
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	var gaps []string
	if kind == "" {
		gaps = append(gaps, "model_type")
	}
	for _, pair := range [][2]string{{"input", "input_modalities"}, {"output", "output_modalities"}, {"abilities", "abilities"}, {"prices", "price_items"}, {"api", "api_access"}, {"lifecycle", "lifecycle"}} {
		switch string(data[pair[0]]) {
		case "", "0", "[]", "{}", "null":
			gaps = append(gaps, pair[1])
		}
	}
	if kind == "TEXT" || kind == "LLM" || kind == "MULTIMODAL" {
		var facts []supply.OfficialFact
		_ = json.Unmarshal(data["capacity"], &facts)
		for _, key := range []string{"context_length", "max_input", "max_output"} {
			if !slices.ContainsFunc(facts, func(f supply.OfficialFact) bool { return f.Key == key && f.Value != "" }) {
				gaps = append(gaps, "capacity."+key)
			}
		}
	} else if kind != "" && (string(data["capacity"]) == "[]" || string(data["capacity"]) == "{}" || string(data["capacity"]) == "null") {
		gaps = append(gaps, "capacity")
	}
	return gaps
}

func (s captureStore) captureModelHint(ctx context.Context, modelID, vendor string) *captureTargetModel {
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	var target captureTargetModel
	var sources, nativeIDs []byte
	err := s.db.QueryRowContext(ctx, `SELECT m.name,m.company,m.official_id,coalesce(m.model_type,''),m.sources,
		(SELECT json_agg(i.native_id ORDER BY i.native_id) FROM model_catalog.capture_identities i
		 WHERE i.vendor=$2 AND i.standard_model_id=m.id AND i.native_id<>'')
		FROM public.standard_model m WHERE m.id=$1`, modelID, vendor).
		Scan(&target.Name, &target.Company, &target.OfficialID, &target.ModelType, &sources, &nativeIDs)
	if err != nil {
		return nil
	}
	if len(nativeIDs) > 0 {
		if err := json.Unmarshal(nativeIDs, &target.NativeIDs); err != nil {
			return nil
		}
	}
	target.Sources = captureModelSources(sources)
	return &target
}

func captureModelSources(raw []byte) []captureTargetSource {
	var sources []supply.Source
	if json.Unmarshal(raw, &sources) != nil {
		return nil
	}
	var result []captureTargetSource
	for _, source := range sources {
		switch source.Kind {
		case "OFFICIAL_SITE", "OFFICIAL_DOCS", "OFFICIAL_PRICING":
			// Keep only public HTTPS links. Query strings and fragments can carry secrets.
			if captureTrialURL(source.URL) && !strings.ContainsAny(source.URL, "?#") {
				result = append(result, captureTargetSource{Kind: source.Kind, URL: source.URL})
			}
		}
	}
	return result
}

type captureIdentity struct {
	target *captureTarget
	reason string
}

// An independently documented model ID can be new even when an existing
// ID starts with the same release family name.
func captureDocumentedNativeID(observation captureObservedModel) bool {
	return captureDocumentedSource(observation, nil)
}

func captureDocumentedSource(observation captureObservedModel, sources map[string]bool) bool {
	native := observation.NativeID
	if native == "" || observation.Data.OfficialID != native {
		return false
	}
	documented := false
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
				if sources == nil {
					return true
				}
				if _, err := time.Parse(time.RFC3339, proof.ObservedAt); err == nil {
					sources[proof.SourceURL] = true
					documented = true
				}
				break
			}
		}
	}
	return documented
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
	var crossVendorConflict string
	var sameCanonicalID, relatedID bool
	name := strings.TrimSpace(observation.Data.Name)
	if name == "" {
		name = strings.TrimSpace(observation.ModelName)
	}
	slashPart := func(value string) string {
		prefix, rest, ok := strings.Cut(value, "/")
		if ok && (strings.EqualFold(prefix, vendor.ID) || slices.ContainsFunc(vendor.Namespaces, func(x string) bool { return strings.EqualFold(prefix, x) })) {
			return rest
		}
		return value
	}
	for _, target := range targets {
		if !captureVendorCompany(vendor, target.company) {
			if crossVendorConflict == "" {
				switch {
				case strings.EqualFold(strings.TrimSpace(target.officialID), strings.TrimSpace(native)):
					crossVendorConflict = fmt.Sprintf("其他厂商「%s」的模型「%s」（%s）已使用同一官方 ID", target.company, target.name, target.officialID)
				case name != "" && strings.EqualFold(strings.TrimSpace(target.name), name):
					crossVendorConflict = fmt.Sprintf("其他厂商「%s」的模型「%s」（%s）已使用同一名称", target.company, target.name, target.officialID)
				}
			}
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
	case crossVendorConflict != "":
		return captureIdentity{reason: crossVendorConflict}, nil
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

// Reuse a review only when the entire comparison, including evidence and pricing
// conditions, is identical. A changed formal revision always requires a new review.
func captureReviewHash(profile captureProfile) string {
	parts := []string{profile.BssID, fmt.Sprint(profile.Revision), profile.DisplayName}
	for _, fields := range [][]captureField{profile.Fields, profile.ContextFields} {
		part := make([]string, 0, len(fields))
		for _, f := range fields {
			f.Candidate.ObservedAt = ""
			if f.Current != nil {
				current := *f.Current
				current.ObservedAt = ""
				f.Current = &current
			}
			part = append(part, captureJSON(f))
		}
		slices.Sort(part)
		parts = append(parts, captureJSON(part))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(captureJSON(parts))))
}

type priorCaptureReview struct {
	id, hash string
}

func (s captureStore) priorReviews(ctx context.Context, vendor string) map[string]priorCaptureReview {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Load only the most recent observation for each ID. Historical batches retain
	// their own observations even when they share an outstanding decision.
	rows, err := s.db.QueryContext(ctx, `WITH latest AS (
		SELECT DISTINCT ON (c.native_id) c.id,c.native_id FROM model_catalog.capture_candidates c
		JOIN model_catalog.capture_batches b ON b.id=c.batch_id WHERE c.vendor=$1 AND c.native_id<>''
		ORDER BY c.native_id,b.created_at DESC,c.id DESC
	) SELECT l.native_id, original.id::text, c.profile->>'reviewHash' FROM latest l
	JOIN model_catalog.capture_candidates c ON c.id=l.id
	JOIN model_catalog.capture_candidates original ON original.id=coalesce((c.profile->>'reviewOf')::uuid,c.id)
	WHERE original.vendor=$1 AND original.native_id=l.native_id AND original.status IN ('pending','partial','rejected','approved')
	AND original.profile->>'reviewHash'=c.profile->>'reviewHash'`, vendor)
	if err != nil {
		return nil
	}
	defer rows.Close()
	prior := map[string]priorCaptureReview{}
	for rows.Next() {
		var native string
		var item priorCaptureReview
		if rows.Scan(&native, &item.id, &item.hash) != nil {
			return nil
		}
		prior[native] = item
	}
	return prior
}

type captureJobReceipt struct {
	attempt, state, digest, firstDigest string
	manualAll                           bool
	modelIDs                            []string
	inventory                           map[string]string
}

// Both digests cover the complete payload, including the attempt. A lost first
// response can be replayed even after another worker has claimed the retry.
func (r captureJobReceipt) replay(attempt, digest string) (bool, error) {
	if r.firstDigest == digest {
		return true, nil
	}
	if r.attempt != attempt {
		return false, errCaptureStale
	}
	if r.state == "RUNNING" {
		return false, nil
	}
	if r.digest != digest {
		return false, errCaptureStale
	}
	return true, nil
}

// Lock the batch before checking for unfinished jobs in a separate statement:
// concurrent last deliveries must see each other's commits under READ COMMITTED.
// The reset commits with the last delivery, so polling never sees a finished
// batch between rounds. Only the server may write the _firstFailure marker.
func captureRetryFailedVendors(ctx context.Context, tx *sql.Tx, batchID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT id FROM model_catalog.capture_batches WHERE id=$1 FOR NO KEY UPDATE`, batchID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE model_catalog.capture_jobs j SET
		status='QUEUED',attempt=NULL,lease_until=NULL,finished_at=NULL,result_digest=NULL,
		summary=concat_ws(' · ','等待自动重抓',nullif(j.summary,'')),
		snapshot=jsonb_build_object('_firstFailure',jsonb_strip_nulls(jsonb_build_object(
			'digest',j.result_digest,'summary',j.summary,'failure',j.snapshot->'failure','sourceGaps',j.snapshot->'sourceGaps')))
			|| CASE WHEN j.snapshot ? '_inventory' THEN jsonb_build_object(
				'_inventory',j.snapshot->'_inventory','_coverage',(j.snapshot->'_coverage') || '{"failed":0}'::jsonb)
				ELSE '{}'::jsonb END
		WHERE j.batch_id=$1 AND j.status='FAILED' AND j.result_digest IS NOT NULL
		AND j.snapshot->'_firstFailure' IS NULL
		AND j.snapshot#>'{failure,retryable}' IS DISTINCT FROM 'false'::jsonb
		AND NOT EXISTS (SELECT 1 FROM model_catalog.capture_candidates c
			WHERE (c.batch_id,c.vendor)=(j.batch_id,j.vendor))
		AND NOT EXISTS (SELECT 1 FROM model_catalog.capture_jobs pending
			WHERE pending.batch_id=$1 AND pending.status IN ('QUEUED','RUNNING'))`, batchID)
	return err
}

func (s captureStore) deliver(ctx context.Context, d captureDelivery) error {
	if d.Status == "ENRICHING" && captureUUID(d.BatchID) && captureUUID(d.Attempt) && d.Vendor != "" && len(d.Models) == 0 {
		result, err := s.db.ExecContext(ctx, `UPDATE model_catalog.capture_jobs SET summary=$4
			WHERE batch_id=$1 AND vendor=$2 AND attempt=$3 AND status='RUNNING'`, d.BatchID, d.Vendor, d.Attempt, "补采中 · "+d.Summary)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return errCaptureStale
		}
		return nil
	}
	if !captureUUID(d.BatchID) || !captureUUID(d.Attempt) || d.Vendor == "" ||
		!slices.Contains([]string{"SUCCEEDED", "PARTIAL", "FAILED"}, d.Status) {
		return errCaptureInvalid
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(captureJSON(d))))
	readJob := func(db captureSQL, lock bool) (captureVendor, captureScope, captureJobReceipt, error) {
		var v captureVendor
		var scope captureScope
		var receipt captureJobReceipt
		var cj, nj, sj, ids, inventory []byte
		var onboarding []byte
		query := `SELECT v.id,v.label,to_json(v.companies),to_json(v.namespaces),b.scope,coalesce(j.attempt::text,''),j.status,
			coalesce(j.result_digest,''),coalesce(j.snapshot#>>'{_firstFailure,digest}',''),
			b.source='manual' AND b.scope->>'kind'='all',to_json(j.model_ids),j.snapshot->'_inventory',v.onboarding
			FROM model_catalog.capture_jobs j JOIN model_catalog.capture_vendors v ON v.id=j.vendor
			JOIN model_catalog.capture_batches b ON b.id=j.batch_id WHERE j.batch_id=$1 AND j.vendor=$2`
		if lock {
			query += " FOR UPDATE OF j"
		}
		err := db.QueryRowContext(ctx, query, d.BatchID, d.Vendor).Scan(&v.ID, &v.Label, &cj, &nj, &sj,
			&receipt.attempt, &receipt.state, &receipt.digest, &receipt.firstDigest, &receipt.manualAll, &ids, &inventory, &onboarding)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				err = errCaptureNotFound
			}
			return v, scope, receipt, err
		}
		if len(onboarding) > 0 {
			if err = json.Unmarshal(onboarding, &v.onboarding); err != nil {
				return v, scope, receipt, err
			}
		}
		if receipt.manualAll {
			if err = json.Unmarshal(ids, &receipt.modelIDs); err != nil {
				return v, scope, receipt, err
			}
			if len(inventory) > 0 {
				if err = json.Unmarshal(inventory, &receipt.inventory); err != nil {
					return v, scope, receipt, err
				}
			}
		}
		for _, pair := range []struct {
			raw []byte
			dst any
		}{{cj, &v.Companies}, {nj, &v.Namespaces}, {sj, &scope}} {
			if err = json.Unmarshal(pair.raw, pair.dst); err != nil {
				return v, scope, receipt, err
			}
		}
		return v, scope, receipt, nil
	}
	v, scope, receipt, err := readJob(s.db, false)
	if err != nil {
		return err
	}
	if replay, err := receipt.replay(d.Attempt, digest); err != nil || replay {
		return err
	}
	if v.onboarding != nil {
		region := v.onboarding.PriceRegion
		if scope.Kind == "trial" {
			region = capturePrepareTrial(&d, *v.onboarding)
		}
		for i := range d.Models {
			captureRegionPrices(&d.Models[i], region)
		}
	}
	var prior map[string]priorCaptureReview
	if len(d.Models) > 0 && scope.Kind != "trial" {
		prior = s.priorReviews(ctx, d.Vendor)
	}
	targets, readErr := captureTargetList(ctx, s.db, "")
	models := make([]captureProfile, 0, len(d.Models))
	requested := map[string]bool{}
	for _, native := range receipt.modelIDs {
		requested[native] = true
	}
	matched := map[string]bool{}
	nativeCount := map[string]int{}
	for _, observed := range d.Models {
		nativeCount[observed.NativeID]++
	}
	for _, observed := range d.Models {
		if receipt.manualAll && (!requested[observed.NativeID] || nativeCount[observed.NativeID] != 1 || !captureInventoryIdentity(observed)) {
			continue
		}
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
		if receipt.manualAll {
			// Legacy jobs have model_ids but no frozen native-to-formal binding.
			if profile.BssID == "" || (receipt.inventory != nil && receipt.inventory[observed.NativeID] != profile.BssID) {
				continue
			}
			matched[profile.BssID] = true
		}
		if scope.Kind == "prices" {
			captureKeepPrices(&profile)
		}
		if len(profile.Fields) > 0 && observed.NativeID != "" && nativeCount[observed.NativeID] == 1 && readErr == nil {
			profile.ReviewHash = captureReviewHash(profile)
			if last := prior[observed.NativeID]; last.hash == profile.ReviewHash {
				profile.ReviewOf = last.id
			}
		}
		models = append(models, profile)
	}
	if scope.Kind == "prices" {
		d.Snapshot = capturePriceSnapshot(d.Snapshot, v, models, targets, d.Status)
	}
	var coverage *captureCoverage
	if receipt.inventory != nil {
		coverage = &captureCoverage{Target: len(slices.Compact(slices.Sorted(maps.Values(receipt.inventory)))), Succeeded: len(matched)}
		if d.Status == "FAILED" {
			coverage.Failed = coverage.Target - coverage.Succeeded
		} else {
			coverage.Unmatched = coverage.Target - coverage.Succeeded
			if coverage.Unmatched > 0 {
				d.Status = "PARTIAL"
			}
		}
	}
	_, err = captureTransaction(ctx, s.db, func(tx *sql.Tx) (bool, error) {
		_, _, current, err := readJob(tx, true)
		if err != nil {
			return false, err
		}
		if replay, err := current.replay(d.Attempt, digest); err != nil || replay {
			return false, err
		}
		if receipt.manualAll != current.manualAll || !slices.Equal(receipt.modelIDs, current.modelIDs) || !maps.Equal(receipt.inventory, current.inventory) {
			return false, errCaptureStale
		}
		changed, reused := 0, 0
		for _, profile := range models {
			state := "observed"
			if profile.ReviewOf != "" {
				reused++
			} else if len(profile.Fields) > 0 {
				state = "pending"
				if profile.BssID != "" {
					changed++
				}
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
		if current.firstDigest != "" {
			d.Summary = strings.TrimSuffix("自动重抓 · "+d.Summary, " · ")
		}
		if _, err = tx.ExecContext(ctx, `WITH incoming AS (
			SELECT CASE WHEN jsonb_typeof($5::jsonb)='object' THEN $5::jsonb - '_firstFailure' - '_inventory' - '_coverage' - '_execution' ELSE '{}'::jsonb END AS data
		) UPDATE model_catalog.capture_jobs j SET status=$3,summary=$4,finished_at=clock_timestamp(),lease_until=NULL,
			snapshot=CASE WHEN jsonb_typeof(data->'progress')='object'
				THEN jsonb_set(data,'{progress}',(data->'progress') || jsonb_build_object('changed',$7::int,'reused',$8::int))
				ELSE data END || CASE WHEN j.snapshot ? '_firstFailure'
				THEN jsonb_build_object('_firstFailure',j.snapshot->'_firstFailure') ELSE '{}'::jsonb END
				|| CASE WHEN $9::jsonb <> 'null'::jsonb THEN jsonb_build_object(
					'_inventory',j.snapshot->'_inventory','_coverage',$9::jsonb) ELSE '{}'::jsonb END,
			result_digest=$6 FROM incoming
			WHERE batch_id=$1 AND vendor=$2`, d.BatchID, d.Vendor, d.Status, d.Summary, captureJSON(d.Snapshot), digest, changed, reused, captureJSON(coverage)); err != nil {
			return false, fmt.Errorf("save vendor result: %w", err)
		}
		if current.firstDigest == "" && slices.Contains([]string{"all", "discover", "vendors", "prices"}, scope.Kind) {
			if err = captureRetryFailedVendors(ctx, tx, d.BatchID); err != nil {
				return false, fmt.Errorf("retry failed vendors: %w", err)
			}
		}
		return true, nil
	})
	return err
}
