package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	infra "model_bss/internal/infra/middleware"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/perm"
)

func TestModelCapturePublishKeepsOfficialIdentityAndOtherPrices(t *testing.T) {
	const database = "model_bss_a_schema34_capture"
	if os.Getenv("SUPPLY_SCHEMA_TEST_DB") != database || os.Getenv("PGDATABASE") != database {
		t.Skip("isolated model capture publication database required")
	}

	t.Setenv("MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED", "false")
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", "https://agent.invalid")
	t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", uuid.NewString())
	ctx := context.Background()
	options := newCompositionOptions(t)
	db := options.DB
	tag := uuid.NewString()
	var orgID, staffID int64
	if err := db.QueryRowContext(ctx, "INSERT INTO org_unit(name,path) VALUES($1,$2) RETURNING id", tag, "/"+tag+"/").Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "INSERT INTO internal_staff(org_unit_id,name,mobile) VALUES($1,$2,$2) RETURNING id", orgID, tag[:11]).Scan(&staffID); err != nil {
		t.Fatal(err)
	}
	module, err := NewSupplyRouteModule(options)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(infra.RequestID())
	g := r.Group("/api/internal", func(c *gin.Context) {
		role, portal := "STAFF", "INTERNAL"
		permissions := []string{perm.M1Edit}
		switch c.GetHeader("Test-Role") {
		case "employee":
			permissions = nil
		case "supplier":
			role, portal, permissions = "SUPPLIER", "SUPPLIER", nil
		}
		c.Set("auth.operator", &middleware.Operator{PortalType: portal, OperatorType: role, StaffID: staffID, OperatorID: staffID, Perms: permissions})
		c.Set("auth.perms", permissions)
		c.Next()
	})
	RegisterSupplyRoutes(g, module.Deps)
	registerCaptureEmployee(g, NewCatalogBusinessStore(db), &module.Deps)
	call := func(method, path, key, role string, data any, status int, out any) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/internal/"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Test-Role", role)
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, path, res.Code, res.Body.String())
		}
		if out != nil {
			envelope := struct {
				Data any `json:"data"`
			}{Data: out}
			if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
		}
	}

	native := "provider/Model:stable-" + tag
	modelData := supply.ModelData{Company: tag, OfficialID: native, Name: "Platform " + tag, ModelType: "TEXT",
		PriceItems: []supply.PriceItem{{ItemKey: "existing_usd", TaskType: "TEXT_OUTPUT", Label: "Output", Currency: "USD",
			Amount: "1.50", UnitCode: "TOKEN", UnitQuantity: "1000000", Condition: "Standard", SourceURL: "https://example.org/prices"}}}
	var manual struct {
		ID string `json:"id"`
	}
	body := struct {
		supply.ModelData
		Reason string `json:"reason"`
	}{modelData, "验收人工新增"}
	call(http.MethodPost, "standard-models", uuid.NewString(), "", body, http.StatusOK, &manual)
	call(http.MethodGet, "model-capture/queue", "", "", nil, http.StatusOK, nil)
	if manual.ID == "" {
		t.Fatal("manual create did not return a model")
	}
	submissionStore, err := supplypg.NewSubmissionStore(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	supplierModels := func() []supplypg.SubmissionModelOption {
		t.Helper()
		items, count, err := submissionStore.ModelOptions(ctx, tag, 1, 10)
		if err != nil || count != 1 || len(items) != 1 || items[0].Name != modelData.Name || items[0].OfficialID != native {
			t.Fatalf("supplier submission model options: %+v (total %d), %v", items, count, err)
		}
		return items
	}
	initialOptions := supplierModels()

	call(http.MethodGet, "model-capture/queue", "", "supplier", nil, http.StatusForbidden, nil)

	store := captureStore{db: db, deps: &module.Deps}
	registry := []captureVendor{{ID: "example", Label: "Example", Companies: []string{tag}}}
	if _, err := store.claim(ctx, registry); err != nil {
		t.Fatal(err)
	}
	targeted := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
		RequestID: uuid.NewString(), Scope: captureScope{Kind: "model", ModelID: manual.ID}}
	call(http.MethodPost, "model-capture/tasks", "", "", targeted, http.StatusOK, nil)
	direct, err := store.claim(ctx, registry)
	if err != nil || direct == nil || direct.TargetModel == nil || direct.TargetModel.Name != modelData.Name ||
		direct.TargetModel.OfficialID != native || !slices.Equal(direct.ModelIDs, []string{native}) {
		t.Fatalf("manually created model not addressable by capture: %+v %v", direct, err)
	}
	if err := store.deliver(ctx, captureDelivery{BatchID: direct.BatchID, Vendor: direct.Vendor, Attempt: direct.Attempt,
		Status: "PARTIAL", Models: []captureObservedModel{{NativeID: native, ModelName: modelData.Name,
			Fields: []captureField{captureTestField("name", modelData.Name)}}}}); err != nil {
		t.Fatal(err)
	}
	batch := uuid.NewString()
	command := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
		RequestID: batch, Scope: captureScope{Kind: "vendors", Vendors: []string{"example"}}}
	call(http.MethodPost, "model-capture/tasks", "", "", command, http.StatusOK, nil)
	job, err := store.claim(ctx, registry)
	if err != nil || job == nil || job.BatchID != batch {
		t.Fatalf("unexpected claim: %+v %v", job, err)
	}
	if !job.SupportsProgress || !slices.ContainsFunc(job.GapHints, func(h captureGapHint) bool {
		return h.OfficialID == native && slices.Contains(h.MissingFields, "capacity.context_length") && !slices.Contains(h.MissingFields, "price_items")
	}) {
		t.Fatalf("unexpected optional gap hints: %+v", job.GapHints)
	}
	progress := captureDelivery{BatchID: batch, Vendor: job.Vendor, Attempt: job.Attempt, Status: "ENRICHING", Summary: "取得 2 个型号"}
	if err := store.deliver(ctx, progress); err != nil {
		t.Fatal(err)
	}
	q, err := store.queue(ctx, 1, 20, "all", "", batch, "", true, true)
	if err != nil || q["running"] != true {
		t.Fatalf("enrichment must keep the task running: %v %v", q, err)
	}
	newPrice := modelData.PriceItems[0]
	newPrice.ItemKey, newPrice.Currency, newPrice.Amount = "official_cny", "CNY", "10"
	field := captureTestField("price_items.official_cny", newPrice)
	field.Candidate.SourceURL, field.Candidate.Quote = newPrice.SourceURL, "Output CNY 10 per million tokens"
	updatedUSD := modelData.PriceItems[0]
	updatedUSD.Amount = "2.50"
	usdField := captureTestField("price_items.existing_usd", updatedUSD)
	usdField.Candidate.SourceURL, usdField.Candidate.Quote = updatedUSD.SourceURL, "Output USD 2.50 per million tokens"
	label := captureTestField("name", "Vendor Official Label")
	newNative := "provider/Model:new-" + tag
	newIdentity := []captureField{captureTestField("company", tag), captureTestField("official_id", newNative), captureTestField("name", "New model "+tag)}
	newDetails := append(slices.Clone(newIdentity), field, usdField)
	warnedPrice := field
	warnedPrice.Kind, warnedPrice.Reason, warnedPrice.CanAdopt = "evidence", "暂未找到该计费项对应的官方原文", false
	warnedPrice.Candidate.Quote = ""
	delivery := captureDelivery{BatchID: batch, Vendor: job.Vendor, Attempt: job.Attempt, Status: "SUCCEEDED",
		Models: []captureObservedModel{
			{NativeID: native, ModelName: "Vendor Official Label", Fields: []captureField{warnedPrice, usdField, label}},
			{NativeID: newNative, ModelName: "New model " + tag, Fields: newDetails},
		}}
	if err := store.deliver(ctx, delivery); err != nil {
		t.Fatal(err)
	}
	var candidateID string
	if err := db.QueryRowContext(ctx, "SELECT id::text FROM model_catalog.capture_candidates WHERE batch_id=$1 AND native_id=$2", batch, native).Scan(&candidateID); err != nil {
		t.Fatal(err)
	}
	review := captureDecisionInput{RequestID: uuid.NewString(), Decision: "approve",
		Items: []captureDecisionItem{{catalogQueueItem: catalogQueueItem{ID: candidateID, Version: "1", FieldIDs: []string{field.ID}}}}}
	var reviewed struct {
		Results []captureResult `json:"results"`
	}
	call(http.MethodPost, "model-capture/decisions", "", "employee", review, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || reviewed.Results[0].OK || reviewed.Results[0].SyncVersion != "" {
		t.Fatalf("approval without warning confirmation must fail: %+v", reviewed.Results)
	}
	confirmed := captureDecisionInput{RequestID: uuid.NewString(), Decision: "approve", Items: []captureDecisionItem{{
		catalogQueueItem: review.Items[0].catalogQueueItem, AcknowledgedFieldIDs: []string{field.ID},
	}}}
	call(http.MethodPost, "model-capture/decisions", "", "employee", confirmed, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || !reviewed.Results[0].OK || reviewed.Results[0].SyncVersion == "" {
		t.Fatalf("employee decision: %+v", reviewed.Results)
	}
	sync := catalogQueueSync{RequestID: uuid.NewString(), ID: candidateID, Version: reviewed.Results[0].SyncVersion}
	call(http.MethodPost, "model-capture/sync", sync.RequestID, "employee", sync, http.StatusForbidden, nil)
	call(http.MethodPost, "model-capture/sync", sync.RequestID, "", sync, http.StatusServiceUnavailable, nil)
	t.Setenv("MODEL_BSS_MODEL_CAPTURE_WRITE_ENABLED", "true")
	var written captureResult
	for range 2 {
		call(http.MethodPost, "model-capture/sync", sync.RequestID, "", sync, http.StatusOK, &written)
		if !written.OK || written.ModelID != manual.ID {
			t.Fatalf("publication did not update the original model: %+v", written)
		}
	}
	model, err := module.Deps.Reader.Get(ctx, manual.ID)
	if err != nil {
		t.Fatal(err)
	}
	if model.Data.Name != modelData.Name || model.Data.OfficialID != native ||
		len(model.Data.PriceItems) != 2 ||
		!slices.ContainsFunc(model.Data.PriceItems, func(p supply.PriceItem) bool {
			return p.ItemKey == "existing_usd" && p.Currency == "USD" && p.Amount == "1.50000000"
		}) ||
		!slices.ContainsFunc(model.Data.PriceItems, func(p supply.PriceItem) bool { return p.ItemKey == "official_cny" && p.Currency == "CNY" }) {
		t.Fatalf("official identity or prices unexpectedly changed: %+v", model.Data)
	}
	var receipts, versions int
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM model_catalog.capture_receipts WHERE candidate_id=$1 AND request_id=$2),
		(SELECT count(*) FROM standard_model_version WHERE standard_model_id=$3)`, candidateID, sync.RequestID, manual.ID).Scan(&receipts, &versions)
	if err != nil || receipts != 1 || versions != 2 {
		t.Fatalf("publication must commit once: receipts=%d versions=%d %v", receipts, versions, err)
	}
	row, err := store.candidate(ctx, db, candidateID, false)
	if err != nil || row.Status != "partial" || row.SyncStatus != "synced" || row.Profile.Revision != model.Revision ||
		!slices.ContainsFunc(row.Profile.Fields, func(f captureField) bool { return f.ID == field.ID && f.Status == "synced" }) ||
		!slices.ContainsFunc(row.Profile.Fields, func(f captureField) bool { return f.ID == usdField.ID && f.Status == "pending" }) {
		t.Fatalf("first publication must preserve the pending field and advance the baseline: %+v %v", row, err)
	}
	review.RequestID = uuid.NewString()
	review.Items[0].Version = "3"
	review.Items[0].FieldIDs = []string{usdField.ID}
	call(http.MethodPost, "model-capture/decisions", "", "employee", review, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || reviewed.Results[0].SyncVersion == "" {
		t.Fatalf("second employee decision: %+v", reviewed.Results)
	}
	sync.RequestID, sync.Version = uuid.NewString(), reviewed.Results[0].SyncVersion
	call(http.MethodPost, "model-capture/sync", sync.RequestID, "", sync, http.StatusOK, &written)
	if !written.OK || written.ModelID != manual.ID {
		t.Fatalf("second publication did not update the original model: %+v", written)
	}
	model, err = module.Deps.Reader.Get(ctx, manual.ID)
	if err != nil || len(model.Data.PriceItems) != 2 ||
		!slices.ContainsFunc(model.Data.PriceItems, func(p supply.PriceItem) bool { return p.ItemKey == "existing_usd" && p.Amount == "2.50000000" }) ||
		!slices.ContainsFunc(model.Data.PriceItems, func(p supply.PriceItem) bool { return p.ItemKey == "official_cny" && p.Amount == "10.00000000" }) {
		t.Fatalf("second publication must update only the newly approved price: %+v %v", model, err)
	}
	row, err = store.candidate(ctx, db, candidateID, false)
	if err != nil || row.Status != "synced" || row.SyncStatus != "synced" || row.Profile.Revision != model.Revision {
		t.Fatalf("candidate should be fully synced after the second publication: %+v %v", row, err)
	}
	var newCandidateID string
	if err := db.QueryRowContext(ctx, "SELECT id::text FROM model_catalog.capture_candidates WHERE batch_id=$1 AND native_id=$2", batch, newNative).Scan(&newCandidateID); err != nil {
		t.Fatal(err)
	}
	review.RequestID = uuid.NewString()
	review.Items = []captureDecisionItem{{catalogQueueItem: catalogQueueItem{ID: newCandidateID, Version: "1", FieldIDs: []string{field.ID}}}}
	call(http.MethodPost, "model-capture/decisions", "", "employee", review, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || !reviewed.Results[0].OK || reviewed.Results[0].IdentitySyncVersion != "" {
		t.Fatalf("price approval alone cannot establish a model: %+v", reviewed.Results)
	}
	review.RequestID = uuid.NewString()
	review.Items = []captureDecisionItem{{catalogQueueItem: catalogQueueItem{ID: newCandidateID, Version: "2", FieldIDs: []string{newIdentity[0].ID, newIdentity[1].ID, newIdentity[2].ID}}}}
	call(http.MethodPost, "model-capture/decisions", "", "employee", review, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || reviewed.Results[0].IdentitySyncVersion == "" {
		t.Fatalf("a discovered model must be eligible before its type is collected: %+v", reviewed.Results)
	}
	sync = catalogQueueSync{RequestID: uuid.NewString(), ID: newCandidateID, Version: reviewed.Results[0].IdentitySyncVersion}
	registration := captureSyncInput{catalogQueueSync: sync, IdentityOnly: true}
	call(http.MethodPost, "model-capture/sync", sync.RequestID, "", registration, http.StatusOK, &written)
	if !written.OK || written.ModelID == "" || written.ModelID == manual.ID {
		t.Fatalf("expected a new formal row: %+v", written)
	}
	row, err = store.candidate(ctx, db, newCandidateID, false)
	if err != nil || !slices.ContainsFunc(row.Profile.Fields, func(f captureField) bool { return f.ID == field.ID && f.Status == "approved" }) ||
		!slices.ContainsFunc(row.Profile.Fields, func(f captureField) bool { return f.ID == usdField.ID && f.Status == "pending" }) {
		t.Fatalf("registration must preserve prior approval and pending price review: %+v %v", row, err)
	}
	var page supplyModelPageDTO
	call(http.MethodGet, "standard-models?include_untyped=true&keyword="+tag, "", "", nil, http.StatusOK, &page)
	if !slices.ContainsFunc(page.List, func(model supplyModelDTO) bool {
		return model.ID == written.ModelID && model.ModelType == "" && model.VerifyStatus == "INCOMPLETE" && model.Status == "INACTIVE" && len(model.PriceItems) == 0
	}) {
		t.Fatalf("the maintenance list did not return the new incomplete model: %+v", page.List)
	}
	call(http.MethodGet, "standard-models?keyword="+tag, "", "", nil, http.StatusOK, &page)
	if slices.ContainsFunc(page.List, func(model supplyModelDTO) bool { return model.ID == written.ModelID }) {
		t.Fatal("an untyped model leaked into the default list scope")
	}
	if !slices.Equal(initialOptions, supplierModels()) {
		t.Fatal("publication changed the selectable model for supplier submissions")
	}
	newModelID := written.ModelID
	command.RequestID = uuid.NewString()
	call(http.MethodPost, "model-capture/tasks", "", "", command, http.StatusOK, nil)
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || job.BatchID != command.RequestID {
		t.Fatalf("unexpected claim for model type follow-up: %+v %v", job, err)
	}
	newType := captureTestField("model_type", "IMAGE")
	delivery = captureDelivery{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: job.Attempt, Status: "SUCCEEDED",
		Models: []captureObservedModel{{NativeID: newNative, ModelName: "New model " + tag, Fields: []captureField{newType}}}}
	if err := store.deliver(ctx, delivery); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT id::text FROM model_catalog.capture_candidates WHERE batch_id=$1 AND native_id=$2", job.BatchID, newNative).Scan(&newCandidateID); err != nil {
		t.Fatal(err)
	}
	review.RequestID = uuid.NewString()
	review.Items = []captureDecisionItem{{catalogQueueItem: catalogQueueItem{ID: newCandidateID, Version: "1", FieldIDs: []string{newType.ID}}}}
	call(http.MethodPost, "model-capture/decisions", "", "employee", review, http.StatusOK, &reviewed)
	if len(reviewed.Results) != 1 || reviewed.Results[0].SyncVersion == "" {
		t.Fatalf("the later type must be eligible on the same formal model: %+v", reviewed.Results)
	}
	sync = catalogQueueSync{RequestID: uuid.NewString(), ID: newCandidateID, Version: reviewed.Results[0].SyncVersion}
	call(http.MethodPost, "model-capture/sync", sync.RequestID, "", sync, http.StatusOK, &written)
	completed, err := module.Deps.Reader.Get(ctx, newModelID)
	if err != nil || !written.OK || written.ModelID != newModelID || completed.Data.ModelType != "IMAGE" || completed.Status != "ACTIVE" {
		t.Fatalf("the type must be filled and enabled on the existing formal model: %+v %+v %v", written, completed, err)
	}
}
