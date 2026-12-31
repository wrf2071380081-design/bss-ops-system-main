package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	tp "model_bss/internal/domain/testplatform"
	infradb "model_bss/internal/infra/db"
	inframiddleware "model_bss/internal/infra/middleware"
	"model_bss/internal/infra/supplypg"
)

type accessLineTestStarter struct {
	tx   *sql.Tx
	last tp.CreateCommand
}

func TestAccessLineSupplyKeepsOneLineEnabled(t *testing.T) {
	db := openB3ATestDB(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var resource, oldLine, oldRevision, newLine string
	var staffID int64
	if err := tx.QueryRow(`SELECT r.id::text,l.id::text,l.revision::text,
    (SELECT staff.id FROM public.internal_staff staff
     WHERE staff.status='ACTIVE' AND staff.id IS DISTINCT FROM r.buyer_id ORDER BY staff.id LIMIT 1)
FROM public.resource r JOIN public.supplier s ON s.id=r.supplier_id AND s.status='ACTIVE'
JOIN public.resource_access_line l ON l.resource_id=r.id AND l.formal_registered AND l.deleted_at IS NULL
WHERE r.state='ADMITTED' AND r.ever_admitted AND NOT EXISTS (
    SELECT 1 FROM public.resource_access_line other WHERE other.resource_id=r.id
      AND other.formal_registered AND other.deleted_at IS NULL AND other.id<>l.id
) ORDER BY r.id LIMIT 1`).Scan(&resource, &oldLine, &oldRevision, &staffID); err != nil {
		t.Fatal(err)
	}
	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: tx}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	gormDB.Statement.ConnPool = tx
	h, err := NewResourceAccessLineHandler(supplypg.NewResourceAccessLineStore(db), nil, nil,
		base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`INSERT INTO public.resource_access_line(resource_id,name,supplier_model_id,base_url,sealed_api_key)
VALUES($1,'replacement fixture','replacement-model','https://line.example/v1',$2) RETURNING id::text`,
		resource, h.sealKey(resource, "fixture-key")).Scan(&newLine); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(inframiddleware.RequestID(), func(c *gin.Context) {
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: staffID})
		c.Request = c.Request.WithContext(infradb.WithDB(c.Request.Context(), gormDB))
	})
	router.PUT("/resources/:id/access-lines/:lineId/supply", requireSupplyInternalStaff, h.setSupply)
	update := func(line, revision string, enable, confirmed, risk bool, status int, bodyContains string) {
		t.Helper()
		path := "/resources/" + resource + "/access-lines/" + line + "/supply"
		body := fmt.Sprintf(`{"expected_revision":%q,"enable":%t,"external_confirmed":%t,"risk_acknowledged":%t}`,
			revision, enable, confirmed, risk)
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status || !strings.Contains(rec.Body.String(), bodyContains) {
			t.Fatalf("HTTP %d, want %d with %q: %s", rec.Code, status, bodyContains, rec.Body)
		}
	}
	assertEnabled := func(want int) {
		t.Helper()
		var count int
		err := tx.QueryRow(`SELECT count(*) FROM public.resource_access_line WHERE resource_id=$1
AND formal_registered AND deleted_at IS NULL`, resource).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("enabled count %d, want %d: %v", count, want, err)
		}
	}
	update(oldLine, oldRevision, false, true, false, http.StatusConflict, "先启用另一条线路")
	update(newLine, "1", true, false, false, http.StatusBadRequest, "请确认已在生产平台")
	update(newLine, "1", true, true, false, http.StatusConflict, "确认风险")
	assertEnabled(1)
	update(newLine, "1", true, true, true, http.StatusOK, `"formal_registered":true`)
	assertEnabled(2)
	update(newLine, "1", false, true, false, http.StatusConflict, "状态")
	update(oldLine, oldRevision, false, true, false, http.StatusOK, `"formal_registered":false`)
	update(newLine, "2", false, true, false, http.StatusConflict, "先启用另一条线路")
	assertEnabled(1)
	var events int
	if err := tx.QueryRow(`SELECT count(*) FROM public.operation_log WHERE entity_type='resource' AND entity_id=$1
AND created_at>=transaction_timestamp()
AND ((action='ENABLE_ACCESS_LINE' AND "after"->>'line_id'=$2)
  OR (action='DISABLE_ACCESS_LINE' AND "after"->>'line_id'=$3)) AND operator_id=$4`,
		resource, newLine, oldLine, staffID).Scan(&events); err != nil || events != 2 {
		t.Fatalf("expected both supply changes in the audit log, got %d: %v", events, err)
	}
}

