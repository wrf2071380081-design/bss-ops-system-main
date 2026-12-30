package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
	infradb "model_bss/internal/infra/db"
	"model_bss/internal/infra/supplypg"
)

type configuredConnectivityStarter struct {
	db     *sql.DB
	jobs   map[string]string
	models map[string]string
	finish func(tpdomain.CreateCommand, string) error
}

func (s configuredConnectivityStarter) Start(ctx context.Context, cmd tpdomain.CreateCommand) (*tpdomain.StartResult, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `INSERT INTO test_job(resource_id, category, status, target_fingerprint)
VALUES ($1, $2, 'RUNNING', $3) RETURNING id::text`, cmd.ResourceID, cmd.Category, cmd.TargetFingerprint).Scan(&id)
	if err == nil {
		s.jobs[cmd.Target.APIKey] = id
		s.models[cmd.Target.APIKey] = cmd.Target.Model
		if s.finish != nil {
			err = s.finish(cmd, id)
		}
	}
	return &tpdomain.StartResult{LocalJobID: id, ExternalID: "fixture-" + id, Status: "RUNNING"}, err
}

type configuredInternalRetestTarget struct {
	target ResourceTestTarget
	store  *supplypg.TestPlatformStore
}

func (t *configuredInternalRetestTarget) TestTarget(context.Context, string, string) (*ResourceTestTarget, error) {
	return &t.target, nil
}

func (t *configuredInternalRetestTarget) AttachConnectivity(ctx context.Context, resourceID string, rowID int64, jobID string) error {
	return t.store.AttachInternalConnectivity(ctx, resourceID, rowID, jobID)
}

