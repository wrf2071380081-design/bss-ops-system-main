package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"model_bss/internal/domain/auth"
)

var errCatalogForbidden = errors.New("CATALOG_FORBIDDEN")
var errCatalogStale = errors.New("STALE_CATALOG_REVIEW")

type CatalogBusinessStore struct{ db *sql.DB }

func NewCatalogBusinessStore(db *sql.DB) *CatalogBusinessStore { return &CatalogBusinessStore{db: db} }

type catalogCommand struct {
	SchemaVersion string `json:"schemaVersion"`
	Operation     string `json:"operation"`
	Vendor        string `json:"vendor"`
	RunID         string `json:"runId"`
	Key           string `json:"key"`
	StaffID       string `json:"staffId,omitempty"`
}

type catalogActor struct{ staff int64 }

type catalogRun struct {
	ID       string          `json:"id"`
	Trigger  string          `json:"trigger"`
	Status   string          `json:"status"`
	Started  time.Time       `json:"startedAt"`
	Finished *time.Time      `json:"finishedAt,omitempty"`
	Error    *string         `json:"error,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Scope    string          `json:"-"`
	Owner    int64           `json:"-"`
}

func catalogVisible(scope string, owner, actor int64) bool {
	return scope == "platform" || ((scope == "manual" || scope == "personal") && owner == actor)
}
func hasCatalogPerm(p []string, value string) bool {
	for _, v := range p {
		if v == value {
			return true
		}
	}
	return false
}

func captureLegacyRead(operation string) bool {
	switch operation {
	case "status", "request", "baseline", "draft-list", "evidence-read", "plans-list":
		return true
	default:
		return false
	}
}

// Historical Agent requests use a POST envelope, but can only read existing data.
func registerCatalogBusiness(r *gin.Engine, store *CatalogBusinessStore, sessions auth.SessionReader, secret string) {
	if store == nil || sessions == nil || len(secret) < 32 {
		return
	}
	r.POST("/api/agent/catalog/business", captureServiceAuth(secret), func(c *gin.Context) {
		var q catalogCommand
		if captureDecode(c, &q, 128<<10) != nil || q.SchemaVersion != "catalog-business.v1" {
			c.JSON(400, gin.H{"error": "CATALOG_REQUEST_INVALID"})
			return
		}
		if !captureLegacyRead(q.Operation) {
			c.JSON(http.StatusConflict, gin.H{"error": "CATALOG_LEGACY_READ_ONLY"})
			return
		}
		actor := catalogActor{}
		if token := c.GetHeader("X-BSS-Employee-Token"); token != "" {
			h := sha256.Sum256([]byte(token))
			s, err := sessions.FindSessionByTokenHash(c.Request.Context(), hex.EncodeToString(h[:]))
			if err != nil || s == nil || s.Revoked || time.Now().After(s.ExpiresAt) || s.Snapshot == nil || s.Snapshot.PortalType != "INTERNAL" || s.Snapshot.OperatorType != "STAFF" || s.Snapshot.StaffID <= 0 {
				c.Status(403)
				return
			}
			snap := s.Snapshot
			if !hasCatalogPerm(snap.Perms, "M1:V") && q.Operation != "plans-list" {
				c.Status(403)
				return
			}
			actor.staff = snap.StaffID
			if q.StaffID != "" && q.StaffID != strconv.FormatInt(actor.staff, 10) {
				c.Status(403)
				return
			}
		} else if q.StaffID != "" {
			c.Status(403)
			return
		}
		out, err := store.execute(c.Request.Context(), q, actor)
		if err != nil {
			status := 503
			code := "CATALOG_BUSINESS_UNAVAILABLE"
			if errors.Is(err, errCatalogForbidden) {
				status = 403
				code = err.Error()
			}
			if errors.Is(err, errCatalogStale) {
				status = 409
				code = err.Error()
			}
			c.JSON(status, gin.H{"error": code})
			return
		}
		c.JSON(200, out)
	})
}

const catalogRunColumns = "id,trigger,status,started_at,finished_at,error,result,scope,owner_staff_id"

func scanCatalogRun(row interface{ Scan(...any) error }) (*catalogRun, error) {
	var x catalogRun
	var result []byte
	err := row.Scan(&x.ID, &x.Trigger, &x.Status, &x.Started, &x.Finished, &x.Error, &result, &x.Scope, &x.Owner)
	x.Result = result
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &x, err
}
func (s *CatalogBusinessStore) run(ctx context.Context, id string, vendor string) (*catalogRun, error) {
	return scanCatalogRun(s.db.QueryRowContext(ctx, "SELECT "+catalogRunColumns+" FROM model_catalog.runs WHERE id=$1 AND vendor=$2", id, vendor))
}
func catalogModels(raw json.RawMessage) []map[string]any {
	var r struct {
		Models []map[string]any `json:"models"`
	}
	_ = json.Unmarshal(raw, &r)
	return r.Models
}
func (s *CatalogBusinessStore) execute(ctx context.Context, q catalogCommand, a catalogActor) (any, error) {
	switch q.Operation {
	case "plans-list":
		return s.plans(ctx, a)
	case "evidence-read":
		var raw json.RawMessage
		err := s.db.QueryRowContext(ctx, "SELECT to_jsonb(e) FROM model_catalog.evidence e WHERE evidence_id=$1", q.Key).Scan(&raw)
		return raw, err
	}
	if !hasCatalogPerm([]string{"deepseek", "openai", "google", "aliyun", "zhipu", "anthropic"}, q.Vendor) {
		return nil, errCatalogForbidden
	}
	switch q.Operation {
	case "status":
		return s.status(ctx, q, a)
	case "request":
		if a.staff == 0 {
			return nil, errCatalogForbidden
		}
		var id string
		e := s.db.QueryRowContext(ctx, "SELECT run_id FROM model_catalog.requests WHERE vendor=$1 AND request_key=$2", q.Vendor, "manual:"+strconv.FormatInt(a.staff, 10)+":"+q.Key).Scan(&id)
		if errors.Is(e, sql.ErrNoRows) {
			return gin.H{"id": nil}, nil
		}
		return gin.H{"id": id}, e
	case "baseline":
		return s.baseline(ctx, q, a)
	case "draft-list":
		return s.drafts(ctx, q, a)
	}
	return nil, errCatalogForbidden
}

func (s *CatalogBusinessStore) status(ctx context.Context, q catalogCommand, a catalogActor) (any, error) {
	var r *catalogRun
	var err error
	if q.RunID != "" {
		r, err = s.run(ctx, q.RunID, q.Vendor)
	} else {
		r, err = scanCatalogRun(s.db.QueryRowContext(ctx, "SELECT "+catalogRunColumns+` FROM model_catalog.runs WHERE vendor=$1 AND ($2::bigint=0 OR scope='platform' OR owner_staff_id=$2) ORDER BY started_at DESC,id DESC LIMIT 1`, q.Vendor, a.staff))
	}
	if err != nil {
		return nil, err
	}
	empty := gin.H{"latestAttempt": nil, "lastSuccess": nil, "platformAttempt": nil, "pendingModelIds": []string{}, "publishedModels": []any{}, "canReview": false, "reviewCounts": gin.H{}}
	if r == nil {
		return empty, nil
	}
	if a.staff != 0 && !catalogVisible(r.Scope, r.Owner, a.staff) {
		return nil, errCatalogForbidden
	}
	pending := []string{}
	counts := map[string]int{}
	decided := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, "SELECT model_id,decision FROM model_catalog.decisions WHERE run_id=$1", r.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, d string
		if err = rows.Scan(&id, &d); err != nil {
			rows.Close()
			return nil, err
		}
		decided[id] = true
		counts[d]++
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, m := range catalogModels(r.Result) {
		id, _ := m["id"].(string)
		if id != "" && m["status"] != "NOT_OBSERVED" && !decided[id] {
			pending = append(pending, id)
		}
	}
	published := []any{}
	pr, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON(d.model_id) d.published_model FROM model_catalog.decisions d JOIN model_catalog.runs r ON r.id=d.run_id WHERE r.vendor=$1 AND d.decision='APPROVED' AND ($2::bigint=0 OR r.scope='platform' OR r.owner_staff_id=$2) ORDER BY d.model_id,d.approved_at DESC`, q.Vendor, a.staff)
	if err != nil {
		return nil, err
	}
	for pr.Next() {
		var v json.RawMessage
		if err = pr.Scan(&v); err != nil {
			pr.Close()
			return nil, err
		}
		published = append(published, v)
	}
	err = pr.Err()
	pr.Close()
	if err != nil {
		return nil, err
	}
	out := gin.H{"latestAttempt": r, "lastSuccess": nil, "platformAttempt": nil, "pendingModelIds": pending, "publishedModels": published, "canReview": false, "reviewCounts": counts}
	if r.Status == "SUCCEEDED" {
		out["lastSuccess"] = r
	}
	if a.staff == 0 {
		last, e := scanCatalogRun(s.db.QueryRowContext(ctx, "SELECT "+catalogRunColumns+" FROM model_catalog.runs WHERE vendor=$1 AND status='SUCCEEDED' ORDER BY started_at DESC,id DESC LIMIT 1", q.Vendor))
		if e != nil {
			return nil, e
		}
		out["lastSuccess"] = last
	}
	return out, nil
}
func (s *CatalogBusinessStore) baseline(ctx context.Context, q catalogCommand, a catalogActor) (any, error) {
	r, err := s.run(ctx, q.RunID, q.Vendor)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, nil
	}
	if a.staff != 0 && !catalogVisible(r.Scope, r.Owner, a.staff) {
		return nil, errCatalogForbidden
	}
	var id, scope string
	var owner int64
	var at time.Time
	var raw json.RawMessage
	// Respect a recorded baseline, including an explicitly empty one. Older
	// runs without a saved comparison use the same historical cutoff, read-only.
	err = s.db.QueryRowContext(ctx, `SELECT b.id,b.scope,b.owner_staff_id,b.started_at,b.result
 FROM model_catalog.runs r
 LEFT JOIN model_catalog.comparison_baselines fixed ON fixed.run_id=r.id AND fixed.staff_id=$2
 JOIN model_catalog.runs b ON b.id=CASE
  WHEN $2::bigint=0 THEN r.baseline_id
  WHEN fixed.run_id IS NOT NULL THEN fixed.baseline_id
  ELSE (SELECT prev.id FROM model_catalog.runs prev
    WHERE prev.vendor=r.vendor AND prev.status='SUCCEEDED' AND prev.finished_at<=r.started_at
     AND prev.id<>r.id AND (prev.scope='platform' OR prev.owner_staff_id=$2)
    ORDER BY (prev.owner_staff_id=$2 AND prev.scope<>'platform') DESC,prev.started_at DESC,prev.id DESC LIMIT 1)
 END
 WHERE r.id=$1 AND ($2::bigint=0 OR b.scope='platform' OR b.owner_staff_id=$2)`, q.RunID, a.staff).Scan(&id, &scope, &owner, &at, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	kind := "GLOBAL"
	if owner == a.staff && scope != "platform" {
		kind = "PERSONAL"
	}
	return gin.H{"id": id, "kind": kind, "startedAt": at, "result": raw}, nil
}
func (s *CatalogBusinessStore) drafts(ctx context.Context, q catalogCommand, a catalogActor) (any, error) {
	r, e := s.run(ctx, q.RunID, q.Vendor)
	if e != nil {
		return nil, e
	}
	if r == nil {
		return nil, errCatalogStale
	}
	if a.staff == 0 || !catalogVisible(r.Scope, r.Owner, a.staff) {
		return nil, errCatalogForbidden
	}
	var raw json.RawMessage
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(d)),'[]') FROM model_catalog.review_drafts d WHERE run_id=$1 AND staff_id=$2`, q.RunID, a.staff).Scan(&raw)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

const catalogPlanJSON = `jsonb_build_object('id',p.id,'scope',p.scope,'title',p.title,'active',p.active,'localTime',p.local_time,'recurrence',p.recurrence,'validFrom',p.valid_from,'validUntil',p.valid_until,'nextAt',p.next_at,'revision',p.revision,'vendors',p.vendors,'accountId',p.account_id,'staffId',p.staff_id,'singleton',false,'history',coalesce((SELECT jsonb_agg(jsonb_build_object('vendor',x->>'vendor','at',h.due_at,'run',x->>'runId') ORDER BY h.due_at DESC) FROM model_catalog.plan_occurrences h CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(h.result)='array' THEN h.result ELSE '[]'::jsonb END) x WHERE h.plan_id=p.id),'[]'::jsonb),'recent',coalesce((SELECT jsonb_agg(jsonb_build_object('requestId',h.request_id,'dueAt',h.due_at,'status',h.state,'result',h.result) ORDER BY h.due_at DESC) FROM (SELECT * FROM model_catalog.plan_occurrences WHERE plan_id=p.id ORDER BY due_at DESC LIMIT 5) h),'[]'::jsonb),'action','official-crawl')`

func (s *CatalogBusinessStore) plans(ctx context.Context, a catalogActor) (any, error) {
	var raw json.RawMessage
	err := s.db.QueryRowContext(ctx, "SELECT coalesce(jsonb_agg(v ORDER BY v->>'localTime',v->>'id'),'[]') FROM (SELECT "+catalogPlanJSON+` AS v FROM model_catalog.plans p WHERE p.deleted_at IS NULL AND ($1::bigint=0 OR p.scope='platform' OR p.staff_id=$1)) x`, a.staff).Scan(&raw)
	return raw, err
}