func TestPendingReviewTestUsesSavedSupplierTarget(t *testing.T) {
	db := openB3ATestDB(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var resourceID string
	var rowID, reviewer int64
	if err := tx.QueryRow(`
SELECT r.id::text, sr.id,
       (SELECT staff.id FROM public.internal_staff staff WHERE staff.status='ACTIVE'
        AND staff.id IS DISTINCT FROM r.buyer_id ORDER BY staff.id LIMIT 1)
FROM public.resource r
JOIN public.supplier s ON s.id=r.supplier_id AND s.status='ACTIVE'
JOIN public.submission_row_with_config sr ON sr.resource_id=r.id
JOIN public.submission h ON h.id=sr.submission_id
WHERE r.state='PENDING_TEST' AND NOT r.ever_admitted AND h.kind='MODEL_NEW' AND h.status='PENDING_APPROVAL'
  AND sr.decision='PENDING' AND sr.row_status='PENDING'
ORDER BY sr.id DESC LIMIT 1`).Scan(&resourceID, &rowID, &reviewer); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
UPDATE public.submission_row_with_config SET supplier_model_name='review-model',
    test_base_url='https://review.example.com/v1',test_api_key_enc='review-fixture-key',
    protocols='[{"id":"openai-chat","path":"/chat"}]'::jsonb WHERE id=$1`, rowID); err != nil {
		t.Fatal(err)
	}
	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: tx}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	gormDB.Statement.ConnPool = tx
	ctx = infradb.WithDB(ctx, gormDB)
	store, err := supplypg.NewTestPlatformStore(db, "public", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	actor := strconv.FormatInt(reviewer, 10)
	target, err := store.InternalRetestResource(ctx, actor, resourceID)
	if err != nil {
		t.Fatal(err)
	}
	if target.OriginRowID != rowID || target.TargetSource != supplypg.TargetSourceRowSnapshot ||
		target.Model != "review-model" || target.BaseURL != "https://review.example.com/v1" ||
		target.SealedAPIKey != "review-fixture-key" || len(target.Protocols) != 1 || target.Protocols[0].Path != "/chat" {
		t.Fatal("pending review did not resolve the saved supplier configuration")
	}
	if _, err := tx.Exec(`UPDATE public.submission_row_with_config SET test_api_key_enc=NULL WHERE id=$1`, rowID); err != nil {
		t.Fatal(err)
	}
	if target, err = store.InternalRetestResource(ctx, actor, resourceID); target != nil || err != supply.ErrDependencyUnavailable {
		t.Fatalf("a missing pending credential must block testing without a fallback: %v", err)
	}
}

func (s *accessLineTestStarter) Start(ctx context.Context, cmd tp.CreateCommand) (*tp.StartResult, error) {
	s.last = cmd
	var job string
	err := s.tx.QueryRowContext(ctx, `
INSERT INTO public.test_job(resource_id,created_by,category,status,target_fingerprint,request_payload,access_line_id,access_line_test_current)
VALUES($1,$2,$3,'RUNNING',$4,jsonb_build_object('source',$5::text),NULLIF($6,0),$6<>0) RETURNING id::text`,
		cmd.ResourceID, cmd.ActorID, cmd.Category, cmd.TargetFingerprint, cmd.Source, cmd.AccessLineID).Scan(&job)
	return &tp.StartResult{LocalJobID: job}, err
}

func TestResourceAccessLineRequiresMatchingCompletedConnectivity(t *testing.T) {
	db := openB3ATestDB(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var resource string
	var actor, otherActor int64
	if err := tx.QueryRow(`
SELECT r.id::text, staff.id,
       (SELECT other.id FROM public.internal_staff other WHERE other.status='ACTIVE' AND other.id<>staff.id ORDER BY other.id LIMIT 1)
FROM public.resource r JOIN public.supplier s ON s.id=r.supplier_id
JOIN LATERAL (SELECT n.assignee_id FROM public.onboarding_node n
    WHERE n.flow_id=r.flow_id AND n.node_key='CONFIG' AND n.enabled ORDER BY n.id DESC LIMIT 1) tech ON true
JOIN public.internal_staff staff ON staff.id=tech.assignee_id AND staff.status='ACTIVE'
WHERE r.state='ADMITTED' AND r.ever_admitted AND s.status='ACTIVE'
  AND EXISTS (SELECT 1 FROM public.resource_access_line l WHERE l.resource_id=r.id AND l.deleted_at IS NULL)
ORDER BY r.id LIMIT 1`).Scan(&resource, &actor, &otherActor); err != nil {
		t.Fatal(err)
	}
	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: tx}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	gormDB.Statement.ConnPool = tx
	starter := &accessLineTestStarter{tx: tx}
	h, err := NewResourceAccessLineHandler(supplypg.NewResourceAccessLineStore(db), starter,
		nil, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	h.urls = devURLPolicy{}
	reportReader, err := supplypg.NewTestReportReader(db, "public", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reportReader.List(ctx, fmt.Sprint(actor), resource, 1, 10); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	operator := &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: actor}
	router.Use(func(c *gin.Context) {
		c.Set("auth.operator", operator)
	})
	router.GET("/resources/:id/access-lines", requireSupplyInternalStaff, h.list)
	router.POST("/resources/:id/access-lines/tests", requireSupplyInternalStaff, h.startTest)
	router.POST("/resources/:id/access-lines", requireSupplyInternalStaff, h.save)
	router.PATCH("/resources/:id/access-lines/:lineId", requireSupplyInternalStaff, h.update)
	router.POST("/resources/:id/access-lines/:lineId/delete", requireSupplyInternalStaff, h.remove)
	router.POST("/resources/:id/access-lines/:lineId/tests", requireSupplyInternalStaff, h.retest)
	router.POST("/resources/:id/access-lines/:lineId/copy", requireSupplyInternalStaff, h.copyField)
	path := "/resources/" + resource + "/access-lines"
	list := httptest.NewRecorder()
	router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, path, nil))
	var detail struct {
		Data struct{ List []supplypg.ResourceAccessLine }
	}
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &detail) != nil || len(detail.Data.List) == 0 {
		t.Fatalf("expected existing access lines, got HTTP %d", list.Code)
	}
	if strings.Contains(list.Body.String(), `"config_version"`) {
		t.Fatal("line list exposed a configuration version")
	}
	request := func(method, endpoint, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path+endpoint, strings.NewReader(body)).
			WithContext(infradb.WithDB(ctx, gormDB))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("status = %d, want %d, response = %s", rec.Code, status, rec.Body.String())
		}
		return rec
	}
	call := func(endpoint, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodPost, endpoint, body, status)
	}
	const fields = `"name":"后备线路","supplier_model_id":"fixture-model","base_url":"https://api.example.com/V1","api_key":"fixture-access-key","protocols":[]`
	call("", "{"+fields+"}", http.StatusBadRequest)
	rec := call("/tests", "{"+fields+"}", http.StatusOK)
	var result struct{ Data supplypg.ResourceAccessTest }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Data.JobID == "" {
		t.Fatalf("missing test job: %v", err)
	}
	job := result.Data.JobID
	saveBody := fmt.Sprintf(`{%s,"test_job_id":%q}`, fields, job)
	call("", saveBody, http.StatusConflict)
	if _, err := tx.Exec(`UPDATE public.test_job SET status='SUCCEEDED' WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`
INSERT INTO public.test_report(test_job_id,resource_id,connection_passed,source) VALUES ($1,$2,false,'INTERNAL')`, job, resource); err != nil {
		t.Fatal(err)
	}
	call("", strings.Replace(saveBody, "/V1", "/v1", 1), http.StatusConflict)
	call("", strings.Replace(saveBody, "fixture-access-key", "new-key", 1), http.StatusConflict)
	first := call("", saveBody, http.StatusOK)
	retry := call("", saveBody, http.StatusOK)
	var saved, replayed struct{ Data struct{ ID string } }
	if json.Unmarshal(first.Body.Bytes(), &saved) != nil || json.Unmarshal(retry.Body.Bytes(), &replayed) != nil ||
		saved.Data.ID == "" || saved.Data.ID != replayed.Data.ID {
		t.Fatal("retry did not return the same line")
	}
	var sealed string
	var formal bool
	if err := tx.QueryRow(`
SELECT l.sealed_api_key,l.formal_registered FROM public.test_job j
JOIN public.resource_access_line l ON l.id=j.access_line_id
WHERE j.id=$1 AND l.id=$2 AND j.access_line_test_current`, job, saved.Data.ID).Scan(&sealed, &formal); err != nil {
		t.Fatal(err)
	}
	if formal || !strings.HasPrefix(sealed, "v1:") || strings.Contains(sealed, "fixture-access-key") {
		t.Fatal("saved line was enabled or the credential was not sealed")
	}

	lineID := saved.Data.ID
	linePath := "/" + lineID
	const copyKey = `{"expected_revision":"1","field":"api_key"}`
	copied := call(linePath+"/copy", copyKey, http.StatusOK)
	var copyResult struct{ Data struct{ Value string } }
	if json.Unmarshal(copied.Body.Bytes(), &copyResult) != nil || copyResult.Data.Value != "fixture-access-key" ||
		copied.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("authorized copy did not return the selected line key with no-store")
	}
	var audited bool
	if err := tx.QueryRow(`
SELECT EXISTS (SELECT 1 FROM public.operation_log o WHERE o.entity_type='resource' AND o.entity_id=$1
  AND o.action='COPY_ACCESS_LINE_FIELD' AND o.operator_id=$2 AND o."after"=jsonb_build_object('line_id',$3::text,'field','api_key'))`,
		resource, actor, lineID).Scan(&audited); err != nil || !audited {
		t.Fatalf("copy audit must contain only the field and line: %v", err)
	}
	operator.StaffID, operator.Roles = otherActor, []string{"PLATFORM_ADMIN"}
	call(linePath+"/copy", copyKey, http.StatusForbidden)
	operator.PortalType = "SUPPLIER"
	call(linePath+"/tests", `{"expected_revision":"1"}`, http.StatusForbidden)
	call(linePath+"/copy", copyKey, http.StatusForbidden)
	operator.PortalType = "INTERNAL"
	oldTemplate := StressTemplateParams
	StressTemplateParams = map[string]any{"duration_sec": 60}
	t.Cleanup(func() { StressTemplateParams = oldTemplate })
	var otherLine int64
	if err := tx.QueryRow(`
INSERT INTO public.resource_access_line(resource_id,name,supplier_model_id,base_url,sealed_api_key,formal_registered)
VALUES ($1,'第二条测试线路','other-model','https://other.example.com/v1',$2,true) RETURNING id`,
		resource, h.sealKey(resource, "other-fixture-key")).Scan(&otherLine); err != nil {
		t.Fatal(err)
	}
	call(fmt.Sprintf("/%d/tests", otherLine), `{"expected_revision":"1","category":"stress"}`, http.StatusOK)
	if starter.last.Category != tp.CategoryStress || starter.last.AccessLineID != otherLine ||
		starter.last.Target.Model != "other-model" || starter.last.Target.BaseURL != "https://other.example.com/v1" ||
		starter.last.Target.APIKey != "other-fixture-key" || starter.last.Params["duration_sec"] != 60 {
		t.Fatal("stress test must use the selected formal line and the current template")
	}
	operator.StaffID, operator.Roles = actor, nil
	const rename = `{"name":"改名后","expected_revision":"1"}`
	request(http.MethodPatch, linePath, rename, http.StatusOK)
	request(http.MethodPatch, linePath, rename, http.StatusConflict)
	call(linePath+"/copy", copyKey, http.StatusConflict)
	var currentName string
	var testCurrent bool
	if err := tx.QueryRow(`
SELECT l.name,j.access_line_test_current FROM public.resource_access_line l
JOIN public.test_job j ON j.access_line_id=l.id
WHERE l.id=$1 AND j.id=$2`, lineID, job).Scan(&currentName, &testCurrent); err != nil || currentName != "改名后" || !testCurrent {
		t.Fatalf("renaming should update the name and retain the test result: %v", err)
	}
	const change = `{"name":"改名后","expected_revision":"2","connection":{"supplier_model_id":"fixture-model","base_url":"https://api.example.com/V2","protocols":[]}}`
	const remove = `{"expected_revision":"2"}`
	if _, err := tx.Exec(`UPDATE public.resource_access_line SET formal_registered=true WHERE id=$1`, lineID); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPatch, linePath, change, http.StatusConflict)
	call(linePath+"/delete", remove, http.StatusConflict)
	if _, err := tx.Exec(`UPDATE public.resource_access_line SET formal_registered=false WHERE id=$1`, lineID); err != nil {
		t.Fatal(err)
	}
	retest := call(linePath+"/tests", `{"expected_revision":"2"}`, http.StatusOK)
	if err := json.Unmarshal(retest.Body.Bytes(), &result); err != nil || result.Data.JobID == job {
		t.Fatalf("missing retest job: %v", err)
	}
	if starter.last.Category != tp.CategoryProtocolProbe || starter.last.Target.Model != "fixture-model" ||
		starter.last.Target.APIKey != "fixture-access-key" {
		t.Fatal("connectivity test must use the original selected line")
	}
	request(http.MethodPatch, linePath, `{"name":"测试中改名","expected_revision":"2"}`, http.StatusConflict)
	request(http.MethodPatch, linePath, change, http.StatusConflict)
	call(linePath+"/delete", remove, http.StatusConflict)
	if _, err := tx.Exec(`UPDATE public.test_job SET status='FAILED' WHERE id=$1`, result.Data.JobID); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPatch, linePath, change, http.StatusOK)
	call(linePath+"/tests", `{"expected_revision":"2"}`, http.StatusConflict)
	var currentKey, currentURL string
	if err := tx.QueryRow(`
SELECT l.sealed_api_key,l.base_url,j.access_line_test_current FROM public.resource_access_line l
JOIN public.test_job j ON j.access_line_id=l.id
WHERE l.id=$1 AND j.id=$2`, lineID, job).Scan(&currentKey, &currentURL, &testCurrent); err != nil {
		t.Fatal(err)
	}
	if currentURL != "https://api.example.com/V2" || currentKey != sealed || testCurrent {
		t.Fatal("changing the URL must update the current settings, keep the key, and invalidate the test result")
	}
	call(linePath+"/delete", `{"expected_revision":"3"}`, http.StatusOK)
	call(linePath+"/copy", `{"expected_revision":"4","field":"api_key"}`, http.StatusNotFound)
	var historyPreserved bool
	if err := tx.QueryRow(`
SELECT l.deleted_at IS NOT NULL AND EXISTS (
    SELECT 1 FROM public.test_job j JOIN public.test_report p ON p.test_job_id=j.id
    WHERE j.id=$2 AND j.access_line_id=l.id AND NOT j.access_line_test_current
) AND EXISTS (
    SELECT 1 FROM public.operation_log o WHERE o.entity_type='resource' AND o.entity_id=l.resource_id
      AND o.action='DELETE_ACCESS_LINE' AND o."after"->>'line_id'=l.id::text
)
FROM public.resource_access_line l WHERE l.id=$1`, lineID, job).Scan(&historyPreserved); err != nil || !historyPreserved {
		t.Fatalf("deleted line should keep its reports and audit history: %v", err)
	}
}