func TestConfiguredSubmissionConnectivity(t *testing.T) {
	db := openB3ATestDB(t)
	ctx := context.Background()
	var supplier, model int64
	if err := db.QueryRow(`SELECT min(id) FROM supplier`).Scan(&supplier); err != nil {
		t.Fatal(err)
	}
	// 模型**借库里一条"可读"的现成数据**，不再自己插一条裸 standard_model。
	//
	// 原因：审批链的读适配器要求模型有版本快照（standard_model_version 行，
	// 里面有 model.id / version_no），裸插一行会让 VersionNo=0 → supply.ErrReadContract，
	// 表现为「standard model read adapter returned inconsistent data」。
	// 这条用例要验的是"配置组行 + 连通性重测"，不是模型写入契约，
	// 所以借一条带快照的真实模型最省事，也不会把写入契约的细节复制进夹具。
	//
	// 条件：ACTIVE 且确有版本快照；一条都没有就说明库没灌标准模型，明确 SKIP 缺什么。
	var modelName string
	if err := db.QueryRow(`
SELECT m.id, m.name FROM public.standard_model m
 WHERE m.status='ACTIVE'
   AND EXISTS (SELECT 1 FROM public.standard_model_version v WHERE v.standard_model_id=m.id)
 ORDER BY m.id LIMIT 1`).Scan(&model, &modelName); err != nil {
		t.Skipf("库里没有带版本快照的 ACTIVE standard_model，跳过连通性用例：%v", err)
	}
	// 用例中途会把它置 INACTIVE 再改回 ACTIVE（验「停用模型提交被拦」）。
	// 借来的是真实数据，**必须兜底还原**：中途失败不能让库里留一条被停用的模型。
	t.Cleanup(func() {
		if _, err := db.Exec(`UPDATE public.standard_model SET status='ACTIVE' WHERE id=$1`, model); err != nil {
			t.Logf("restore standard_model %d status failed: %v", model, err)
		}
	})
	store, err := supplypg.NewSubmissionStore(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	first := supplypg.SubmissionRowConfigInput{
		ClientRowID: uuid.NewString(), StandardModelID: model, InterfaceModelID: "claude-fable-10.0",
		BaseURL: "https://example.test", APIKey: "fixture-key-1", Coefficient: "0", ResourceType: "官 Key",
	}
	second := first
	second.ClientRowID, second.APIKey = uuid.NewString(), "fixture-key-2"
	second.InterfaceModelID = "vendor/custom-model"
	second.ResourceType = "官转"
	second.Coefficient = "0.75"
	draftID, err := store.SaveConfiguredDraft(ctx, supplier, 0, 0, 0, "CN", "", []supplypg.SubmissionRowConfigInput{first, second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var resourceIDs []int64
		rows, err := db.Query(`SELECT resource_id FROM submission_row_with_config WHERE submission_id=$1 AND resource_id IS NOT NULL`, draftID)
		if err != nil {
			t.Error(err)
			return
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Error(err)
				break
			}
			resourceIDs = append(resourceIDs, id)
		}
		rows.Close()
		if _, err := db.Exec(`DELETE FROM submission WHERE id=$1`, draftID); err != nil {
			t.Error(err)
		}
		if _, err := db.Exec(`DELETE FROM resource WHERE id=ANY($1::bigint[])`, resourceIDs); err != nil {
			t.Error(err)
		}
	})
	starter := configuredConnectivityStarter{db: db, jobs: make(map[string]string), models: make(map[string]string)}
	handler := &supplierSubmissionHandler{svc: NewSupplierSubmissionService(store, starter, nil, false, time.Now)}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("auth.operator", &middleware.Operator{OperatorType: "SUPPLIER", OperatorID: supplier})
	})
	router.POST("/:id/tests", handler.batchTests)
	router.POST("/:id/submit", handler.submit)
	router.GET("/:id/test-progress", handler.testProgress)
	base := "/" + strconv.FormatInt(draftID, 10)
	request := func(method, path, body string, status ...int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		want := 200
		if len(status) != 0 {
			want = status[0]
		}
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec
	}
	request("POST", "/tests", `{"categories":["CONNECTIVITY"]}`)
	if starter.jobs[first.APIKey] == "" || starter.jobs[second.APIKey] == "" || starter.jobs[first.APIKey] == starter.jobs[second.APIKey] {
		t.Fatal("expected separate jobs using each row's own key")
	}
	for _, row := range []supplypg.SubmissionRowConfigInput{first, second} {
		if got := starter.models[row.APIKey]; got != row.InterfaceModelID {
			t.Errorf("target model = %q, want interface model ID %q", got, row.InterfaceModelID)
		}
	}
	reportDir := t.TempDir()
	platformStore, err := supplypg.NewTestPlatformStore(db, "public", reportDir)
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{first.APIKey, second.APIKey} {
		var resourceID string
		jobID := starter.jobs[key]
		if err := db.QueryRow(`SELECT resource_id::text FROM test_job WHERE id=$1`, jobID).Scan(&resourceID); err != nil {
			t.Fatal(err)
		}
		status, verdict, expected := "SUCCEEDED", "pass_with_warnings", "PASS"
		if i == 1 {
			status, verdict, expected = "FAILED", "fail", "FAIL"
		}
		if _, err := platformStore.CompleteJob(ctx, tpdomain.Completion{JobID: jobID, ResourceID: resourceID,
			Category: tpdomain.CategoryProtocolProbe, FinalStatus: status, Verdict: verdict, FinishedAt: time.Now(),
			ReportJSON: []byte(`{}`), Outcome: tpdomain.Outcome{ConnectivityPassed: i == 0}}); err != nil {
			t.Fatal(err)
		}
		var actual string
		var emptyProtocols bool
		if err := db.QueryRow(`SELECT connectivity_status, protocols='[]'::jsonb FROM submission_row_with_config WHERE test_job_id=$1`, jobID).
			Scan(&actual, &emptyProtocols); err != nil || actual != expected || !emptyProtocols {
			t.Fatalf("expected %s and untouched protocols, got %s (%t), error: %v", expected, actual, emptyProtocols, err)
		}
	}
	progress := request("GET", "/test-progress", "")
	if !strings.Contains(progress.Body.String(), `"verdict":"pass_with_warnings"`) {
		t.Fatalf("missing completed verdict in progress: %s", progress.Body.String())
	}
	request("POST", "/submit", `{"expected_revision":"1"}`, 409)
	previous := starter.jobs[second.APIKey]
	request("POST", "/tests", `{"categories":["CONNECTIVITY"]}`)
	jobID := starter.jobs[second.APIKey]
	if jobID == previous {
		t.Fatal("failed row was not retried")
	}
	var resourceID string
	if err := db.QueryRow(`SELECT resource_id::text FROM test_job WHERE id=$1`, jobID).Scan(&resourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformStore.CompleteJob(ctx, tpdomain.Completion{JobID: jobID, ResourceID: resourceID,
		Category: tpdomain.CategoryProtocolProbe, FinalStatus: "SUCCEEDED", Verdict: "pass", FinishedAt: time.Now(),
		ReportJSON: []byte(`{}`), Outcome: tpdomain.Outcome{ConnectivityPassed: true}}); err != nil {
		t.Fatal(err)
	}
	reports, err := supplypg.NewTestReportReader(db, "public", reportDir)
	if err != nil {
		t.Fatal(err)
	}
	page, err := reports.List(ctx, "1", resourceID, 1, 10)
	if err != nil || len(page.List) == 0 {
		t.Fatalf("read resource reports: %v", err)
	}
	access, err := supplypg.NewAccessConfigReader(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	configuration, err := access.Supplier(ctx, "1", resourceID)
	if err != nil || configuration == nil || configuration.BaseURL != second.BaseURL || !configuration.KeySet {
		t.Fatalf("read resource supplier configuration: %v", err)
	}
	draftRows, err := store.Rows(ctx, []int64{draftID})
	if err != nil || len(draftRows[draftID]) != 2 {
		t.Fatalf("read rows before changing region: %v", err)
	}
	first.ID, second.ID = draftRows[draftID][0].ID, draftRows[draftID][1].ID
	oldJobs := []string{starter.jobs[first.APIKey], starter.jobs[second.APIKey]}
	if _, err := store.SaveConfiguredDraft(ctx, supplier, 0, draftID, 1, "OVERSEAS", "", []supplypg.SubmissionRowConfigInput{first, second}); err != nil {
		t.Fatal(err)
	}
	request("POST", "/submit", `{"expected_revision":"2"}`, 409)
	request("POST", "/tests", `{"categories":["CONNECTIVITY"]}`)
	for i, row := range []supplypg.SubmissionRowConfigInput{first, second} {
		newJob := starter.jobs[row.APIKey]
		if newJob == "" || newJob == oldJobs[i] {
			t.Fatal("changing region must start a new test")
		}
		var id, region string
		var sameResource bool
		err := db.QueryRow(`
SELECT res.id::text,res.region,res.id=old_job.resource_id
FROM test_job new_job
JOIN resource res ON res.id=new_job.resource_id
JOIN test_job old_job ON old_job.id=$2
WHERE new_job.id=$1`, newJob, oldJobs[i]).Scan(&id, &region, &sameResource)
		if err != nil || region != "OVERSEAS" || !sameResource {
			t.Fatalf("retest must reuse and update the temporary resource: region=%q same=%t error=%v", region, sameResource, err)
		}
		if _, err := platformStore.CompleteJob(ctx, tpdomain.Completion{JobID: newJob, ResourceID: id,
			Category: tpdomain.CategoryProtocolProbe, FinalStatus: "SUCCEEDED", Verdict: "pass", FinishedAt: time.Now(),
			ReportJSON: []byte(`{}`), Outcome: tpdomain.Outcome{ConnectivityPassed: true}}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := db.Exec(`UPDATE standard_model SET status='INACTIVE' WHERE id=$1`, model); err != nil {
		t.Fatal(err)
	}
	blocked := request("POST", "/submit", `{"expected_revision":"2"}`, 409)
	var response struct {
		Message string
		Data    struct {
			Names []string `json:"inactive_standard_models"`
		}
	}
	if err := json.Unmarshal(blocked.Body.Bytes(), &response); err != nil ||
		!strings.Contains(response.Message, modelName+"」已停用") ||
		len(response.Data.Names) != 1 || response.Data.Names[0] != modelName {
		t.Fatalf("expected one inactive model in submit rejection: %s", blocked.Body)
	}
	if _, err := db.Exec(`UPDATE standard_model SET status='ACTIVE' WHERE id=$1`, model); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE submission_row_with_config SET resource_type=NULL WHERE id=$1`, second.ID); err != nil {
		t.Fatal(err)
	}
	blocked = request("POST", "/submit", `{"expected_revision":"2"}`, 400)
	if !strings.Contains(blocked.Body.String(), "资源类型") {
		t.Fatalf("missing resource type was not reported: %s", blocked.Body)
	}
	if _, err := db.Exec(`UPDATE submission_row_with_config SET resource_type=$2 WHERE id=$1`, second.ID, second.ResourceType); err != nil {
		t.Fatal(err)
	}
	blocked = request("POST", "/submit", `{"expected_revision":"2"}`, 400)
	if !strings.Contains(blocked.Body.String(), "供货报价倍率") {
		t.Fatalf("zero multiplier was not reported: %s", blocked.Body)
	}
	first.Coefficient = "0.7500"
	if _, err := store.SaveConfiguredDraft(ctx, supplier, 0, draftID, 2, "OVERSEAS", "", []supplypg.SubmissionRowConfigInput{first, second}); err != nil {
		t.Fatal(err)
	}
	request("POST", "/submit", `{"expected_revision":"3"}`, 400)
	first.Coefficient = "0.750"
	if _, err := store.SaveConfiguredDraft(ctx, supplier, 0, draftID, 3, "OVERSEAS", "", []supplypg.SubmissionRowConfigInput{first, second}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE submission_row_with_config SET resource_type=$2 WHERE id=$1`, second.ID, first.ResourceType); err != nil {
		t.Fatal(err)
	}
	blocked = request("POST", "/submit", `{"expected_revision":"4"}`, 400)
	if !strings.Contains(blocked.Body.String(), "本次申报有重复行") {
		t.Fatalf("same model and resource type must be rejected even with different keys: %s", blocked.Body)
	}
	if _, err := db.Exec(`UPDATE submission_row_with_config SET resource_type=$2 WHERE id=$1`, second.ID, second.ResourceType); err != nil {
		t.Fatal(err)
	}
	request("POST", "/submit", `{"expected_revision":"4"}`)
	if _, _, err := platformStore.CreateJob(ctx, tpdomain.NewJobRecord{
		Source: "SUPPLIER", ResourceID: resourceID, ActorID: strconv.FormatInt(supplier, 10), Category: tpdomain.CategoryProtocolProbe,
	}); !errors.Is(err, supply.ErrRevisionConflict) {
		t.Fatalf("a late supplier test request must not enqueue after submission: %v", err)
	}
	var resourcePrice, testJob string
	if err := db.QueryRow(`SELECT res.coefficient::text,r.test_job_id::text
FROM submission_row_with_config r JOIN resource res ON res.id=r.resource_id WHERE r.id=$1`, first.ID).
		Scan(&resourcePrice, &testJob); err != nil || resourcePrice != "0.7500" || testJob != starter.jobs[first.APIKey] {
		t.Fatalf("submit did not carry forward quote and test evidence: coefficient=%s job=%s err=%v", resourcePrice, testJob, err)
	}
	chain := NewSupplyChainRuntime(db, nil)
	approvals, err := chain.ListApprovals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, approval := range approvals {
		if approval.ID == draftID && approval.RowCount == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("submitted rows not found in the approval inbox")
	}
	var approver int64
	if err := db.QueryRow(`SELECT id FROM internal_staff WHERE status='ACTIVE' AND can_approve_supplier ORDER BY id LIMIT 1`).Scan(&approver); err != nil {
		t.Fatal(err)
	}
	verifyInternalConnectivityRetest(t, db, platformStore, starter, second, resourceID, approver)
	rows, err := store.Rows(ctx, []int64{draftID})
	if err != nil || len(rows[draftID]) != 2 {
		t.Fatalf("read approval rows: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	gormTx := &gorm.DB{Config: &gorm.Config{ConnPool: tx}}
	gormTx.Statement = &gorm.Statement{DB: gormTx, ConnPool: tx}
	var otherSubmission int64
	if err := tx.QueryRow(`INSERT INTO submission(supplier_id, kind, region, status)
VALUES ($1,'MODEL_NEW','OVERSEAS','PENDING_APPROVAL') RETURNING id`, supplier).Scan(&otherSubmission); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO submission_row_with_config
	(submission_id, standard_model_id, supplier_model_name, coefficient, supplier_id, name, client_row_id, region, resource_type)
VALUES ($1,$2,'other-model',0.75,$3,'other-model',$4,'OVERSEAS',$5)`,
		otherSubmission, model, supplier, uuid.NewString(), first.ResourceType); err != nil {
		t.Fatal(err)
	}
	notes := &submissionReviewNotes{Internal: "仅内部可见", Public: "需要补充材料"}
	reviewCtx := infradb.WithDB(ctx, gormTx)
	mixedDecisions := map[int64]bool{first.ID: true, second.ID: false}
	err = chain.ApproveVersioned(reviewCtx, draftID, 5, approver, approver, approver,
		"", uuid.NewString(), map[int64]bool{first.ID: true}, notes)
	var field *supply.FieldError
	if !errors.As(err, &field) || field.Path != "rows" {
		t.Fatalf("approval must require an explicit decision for every row: %v", err)
	}
	err = chain.ApproveVersioned(reviewCtx, draftID, 5, approver, approver, approver,
		"", uuid.NewString(), mixedDecisions, &submissionReviewNotes{Internal: notes.Internal})
	if !errors.As(err, &field) || field.Path != "public_rejection_reason" {
		t.Fatalf("partial approval must require a public rejection reason: %v", err)
	}
	err = chain.ApproveVersioned(reviewCtx, draftID, 5, approver, approver, approver,
		"", uuid.NewString(), mixedDecisions, notes)
	var conflict *supplypg.SubmissionResourceConflictsError
	if !errors.As(err, &conflict) || len(conflict.Conflicts) != 1 || !strings.Contains(err.Error(), "已有待审批申报") {
		t.Fatalf("approval must recheck other pending submissions: %v", err)
	}
	if _, err := tx.Exec(`UPDATE submission SET status='WITHDRAWN' WHERE id=$1`, otherSubmission); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE submission_row_with_config SET resource_type=$2 WHERE id=$1`, second.ID, first.ResourceType); err != nil {
		t.Fatal(err)
	}
	err = chain.ApproveVersioned(reviewCtx, draftID, 5, approver, approver, approver,
		"", uuid.NewString(), map[int64]bool{first.ID: true, second.ID: true}, notes)
	if !errors.As(err, &conflict) || len(conflict.Conflicts) != 2 {
		t.Fatalf("approval must report both duplicate rows: %v", err)
	}
	var status string
	var revision, written int
	if err := tx.QueryRow(`SELECT s.status,s.revision,
	(SELECT count(*) FROM submission_row_with_config r LEFT JOIN resource res ON res.id=r.resource_id
	 WHERE r.submission_id=s.id AND (r.decision<>'PENDING' OR res.flow_id IS NOT NULL))
FROM submission s WHERE s.id=$1`, draftID).Scan(&status, &revision, &written); err != nil ||
		status != "PENDING_APPROVAL" || revision != 5 || written != 0 {
		t.Fatalf("conflicting approval changed the draft: status=%s revision=%d writes=%d err=%v", status, revision, written, err)
	}
	if err := chain.ApproveVersioned(reviewCtx, draftID, 5, approver, approver, approver,
		"", uuid.NewString(), mixedDecisions, notes); err != nil {
		t.Fatal(err)
	}
	var approved, rejected int
	if err := tx.QueryRow(`SELECT count(*) FILTER (WHERE decision='APPROVED'),count(*) FILTER (WHERE decision='REJECTED')
FROM submission_row_with_config WHERE submission_id=$1`, draftID).Scan(&approved, &rejected); err != nil || approved != 1 || rejected != 1 {
		t.Fatalf("partial approval: approved=%d rejected=%d err=%v", approved, rejected, err)
	}
	var savedNotes submissionReviewNotes
	if err := tx.QueryRow(`SELECT internal_handling_note,public_rejection_reason FROM submission WHERE id=$1`, draftID).
		Scan(&savedNotes.Internal, &savedNotes.Public); err != nil || savedNotes != *notes {
		t.Fatalf("approval notes were not stored separately: %v", err)
	}
	if _, err := tx.Exec(`UPDATE submission SET status='PENDING_APPROVAL' WHERE id=$1 RETURNING revision`, otherSubmission); err != nil {
		t.Fatal(err)
	}
	var otherRow int64
	if err := tx.QueryRow(`SELECT id FROM submission_row_with_config WHERE submission_id=$1`, otherSubmission).Scan(&otherRow); err != nil {
		t.Fatal(err)
	}
	if err := chain.ApproveVersioned(reviewCtx, otherSubmission, 1, approver, 0, 0, "", uuid.NewString(),
		map[int64]bool{otherRow: false}, &submissionReviewNotes{Public: notes.Public}); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT status,COALESCE(internal_handling_note,''),public_rejection_reason FROM submission WHERE id=$1`, otherSubmission).
		Scan(&status, &savedNotes.Internal, &savedNotes.Public); err != nil || status != "REJECTED" || savedNotes.Internal != "" || savedNotes.Public != notes.Public {
		t.Fatalf("fully rejected submission must store only the public reason: status=%s err=%v", status, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if revision, err := store.Transition(ctx, supplier, draftID, 5, []string{"PENDING_APPROVAL"}, "WITHDRAWN", false, "", 0); err != nil || revision != 6 {
		t.Fatalf("withdrawal failed: revision=%d err=%v", revision, err)
	}
	if _, _, err := platformStore.CreateJob(ctx, tpdomain.NewJobRecord{
		Source: "INTERNAL", ResourceID: resourceID, ActorID: strconv.FormatInt(approver, 10), Category: tpdomain.CategoryProtocolProbe,
	}); !errors.Is(err, supply.ErrRevisionConflict) {
		t.Fatalf("internal test must not enqueue against a withdrawn submission: %v", err)
	}
	if _, err := store.SaveConfiguredDraft(ctx, supplier, 0, draftID, 6, "OVERSEAS", "", []supplypg.SubmissionRowConfigInput{first, second}); !errors.Is(err, supply.ErrRevisionConflict) {
		t.Fatalf("withdrawn submission must be read-only: %v", err)
	}
}

func verifyInternalConnectivityRetest(t *testing.T, db *sql.DB, platform *supplypg.TestPlatformStore,
	starter configuredConnectivityStarter, row supplypg.SubmissionRowConfigInput, resourceID string, actor int64) {
	t.Helper()
	ctx := context.Background()
	fingerprint := tpdomain.TargetFingerprint(row.StandardModelID, row.InterfaceModelID, row.BaseURL, row.APIKey,
		tpdomain.ProtocolSignatureEmpty+":OVERSEAS")
	targets := &configuredInternalRetestTarget{
		store: platform,
		target: ResourceTestTarget{
			OriginRowID: row.ID, Model: row.InterfaceModelID, BaseURL: row.BaseURL, SealedAPIKey: row.APIKey,
			TargetSource: supplypg.TargetSourceRowSnapshot, TargetFingerprint: fingerprint,
		},
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: actor})
	})
	router.POST("/resources/:id/tests", (&submissionTestHandler{starter: &starter, targets: targets}).start)
	start := func() string {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		gormTx := &gorm.DB{Config: &gorm.Config{ConnPool: tx}}
		gormTx.Statement = &gorm.Statement{ConnPool: tx}
		req := httptest.NewRequest("POST", "/resources/"+resourceID+"/tests", strings.NewReader(`{"category":"connectivity"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(infradb.WithDB(ctx, gormTx)))
		if rec.Code != 200 {
			t.Fatalf("start internal retest: %d %s", rec.Code, rec.Body)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return starter.jobs[targets.target.SealedAPIKey]
	}
	complete := func(jobID, verdict string) error {
		_, err := platform.CompleteJob(ctx, tpdomain.Completion{
			JobID: jobID, ResourceID: resourceID, Category: tpdomain.CategoryProtocolProbe,
			FinalStatus: "SUCCEEDED", Verdict: verdict, FinishedAt: time.Now(), ReportJSON: []byte(`{}`),
			Outcome: tpdomain.Outcome{ConnectivityPassed: verdict == "pass"},
		})
		return err
	}
	checkRow := func(wantJob, wantStatus string) {
		t.Helper()
		var job, status string
		err := db.QueryRow(`SELECT test_job_id::text,COALESCE(connectivity_status,'') FROM submission_row_with_config WHERE id=$1`, row.ID).
			Scan(&job, &status)
		if err != nil || job != wantJob || status != wantStatus {
			t.Fatalf("retest row = (%q, %q), want (%q, %q), error=%v", job, status, wantJob, wantStatus, err)
		}
	}
	sameTarget := targets.target
	internalJob := start()
	checkRow(internalJob, "")
	if err := complete(internalJob, "fail"); err != nil {
		t.Fatal(err)
	}
	checkRow(internalJob, "FAIL")

	targets.target.TargetSource = supplypg.TargetSourceOperatorFallback
	targets.target.SealedAPIKey = "fixture-fallback-key"
	targets.target.TargetFingerprint = "fixture-fallback-fingerprint"
	fallbackJob := start()
	if err := complete(fallbackJob, "pass"); err != nil {
		t.Fatal(err)
	}
	var hasFallbackReport bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM test_report WHERE test_job_id=$1 AND resource_id=$2)`, fallbackJob, resourceID).
		Scan(&hasFallbackReport); err != nil || !hasFallbackReport {
		t.Fatalf("fallback report missing: %v", err)
	}
	checkRow(internalJob, "FAIL")

	targets.target = sameTarget
	targets.target.TargetFingerprint = "fixture-outdated-target"
	mismatchedJob := start()
	if err := complete(mismatchedJob, "pass"); err != nil {
		t.Fatal(err)
	}
	checkRow(internalJob, "FAIL")

	targets.target = sameTarget
	starter.finish = func(_ tpdomain.CreateCommand, jobID string) error { return complete(jobID, "pass") }
	latestJob := start()
	checkRow(latestJob, "PASS")
	if err := platform.AttachInternalConnectivity(ctx, resourceID, row.ID, internalJob); err != nil {
		t.Fatal(err)
	}
	checkRow(latestJob, "PASS")
}

func TestConfiguredSubmissionCRUD(t *testing.T) {
	db := openB3ATestDB(t)
	store, err := supplypg.NewSubmissionStore(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	var supplier, model int64
	if err = db.QueryRow("SELECT (SELECT min(id) FROM supplier),(SELECT min(id) FROM standard_model)").Scan(&supplier, &model); err != nil {
		t.Fatal(err)
	}
	var originalNode sql.NullString
	if err = db.QueryRow("SELECT deployment_node FROM supplier WHERE id=$1", supplier).Scan(&originalNode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("UPDATE supplier SET deployment_node=$2 WHERE id=$1", supplier, originalNode); err != nil {
			t.Error(err)
		}
	})
	if _, err = db.Exec("UPDATE supplier SET deployment_node='CN' WHERE id=$1", supplier); err != nil {
		t.Fatal(err)
	}
	// No group service: a new submission must not need a group lookup.
	h := supplierSubmissionHandler{svc: &SupplierSubmissionService{store: store}}
	router := gin.New()
	op := &middleware.Operator{OperatorType: "SUPPLIER", OperatorID: supplier}
	router.Use(func(c *gin.Context) { c.Set("auth.operator", op) })
	router.PUT("/row/:rowKey", h.saveRowConfig)
	router.GET("/row/:rowKey", h.getRowConfig)
	router.GET("/row/:rowKey/api-key", h.getRowConfigAPIKey)
	router.DELETE("/row/:rowKey", h.deleteRowConfig)
	router.POST("/sub", h.create)
	router.PUT("/sub/:id", h.update)
	router.GET("/sub/:id", h.detail)
	router.POST("/sub/:id/restart", h.restartModelSubmission)
	router.DELETE("/sub/:id/rows/:rowId", h.deleteAttachedRowConfig)
	router.POST("/sub/:id/submit", h.submit)
	request := func(method, path string, body any, want int) submissionDTO {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "secret-") {
			t.Fatal("credential leaked in response")
		}
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		var result struct {
			Data submissionDTO `json:"data"`
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	key := uuid.NewString()
	url := "https://test.example.test/v1"
	mid := strconv.FormatInt(model, 10)
	path := "/row/" + key
	checkCopy := func(wantStatus int, wantKey string) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path+"/api-key", nil))
		var result struct {
			Data struct {
				APIKey string `json:"api_key"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != wantStatus ||
			result.Data.APIKey != wantKey || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("copy API key: got status %d, expected %d; invalid key or cache policy", rec.Code, wantStatus)
		}
	}
	reason := "inline-test-" + uuid.NewString()
	t.Cleanup(func() {
		if _, e := db.Exec("DELETE FROM submission WHERE supplier_id=$1 AND reason=$2 AND status='DRAFT'", supplier, reason); e != nil {
			t.Error(e)
		}
		if e := store.DeleteRowConfig(context.Background(), supplier, key); e != nil {
			t.Error(e)
		}
	})
	single := submissionRowConfigRequest{StandardModelID: mid, InterfaceModelID: "one", BaseURL: url, APIKey: "secret-one", Region: "CN", Coefficient: "0.65"}
	checkCopy(404, "")
	first := request("PUT", path, single, 200)
	if request("GET", path, nil, 200).ID != first.ID {
		t.Fatal("single read")
	}
	checkCopy(200, single.APIKey)
	op.OperatorID = supplier + 1
	request("GET", path, nil, 404)
	checkCopy(404, "")
	request("DELETE", path, nil, 200)
	op.OperatorID = supplier
	request("GET", path, nil, 200)
	a := submissionWriteRow{StandardModelID: mid, InterfaceModelID: "one", ClientRowID: key, TestBaseURL: url, TestAPIKey: "secret-one", Coefficient: "0", ResourceType: "官 Key"}
	b := a
	b.ClientRowID = uuid.NewString()
	b.InterfaceModelID = "two"
	b.TestAPIKey = "secret-two"
	data := struct {
		submissionWrite
		Region string `json:"region"`
	}{submissionWrite: submissionWrite{Kind: "MODEL_NEW", Reason: reason, Rows: []submissionWriteRow{a, b}}, Region: "OVERSEAS"}
	dto := request("POST", "/sub", data, 200)
	if dto.Region != "CN" || len(dto.Rows) != 2 || dto.Rows[0].ID != first.ID || dto.Rows[0].ResourceType != a.ResourceType ||
		dto.Rows[0].Coefficient != "0" || !dto.Rows[0].APIKeyConfigured {
		t.Fatalf("attachment: %+v", dto)
	}
	checkCopy(200, single.APIKey)
	pathSub := "/sub/" + dto.ID
	ctx := context.Background()
	var company string
	if err = db.QueryRow("SELECT COALESCE(company,'') FROM standard_model WHERE id=$1", model).Scan(&company); err != nil {
		t.Fatal(err)
	}
	if _, err = store.FilterOptions(ctx, supplier); err != nil {
		t.Fatal(err)
	}
	headers, _, err := store.Page(ctx, supplier, supplypg.SubmissionFilter{Company: []string{company}, Kind: []string{"MODEL_NEW"}}, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, item := range headers {
		ids = append(ids, item.ID)
	}
	currentID, _ := strconv.ParseInt(dto.ID, 10, 64)
	listed, err := store.Rows(ctx, ids)
	if err != nil || len(listed[currentID]) != 2 || listed[currentID][0].ClientRowID == "" {
		t.Fatalf("row-config draft list: %v", err)
	}
	if _, err = db.Exec("UPDATE submission_row_with_config SET connectivity_status='PASS',test_fingerprint='previous' WHERE submission_id=$1", dto.ID); err != nil {
		t.Fatal(err)
	}
	op.OperatorID = supplier + 1
	request("GET", pathSub, nil, 404)
	checkCopy(404, "")
	op.OperatorID = supplier
	request("GET", path, nil, 404)
	request("PUT", path, single, 404)
	request("DELETE", path, nil, 200)
	request("POST", pathSub+"/submit", nil, 409)
	a.ID = dto.Rows[0].ID
	a.TestAPIKey = ""
	a.Coefficient = "0.88"
	b.ID = dto.Rows[1].ID
	b.TestAPIKey = "secret-rotated"
	data.ExpectedRevision = dto.Revision
	data.Rows = []submissionWriteRow{b, a}
	updated := request("PUT", pathSub, data, 200)
	request("PUT", pathSub, data, 409)
	data.ExpectedRevision = updated.Revision
	bad := a
	bad.ID = "9223372036854775807"
	data.Rows = []submissionWriteRow{a, bad}
	request("PUT", pathSub, data, 400)
	data.Rows[1].ClientRowID = uuid.NewString()
	request("PUT", pathSub, data, 404)
	saved := request("GET", pathSub, nil, 200)
	if len(saved.Rows) != 2 || saved.Rows[0].ID != b.ID || saved.Revision != updated.Revision {
		t.Fatal("revision or rollback")
	}
	if saved.Rows[0].ConnectivityState != "STALE" || saved.Rows[0].RowStatus != "STALE" ||
		saved.Rows[1].ConnectivityStatus != "PASS" {
		t.Fatal("only the row with a changed API key must be stale after reload")
	}
	var correct int
	err = db.QueryRow(`SELECT count(*) FROM submission_row_with_config WHERE submission_id=$1 AND protocols='[]'::jsonb AND
 ((client_row_id=$2 AND test_api_key_enc='secret-one' AND coefficient=0.88 AND connectivity_status='PASS') OR (client_row_id=$3 AND test_api_key_enc='secret-rotated' AND connectivity_status='STALE' AND test_fingerprint IS NULL))`, dto.ID, key, b.ClientRowID).Scan(&correct)
	if err != nil || correct != 2 {
		t.Fatalf("separate credentials: %v %d", err, correct)
	}
	data.ExpectedRevision = saved.Revision
	a.Protocols = &[]protocolInput{{ID: "openai-chat", Path: "/custom/chat"}, {ID: "openai-responses"}}
	b.TestAPIKey = ""
	data.Rows = []submissionWriteRow{a, b}
	if _, err = db.Exec("UPDATE submission_row_with_config SET connectivity_status='PASS' WHERE submission_id=$1", dto.ID); err != nil {
		t.Fatal(err)
	}
	unsupported := a
	unsupported.Protocols = &[]protocolInput{{ID: "unknown-protocol"}}
	data.Rows[0] = unsupported
	request("PUT", pathSub, data, 400)
	data.Rows[0] = a
	selected := request("PUT", pathSub, data, 200)
	if len(selected.Rows[0].Protocols) != 2 || selected.Rows[0].Protocols[0].Path != "/custom/chat" ||
		selected.Rows[0].ConnectivityState != "STALE" || selected.Rows[1].ConnectivityStatus != "PASS" {
		t.Fatal("only the model row with edited protocols should become stale")
	}
	restartPath := pathSub + "/restart"
	request("POST", restartPath, nil, 404)
	for _, status := range []string{"REJECTED", "WITHDRAWN"} {
		t.Run("restart "+status, func(t *testing.T) {
			if _, err := db.Exec("UPDATE submission SET status=$2 WHERE id=$1", dto.ID, status); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("UPDATE submission SET status='DRAFT' WHERE id=$1", dto.ID); err != nil {
					t.Error(err)
				}
			})
			restarted := request("POST", restartPath, nil, 200)
			draftPath := "/sub/" + restarted.ID
			draft := request("GET", draftPath, nil, 200)
			if draft.ID == selected.ID || draft.Status != "DRAFT" || !draft.Permissions.CanEdit ||
				draft.Reason != selected.Reason || len(draft.Rows) != len(selected.Rows) {
				t.Fatalf("restart did not create a separate editable draft: %+v", draft)
			}
			for i, row := range draft.Rows {
				original := selected.Rows[i]
				if row.ID == original.ID || row.ClientRowID == "" || row.ClientRowID == original.ClientRowID ||
					row.StandardModelID != original.StandardModelID || row.InterfaceModelID != original.InterfaceModelID ||
					row.Coefficient != original.Coefficient || row.ResourceType != original.ResourceType ||
					row.TestBaseURL != original.TestBaseURL || !row.APIKeyConfigured ||
					row.ConnectivityTested || row.ConnectivityStatus != "" || row.ResourceID != "" {
					t.Fatalf("restart copied incorrect inputs or old test state: %+v", row)
				}
			}
			if len(draft.Rows[0].Protocols) != 2 || draft.Rows[0].Protocols[0].Path != "/custom/chat" {
				t.Fatal("restart did not copy protocol settings")
			}
			storedKey, err := store.RowConfigAPIKey(ctx, supplier, draft.Rows[0].ClientRowID)
			if err != nil || storedKey != single.APIKey {
				t.Fatal("restart did not reuse the original credential on the server")
			}
			original := request("GET", pathSub, nil, 200)
			if original.Status != status || original.Revision != selected.Revision ||
				original.Rows[1].ConnectivityStatus != "PASS" || original.Permissions.CanEdit {
				t.Fatal("restart modified the original submission")
			}
			if _, err := store.RestartModelSubmission(ctx, supplier+1, 0, currentID, "CN"); !errors.Is(err, supply.ErrNotFound) {
				t.Fatalf("restart must reject other suppliers' submissions: %v", err)
			}
		})
	}
	data.ExpectedRevision = selected.Revision
	a.Protocols = &[]protocolInput{}
	data.Rows[0] = a
	cleared := request("PUT", pathSub, data, 200)
	if len(cleared.Rows[0].Protocols) != 0 {
		t.Fatal("explicitly clearing protocols must restore the platform defaults")
	}
	data.ExpectedRevision = cleared.Revision
	c := a
	c.ID = ""
	c.ClientRowID = uuid.NewString()
	c.TestAPIKey = "secret-new"
	c.InterfaceModelID = "three"
	data.Rows = []submissionWriteRow{a, c}
	result := request("PUT", pathSub, data, 200)
	if result.Region != "CN" || len(result.Rows) != 2 || result.Rows[1].ClientRowID != c.ClientRowID {
		t.Fatal("replacement")
	}
	var removed int
	err = db.QueryRow(`SELECT count(*) FROM submission_row_with_config WHERE submission_id=$1 AND id=$2`, dto.ID, b.ID).Scan(&removed)
	if err != nil || removed != 0 {
		t.Fatalf("obsolete row remains: count=%d err=%v", removed, err)
	}
	deletePath := func(rowID, revision string) string {
		return pathSub + "/rows/" + rowID + "?expected_revision=" + revision
	}
	request("DELETE", deletePath(a.ID, updated.Revision), nil, 409)
	op.OperatorID = supplier + 1
	request("DELETE", deletePath(a.ID, result.Revision), nil, 409)
	op.OperatorID = supplier
	deleted := request("DELETE", deletePath(a.ID, result.Revision), nil, 200)
	last := request("DELETE", deletePath(result.Rows[1].ID, deleted.Revision), nil, 200)
	empty := request("GET", pathSub, nil, 200)
	if len(empty.Rows) != 0 || empty.Revision != last.Revision || empty.Region != "CN" {
		t.Fatalf("empty draft was not preserved: rows=%d revision=%s region=%s", len(empty.Rows), empty.Revision, empty.Region)
	}
	request("POST", pathSub+"/submit", nil, 400)
	data.ExpectedRevision = empty.Revision
	c.ClientRowID = uuid.NewString()
	data.Rows = []submissionWriteRow{c}
	refilled := request("PUT", pathSub, data, 200)
	if len(refilled.Rows) != 1 || refilled.Rows[0].ClientRowID != c.ClientRowID || refilled.Rows[0].ID == result.Rows[1].ID {
		t.Fatal("could not refill the same row-config draft with a new row")
	}
}
