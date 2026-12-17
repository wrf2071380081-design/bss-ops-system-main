package api

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/domain/supply"
)

func TestCaptureInventoryIdentity(t *testing.T) {
	model := captureObservedModel{NativeID: "org/Model+v2"}
	if !captureInventoryIdentity(model) {
		t.Fatal("missing optional data must remain compatible")
	}
	model.Data.OfficialID = "org/model+v2"
	if captureInventoryIdentity(model) {
		t.Fatal("case-folded official ID must not match")
	}
	model.Data.OfficialID = model.NativeID
	model.Fields = []captureField{captureTestField("official_id", "org/Model+v2-preview")}
	if captureInventoryIdentity(model) {
		t.Fatal("conflicting evidence ID must not match")
	}
}

func testCaptureInventory(t *testing.T, store captureStore, registry []captureVendor) {
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO model_catalog.capture_vendors(id,label,enabled) VALUES ('off','Offline',false);
		INSERT INTO public.standard_model(id,company,official_id,name) VALUES
			(31,'Unregistered','other','Other'),(32,'Offline','off','Off'),(33,'Beta',' ','Blank'),
			(34,'Beta','beta-1','Beta'),(35,'Original Studio','Exact/v3','Exact'),
			(36,'Original Studio','Duplicate','A'),(37,'Original Studio','Duplicate','B'),
			(38,'Original Studio','Drift','Drift'),(39,'Original Studio','Missing','Missing');
		INSERT INTO model_catalog.capture_identities(vendor,native_id,standard_model_id)
			VALUES('newstudio','another-alias',10)`)
	defer exec(`DELETE FROM model_catalog.capture_identities WHERE vendor='newstudio' AND native_id IN ('another-alias','Drift');
		DELETE FROM public.standard_model WHERE id BETWEEN 31 AND 40;
		DELETE FROM model_catalog.capture_vendors WHERE id='off'`)
	cmd := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
		RequestID: uuid.NewString(), Scope: captureScope{Kind: "all"}}
	start := func() {
		t.Helper()
		if _, err := captureTransaction(ctx, store.db, func(tx *sql.Tx) (string, error) {
			return store.start(ctx, tx, cmd, 7)
		}); err != nil {
			t.Fatal(err)
		}
	}
	queue := func() gin.H {
		t.Helper()
		out, err := store.queue(ctx, 1, 10, "all", "", "", "", true, true)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	preview := queue()["inventoryPreview"].(captureInventoryPreview)
	if preview.Total != 10 || preview.Locatable != 5 || preview.Skipped != 5 || len(preview.Reasons) != 4 ||
		preview.Reasons[3].Count != 2 {
		t.Fatalf("preview %+v", preview)
	}
	start()
	exec(`INSERT INTO public.standard_model(id,company,official_id,name) VALUES(40,'Original Studio','Late','Late');
		INSERT INTO model_catalog.capture_identities(vendor,native_id,standard_model_id) VALUES('newstudio','Drift',40)`)
	start()
	claim := func() *captureJob {
		t.Helper()
		job, err := store.claim(ctx, registry)
		if err != nil || job == nil || job.BatchID != cmd.RequestID || len(job.TargetModels) != len(job.ModelIDs) {
			t.Fatalf("claim %+v %v", job, err)
		}
		for _, hint := range job.TargetModels {
			if !slices.Contains(job.ModelIDs, hint.OfficialID) {
				t.Fatalf("out-of-scope hint %+v", hint)
			}
		}
		return job
	}
	deliver := func(job *captureJob, status string, models ...captureObservedModel) {
		t.Helper()
		d := captureDelivery{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: job.Attempt,
			Status: status, Models: models, Snapshot: json.RawMessage(`{"_inventory":{"Late":"40"},"_coverage":{"target":77},"progress":{"models":77}}`)}
		for range 2 {
			if err := store.deliver(ctx, d); err != nil {
				t.Fatal(err)
			}
		}
	}
	first := claim()
	if first.Vendor != "beta" {
		t.Fatalf("unexpected vendor %+v", first)
	}
	deliver(first, "FAILED")
	second := claim()
	if !slices.Equal(second.ModelIDs, []string{"Drift", "Exact/v3", "Missing", "another-alias", "vendor/sub/model:v2"}) ||
		!slices.ContainsFunc(second.TargetModels, func(h captureTargetModel) bool {
			return h.OfficialID == "another-alias" && h.Name == "Platform Preview 0813" && len(h.Sources) == 1 &&
				h.Sources[0].URL == "https://docs.example/models"
		}) || strings.Contains(captureJSON(second), "private") {
		t.Fatalf("scoped hints %s", captureJSON(second))
	}
	deliver(second, "SUCCEEDED",
		captureObservedModel{NativeID: "Exact/v3"}, captureObservedModel{NativeID: "another-alias"},
		captureObservedModel{NativeID: "Drift"}, captureObservedModel{NativeID: "Late"},
		captureObservedModel{NativeID: "exact/v3"}, captureObservedModel{NativeID: "Exact/v3-preview"},
		captureObservedModel{NativeID: "Missing", Data: supply.ModelData{OfficialID: "other"}},
		captureObservedModel{NativeID: "external"})
	batch := queue()["batches"].([]gin.H)[0]
	if batch["coverage"] != (captureCoverage{Target: 5, Succeeded: 2, Unmatched: 2}) || batch["status"] != "running" {
		t.Fatalf("retry coverage %+v", batch)
	}
	retry := claim()
	if retry.Vendor != "beta" || retry.Attempt == first.Attempt || !slices.Equal(retry.ModelIDs, first.ModelIDs) {
		t.Fatalf("retry lost targets %+v", retry)
	}
	deliver(retry, "FAILED")
	out := queue()
	batch = out["batches"].([]gin.H)[0]
	var frozen captureInventoryPreview
	var runs []struct{ Coverage captureCoverage }
	if batch["coverage"] != (captureCoverage{Target: 5, Succeeded: 2, Unmatched: 2, Failed: 1}) ||
		json.Unmarshal(batch["inventoryPreview"].(json.RawMessage), &frozen) != nil || captureJSON(frozen) != captureJSON(preview) ||
		out["inventoryPreview"].(captureInventoryPreview).Total != 11 ||
		json.Unmarshal(batch["vendorRuns"].(json.RawMessage), &runs) != nil || len(runs) != 2 ||
		runs[0].Coverage != (captureCoverage{Target: 1, Failed: 1}) || runs[1].Coverage != (captureCoverage{Target: 4, Succeeded: 2, Unmatched: 2}) {
		t.Fatalf("coverage %+v, runs %+v", batch, runs)
	}
	var count, accepted int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (
		WHERE (native_id,profile->>'bssId') IN (('Exact/v3','35'),('another-alias','10')))
		FROM model_catalog.capture_candidates WHERE batch_id=$1`, cmd.RequestID).Scan(&count, &accepted); err != nil || count != 2 || accepted != 2 {
		t.Fatalf("accepted %d of %d: %v", accepted, count, err)
	}
	// Jobs queued by an older server have model_ids only. Still reject other
	// resolvable models and new releases without inventing a historical count.
	cmd.RequestID = uuid.NewString()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO model_catalog.capture_batches(id,actor,source,scope)
		VALUES($1,7,'manual','{"kind":"all"}')`, cmd.RequestID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO model_catalog.capture_jobs(batch_id,vendor,model_ids)
		VALUES($1,'newstudio',ARRAY['Exact/v3'])`, cmd.RequestID); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.claim(ctx, registry)
	if err != nil || legacy == nil || legacy.BatchID != cmd.RequestID || len(legacy.TargetModels) > 0 {
		t.Fatalf("legacy job %+v %v", legacy, err)
	}
	deliver(legacy, "SUCCEEDED", captureObservedModel{NativeID: "Exact/v3"},
		captureObservedModel{NativeID: "Missing"}, captureObservedModel{NativeID: "external"})
	batch = queue()["batches"].([]gin.H)[0]
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM model_catalog.capture_candidates WHERE batch_id=$1`,
		cmd.RequestID).Scan(&count); err != nil || count != 1 || batch["coverage"] != nil || batch["inventoryPreview"] != nil {
		t.Fatalf("legacy batch %+v, %d candidates: %v", batch, count, err)
	}
}