func TestAccessLineReportsKeepTheirLineAndTestSource(t *testing.T) {
	db := openB3ATestDB(t)
	ctx := context.Background()
	var resourceID, actorID string
	err := db.QueryRowContext(ctx, `
SELECT j.resource_id::text,(SELECT id::text FROM public.internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1)
FROM public.test_job j WHERE j.access_line_id IS NOT NULL
 AND j.request_payload->>'source' IN ('ACCESS_LINE_DRAFT','SUPPLIER','INTERNAL')
GROUP BY j.resource_id HAVING count(DISTINCT j.access_line_id) >= 2 ORDER BY j.resource_id LIMIT 1`).
		Scan(&resourceID, &actorID)
	if err == sql.ErrNoRows {
		t.Skip("requires an existing resource with reports from two lines")
	}
	if err != nil {
		t.Fatal(err)
	}
	reader, err := supplypg.NewTestReportReader(db, "public", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `
SELECT DISTINCT ON (line.id) j.id::text,line.name,
  CASE WHEN j.request_payload->>'source'='SUPPLIER' THEN 'SUPPLIER' ELSE 'INTERNAL' END
FROM public.test_job j JOIN public.resource_access_line line ON line.id=j.access_line_id
WHERE j.resource_id=$1 AND j.request_payload->>'source' IN ('ACCESS_LINE_DRAFT','SUPPLIER','INTERNAL')
ORDER BY line.id,j.id DESC LIMIT 2`, resourceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var jobID, lineName, source string
		if err := rows.Scan(&jobID, &lineName, &source); err != nil {
			t.Fatal(err)
		}
		report, err := reader.Get(ctx, actorID, resourceID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		if report.AccessLineName != lineName || report.Source != source || report.TestJobID != jobID {
			t.Fatalf("report for job %s did not retain its line or test source", jobID)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected two line reports, found %d", count)
	}
}
