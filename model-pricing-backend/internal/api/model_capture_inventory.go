package api

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

type captureSkipReason struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type captureInventoryPreview struct {
	Total     int                 `json:"total"`
	Locatable int                 `json:"locatable"`
	Skipped   int                 `json:"skipped"`
	Reasons   []captureSkipReason `json:"reasons"`
}

type captureCoverage struct {
	Target    int `json:"target"`
	Succeeded int `json:"succeeded"`
	Unmatched int `json:"unmatched"`
	Failed    int `json:"failed"`
}

type captureInventoryPlan struct {
	preview captureInventoryPreview
	// Each native ID is bound to the formal model selected at start, including on retries.
	jobs map[string]map[string]string
}

func captureInventoryIdentity(observed captureObservedModel) bool {
	if observed.Data.OfficialID != "" && observed.Data.OfficialID != observed.NativeID {
		return false
	}
	for _, field := range observed.Fields {
		if field.Path == "official_id" && field.Candidate.Value != "" && field.Candidate.Value != observed.NativeID {
			return false
		}
	}
	return true
}

// Preview and dispatch use the same single database snapshot. Prefer confirmed
// aliases to company matches. Do not guess when two enabled vendors tie, or
// when another formal model owns the same (vendor, native ID).
func captureInventory(ctx context.Context, db captureSQL) (captureInventoryPlan, error) {
	plan := captureInventoryPlan{jobs: map[string]map[string]string{}}
	rows, err := db.QueryContext(ctx, `WITH companies AS (
		SELECT DISTINCT v.id,v.enabled,lower(company) AS company
		FROM model_catalog.capture_vendors v,unnest(v.companies || ARRAY[v.id,v.label]) company
	), direct AS (
		SELECT m.id,v.id AS vendor,v.enabled,m.official_id,
			count(*) OVER (PARTITION BY v.id,m.official_id) AS owners
		FROM public.standard_model m JOIN companies v ON v.company=lower(m.company)
	), paths AS (
		SELECT d.id,d.vendor,d.enabled,false AS confirmed,
			CASE WHEN d.owners=1 AND i.native_id IS NULL THEN d.official_id END AS native
		FROM direct d LEFT JOIN model_catalog.capture_identities i
			ON i.vendor=d.vendor AND i.native_id=d.official_id
		UNION ALL
		SELECT i.standard_model_id,v.id,v.enabled,true,i.native_id
		FROM model_catalog.capture_identities i JOIN model_catalog.capture_vendors v ON v.id=i.vendor
		WHERE btrim(i.native_id)<>''
	), ranked AS (
		SELECT *,rank() OVER (PARTITION BY id ORDER BY enabled DESC,confirmed DESC) AS priority FROM paths
	)
	SELECT m.id::text,coalesce(m.official_id,''),count(DISTINCT r.vendor),
		coalesce(min(r.vendor),''),coalesce(bool_or(r.enabled),false),
		json_agg(r.native) FILTER (WHERE r.native IS NOT NULL)
	FROM public.standard_model m LEFT JOIN ranked r ON r.id=m.id AND r.priority=1
	GROUP BY m.id,m.official_id`)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	reasons := []captureSkipReason{
		{Code: "unregistered", Reason: "厂商未接入"},
		{Code: "disabled", Reason: "厂商未启用"},
		{Code: "missing_id", Reason: "缺少官方 ID"},
		{Code: "ambiguous", Reason: "模型映射有冲突"},
	}
	for rows.Next() {
		var id, official, vendor string
		var vendors int
		var enabled bool
		var raw []byte
		if err := rows.Scan(&id, &official, &vendors, &vendor, &enabled, &raw); err != nil {
			return plan, err
		}
		var ids []string
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &ids); err != nil {
				return plan, err
			}
			ids = slices.DeleteFunc(ids, func(native string) bool { return strings.TrimSpace(native) == "" })
		}
		plan.preview.Total++
		switch {
		case vendors == 0:
			reasons[0].Count++
		case !enabled:
			reasons[1].Count++
		case len(ids) == 0 && strings.TrimSpace(official) == "":
			reasons[2].Count++
		case vendors != 1 || len(ids) == 0:
			reasons[3].Count++
		default:
			if plan.jobs[vendor] == nil {
				plan.jobs[vendor] = map[string]string{}
			}
			for _, native := range ids {
				plan.jobs[vendor][native] = id
			}
			plan.preview.Locatable++
		}
	}
	plan.preview.Skipped = plan.preview.Total - plan.preview.Locatable
	plan.preview.Reasons = slices.DeleteFunc(reasons, func(r captureSkipReason) bool { return r.Count == 0 })
	return plan, rows.Err()
}

func captureStartInventory(ctx context.Context, db captureSQL, batch string) error {
	plan, err := captureInventory(ctx, db)
	if err != nil {
		return err
	}
	if plan.preview.Locatable == 0 {
		return errCaptureInvalid
	}
	// captureScope ignores server-only metadata on claim and request replay.
	if _, err = db.ExecContext(ctx, `UPDATE model_catalog.capture_batches
		SET scope=jsonb_set(scope,'{_inventoryPreview}',$2::jsonb) WHERE id=$1`, batch, captureJSON(plan.preview)); err != nil {
		return err
	}
	for vendor, targets := range plan.jobs {
		models := slices.Compact(slices.Sorted(maps.Values(targets)))
		coverage := captureCoverage{Target: len(models)}
		if _, err = db.ExecContext(ctx, `INSERT INTO model_catalog.capture_jobs(batch_id,vendor,model_ids,snapshot)
			VALUES($1,$2,ARRAY(SELECT jsonb_object_keys($3::jsonb) ORDER BY 1),
				jsonb_build_object('_inventory',$3::jsonb,'_coverage',$4::jsonb))`,
			batch, vendor, captureJSON(targets), captureJSON(coverage)); err != nil {
			return err
		}
	}
	return nil
}

// Fetch public hints in one optional read after the lease commits. Never send
// business IDs, unfiltered source metadata or aliases outside job.model_ids.
func (s captureStore) captureInventoryHints(ctx context.Context, job *captureJob) []captureTargetModel {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT i.key,m.name,m.company,coalesce(m.model_type,''),m.sources
		FROM jsonb_each_text($1::jsonb) i JOIN public.standard_model m ON m.id=i.value::bigint
		WHERE i.key IN (SELECT jsonb_array_elements_text($2::jsonb)) ORDER BY i.key`,
		captureJSON(job.inventory), captureJSON(job.ModelIDs))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var result []captureTargetModel
	for rows.Next() {
		var target captureTargetModel
		var sources []byte
		if rows.Scan(&target.OfficialID, &target.Name, &target.Company, &target.ModelType, &sources) != nil {
			return nil
		}
		target.Sources = captureModelSources(sources)
		result = append(result, target)
	}
	if rows.Err() != nil {
		return nil
	}
	return result
}
