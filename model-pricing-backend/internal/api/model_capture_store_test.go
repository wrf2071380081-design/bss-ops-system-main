package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/domain/supply"
)

func TestCaptureDocumentedNativeIDRequiresExactOfficialExcerpt(t *testing.T) {
	observed := captureObservedModel{NativeID: "claude-fable-5", Data: supply.ModelData{OfficialID: "claude-fable-5"},
		Fields: []captureField{{Path: "official_id", CanAdopt: true, Candidate: captureEvidence{
			Value: "claude-fable-5", Quote: "| claude-fable-5 | Active |", SHA256: strings.Repeat("a", 64),
			SourceURL: "https://platform.claude.com/docs/en/about-claude/model-deprecations", ObservedAt: "2026-12-12T15:49:42Z",
		}}}}
	if !captureDocumentedNativeID(observed) {
		t.Fatal("an exact official identifier should supply independent identity evidence")
	}
	observed.Fields[0].Candidate.Quote = "| claude-fable-5-2 | Active |"
	if captureDocumentedNativeID(observed) {
		t.Fatal("a longer release ID does not document its prefix")
	}
}

func TestCaptureModelHintJSON(t *testing.T) {
	job := captureJob{ModelIDs: []string{"legacy-id"}}
	if strings.Contains(captureJSON(job), "targetModel") {
		t.Fatal("missing hints should not change the response")
	}
	target := &captureTargetModel{Name: "Preview", Company: "Studio", OfficialID: "org/Model:0813"}
	job.TargetModel = target
	if got := captureJSON(target); got != `{"name":"Preview","company":"Studio","officialId":"org/Model:0813"}` {
		t.Fatalf("unexpected minimal hint: %s", got)
	}
	target.Sources = captureModelSources([]byte(`[
		{"source_kind":"OFFICIAL_DOCS","url":"https://docs.example/models","label":"private","note":"private"},
		{"source_kind":"OFFICIAL_PRICING","url":"https://docs.example/prices"},
		{"source_kind":"OFFICIAL_SITE","url":"https://vendor.example"},
		{"source_kind":"SUPPLIER","url":"https://supplier.example"},
		{"source_kind":"OFFICIAL_DOCS","url":"https://user:secret@docs.example"},
		{"source_kind":"OFFICIAL_DOCS","url":"https://docs.example/models?token=secret"},
		{"source_kind":"OFFICIAL_DOCS","url":"https://docs.example/models#access_token=secret"},
		{"source_kind":"OFFICIAL_DOCS","url":"https://127.0.0.1/admin"},
		{"source_kind":"OFFICIAL_DOCS","url":"https://docs.internal"},
		{"source_kind":"OFFICIAL_DOCS","url":"http://docs.example"}
	]`))
	if got := captureJSON(target.Sources); got != `[{"kind":"OFFICIAL_DOCS","url":"https://docs.example/models"},{"kind":"OFFICIAL_PRICING","url":"https://docs.example/prices"},{"kind":"OFFICIAL_SITE","url":"https://vendor.example"}]` {
		t.Fatalf("unexpected sources: %s", got)
	}
	if got := captureJSON(job); !strings.Contains(got, `"modelIds":["legacy-id"]`) || !strings.Contains(got, `"targetModel":`) {
		t.Fatalf("unexpected job: %s", got)
	}
}

func TestModelCaptureBatchStore(t *testing.T) {
	const name = "model_bss_a_schema34_capture_store"
	if os.Getenv("MODEL_CAPTURE_TEST_DB") != name || os.Getenv("PGDATABASE") != name {
		t.Skip("isolated model capture fixture required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var actual string
	if err = db.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual); err != nil || actual != name {
		t.Fatalf("wrong fixture %q: %v", actual, err)
	}
	migration, err := os.ReadFile("../../migrations/000114_model_capture.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	trialMigration, err := os.ReadFile("../../migrations/000116_model_capture_vendor_trial.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		"CREATE SCHEMA model_catalog;",
		"CREATE TABLE public.standard_model (id bigint PRIMARY KEY, company text NOT NULL, official_id text NOT NULL, name text NOT NULL, model_type text, sources jsonb);",
		string(migration),
		string(trialMigration),
		`INSERT INTO public.standard_model VALUES(10,'Original Studio','org/Model+Preview-0813','Platform Preview 0813','TEXT',
			'[{"source_kind":"OFFICIAL_DOCS","url":"https://docs.example/models","label":"private"}]');`,
	} {
		if _, err = db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("official version with a shared prefix is a new candidate", func(t *testing.T) {
		store := captureStore{db: db}
		vendor := captureVendor{ID: "anthropic", Label: "Anthropic", Namespaces: []string{"anthropic"}}
		later := captureTarget{id: "29", company: "Anthropic", officialID: "claude-fable-5-2"}
		observed := captureObservedModel{NativeID: "claude-fable-5", Data: supply.ModelData{OfficialID: "claude-fable-5"}}
		identity, err := store.identify(ctx, vendor, observed, []captureTarget{later})
		if err != nil || identity.target != nil || identity.reason == "" {
			t.Fatalf("unconfirmed related identity: %+v, %v", identity, err)
		}
		observed.Fields = []captureField{{Path: "official_id", CanAdopt: true, Candidate: captureEvidence{
			Value: observed.NativeID, Quote: "| claude-fable-5 | Active |", SHA256: strings.Repeat("a", 64),
			SourceURL: "https://platform.claude.com/docs/en/about-claude/model-deprecations", ObservedAt: "2026-12-12T15:49:42Z",
		}}}
		identity, err = store.identify(ctx, vendor, observed, []captureTarget{later})
		if err != nil || identity.target != nil || identity.reason != "" {
			t.Fatalf("documented new version: %+v, %v", identity, err)
		}
		later.officialID = "anthropic/claude-fable-5"
		identity, err = store.identify(ctx, vendor, observed, []captureTarget{later})
		if err != nil || identity.target != nil || identity.reason == "" {
			t.Fatalf("existing namespaced ID still requires matching: %+v, %v", identity, err)
		}
	})
	store := captureStore{db: db}
	t.Run("cross-vendor identity collisions do not attach to another vendor", func(t *testing.T) {
		vendor := captureVendor{ID: "original", Label: "Original Studio"}
		observed := captureObservedModel{NativeID: "model-v1", ModelName: "Common Name"}
		for _, tc := range []struct {
			target captureTarget
			reason string
		}{
			{captureTarget{id: "20", company: "Other Studio", officialID: "model-v1", name: "Other Model"}, "同一官方 ID"},
			{captureTarget{id: "21", company: "Other Studio", officialID: "other-v1", name: "Common Name"}, "同一名称"},
		} {
			identity, err := store.identify(ctx, vendor, observed, []captureTarget{tc.target})
			if err != nil || identity.target != nil || !strings.Contains(identity.reason, tc.reason) || !strings.Contains(identity.reason, tc.target.name) {
				t.Fatalf("expected a named cross-vendor conflict: %+v %v", identity, err)
			}
			existing := captureTarget{id: "22", company: "Original Studio", officialID: observed.NativeID, name: "Platform Name"}
			identity, err = store.identify(ctx, vendor, observed, []captureTarget{tc.target, existing})
			if err != nil || identity.target == nil || identity.target.id != existing.id || identity.reason != "" {
				t.Fatalf("an exact same-vendor match should still be compared: %+v %v", identity, err)
			}
		}
	})
	registry := []captureVendor{{ID: "newstudio", Label: "Studio", Companies: []string{"Original Studio"}, Namespaces: []string{"org"}},
		{ID: "beta", Label: "Beta"}}
	job, err := store.claim(ctx, registry)
	if err != nil || job != nil {
		t.Fatalf("first claim = %+v %v", job, err)
	}
	key := uuid.NewString()
	command := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update", RequestID: key,
		Scope: captureScope{Kind: "vendors", Vendors: []string{"newstudio", "beta"}}}
	start := func(input captureStart) (string, error) {
		return captureTransaction(ctx, db, func(tx *sql.Tx) (string, error) { return store.start(ctx, tx, input, 7) })
	}
	if id, err := start(command); err != nil || id != key {
		t.Fatalf("start %q %v", id, err)
	}
	command.Scope.Vendors = []string{"beta", "newstudio"}
	if id, err := start(command); err != nil || id != key {
		t.Fatalf("retry %q %v", id, err)
	}
	command.Scope.Vendors = []string{"beta"}
	if _, err := start(command); !errors.Is(err, errCaptureStale) {
		t.Fatalf("different retry error %v", err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || job.Vendor != "beta" || job.TargetModel != nil {
		t.Fatalf("claim first %+v %v", job, err)
	}
	bad := captureDelivery{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: uuid.NewString(), Status: "FAILED"}
	if err = store.deliver(ctx, bad); !errors.Is(err, errCaptureStale) {
		t.Fatalf("bad delivery %v", err)
	}
	bad.Attempt = job.Attempt
	bad.Snapshot = json.RawMessage(`{"failure":{"category":"timeout","retryable":true},"sourceGaps":[{"reason":"ACCESS_FAILED"}],"_firstFailure":{"digest":"spoofed"}}`)
	if err = store.deliver(ctx, bad); err != nil {
		t.Fatal(err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || job.Vendor != "newstudio" || len(job.ModelIDs) != 0 {
		t.Fatalf("claim another %+v %v", job, err)
	}
	field := captureField{Path: "official_id", Label: "官方 ID", Group: "身份", CanAdopt: true,
		Raw: []byte(`"vendor/sub/model:v2"`), Candidate: captureEvidence{Value: "vendor/sub/model:v2", SourceURL: "https://example.org", Quote: "vendor/sub/model:v2"}}
	good := captureDelivery{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: job.Attempt, Status: "SUCCEEDED",
		Models: []captureObservedModel{{NativeID: "vendor/sub/model:v2", ModelName: "Preview", Fields: []captureField{field}}}}
	for range 2 {
		if err = store.deliver(ctx, good); err != nil {
			t.Fatal(err)
		}
	}
	conflicting := good
	conflicting.Summary = "different delivery from the same execution"
	if err = store.deliver(ctx, conflicting); !errors.Is(err, errCaptureStale) {
		t.Fatalf("conflicting delivery %v", err)
	}
	t.Run("only failed vendor requeues after last result", func(t *testing.T) {
		out, err := store.queue(ctx, 1, 10, "pending", "manual", key, "", true, true)
		if err != nil {
			t.Fatal(err)
		}
		batch := out["batches"].([]gin.H)[0]
		var runs []struct {
			Vendor, Status string
			AutoRetried    bool
		}
		if batch["status"] != "running" || batch["completedAt"] != nil ||
			json.Unmarshal(batch["vendorRuns"].(json.RawMessage), &runs) != nil ||
			len(runs) != 2 || runs[0].Vendor != "beta" || runs[0].Status != "QUEUED" || !runs[0].AutoRetried ||
			runs[1].Status != "SUCCEEDED" || runs[1].AutoRetried {
			t.Fatalf("retry queue: %+v %+v", batch, runs)
		}
		if err := store.deliver(ctx, bad); err != nil {
			t.Fatal(err)
		}
		retry, err := store.claim(ctx, registry)
		if err != nil || retry == nil || retry.BatchID != key || retry.Vendor != bad.Vendor || retry.Attempt == bad.Attempt {
			t.Fatalf("retry claim %+v %v", retry, err)
		}
		stale := bad
		stale.Status = "SUCCEEDED"
		if err := store.deliver(ctx, stale); !errors.Is(err, errCaptureStale) {
			t.Fatalf("changed first result: %v", err)
		}
		last := captureDelivery{BatchID: key, Vendor: retry.Vendor, Attempt: retry.Attempt, Status: "FAILED", Summary: "仍无法访问"}
		for _, delivery := range []captureDelivery{bad, last, bad, last} {
			if err := store.deliver(ctx, delivery); err != nil {
				t.Fatal(err)
			}
		}
		var category, reason string
		err = db.QueryRowContext(ctx, `SELECT snapshot#>>'{_firstFailure,failure,category}',snapshot#>>'{_firstFailure,sourceGaps,0,reason}'
			FROM model_catalog.capture_jobs WHERE batch_id=$1 AND vendor='beta'`, key).Scan(&category, &reason)
		if err != nil || category != "timeout" || reason != "ACCESS_FAILED" {
			t.Fatalf("missing first result: %s %s %v", category, reason, err)
		}
	})
	out, err := store.queue(ctx, 1, 10, "pending", "manual", key, "newstudio", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if out["pendingCount"].(int) != 1 {
		t.Fatalf("queue = %+v", out)
	}
	batches := out["batches"].([]gin.H)
	var progress []struct {
		Vendor, Status string
		AutoRetried    bool
	}
	if len(batches) != 1 || batches[0]["status"] != "partial" ||
		json.Unmarshal(batches[0]["vendorRuns"].(json.RawMessage), &progress) != nil ||
		len(progress) != 2 || progress[0].Vendor != "beta" || progress[0].Status != "FAILED" || !progress[0].AutoRetried ||
		progress[1].Vendor != "newstudio" || progress[1].Status != "SUCCEEDED" {
		t.Fatalf("unexpected vendor progress: %+v", batches)
	}
	var candidateID string
	if err = db.QueryRowContext(ctx, `SELECT id::text FROM model_catalog.capture_candidates WHERE batch_id=$1`, key).Scan(&candidateID); err != nil {
		t.Fatal(err)
	}
	candidate, err := store.candidate(ctx, db, candidateID, false)
	if err != nil || candidate.NativeID != "vendor/sub/model:v2" || len(candidate.Profile.Fields) != 1 {
		t.Fatalf("candidate %+v %v", candidate, err)
	}
	t.Run("vendor retry boundaries", func(t *testing.T) { testCaptureVendorRetry(t, ctx, store, registry) })
	t.Run("repeat observations reuse the original shared review", func(t *testing.T) {
		repeat := command
		repeat.RequestID = uuid.NewString()
		repeat.Scope = captureScope{Kind: "vendors", Vendors: []string{"newstudio"}}
		if _, e := start(repeat); e != nil {
			t.Fatal(e)
		}
		claimed, e := store.claim(ctx, registry)
		if e != nil || claimed == nil {
			t.Fatalf("repeat claim %+v %v", claimed, e)
		}
		same := good
		same.Snapshot = json.RawMessage(`{"progress":{"models":1}}`)
		same.BatchID, same.Attempt = claimed.BatchID, claimed.Attempt
		if e = store.deliver(ctx, same); e != nil {
			t.Fatal(e)
		}
		for _, batch := range []string{"", claimed.BatchID} {
			rows, e := store.queue(ctx, 1, 10, "pending", "manual", batch, "newstudio", true, true)
			if e != nil || rows["pendingCount"].(int) != 1 {
				t.Fatalf("repeat queue %+v %v", rows, e)
			}
		}
		var reused int
		if e = db.QueryRowContext(ctx, `SELECT snapshot->'progress'->>'reused' FROM model_catalog.capture_jobs WHERE batch_id=$1`, claimed.BatchID).Scan(&reused); e != nil || reused != 1 {
			t.Fatalf("reused count %d %v", reused, e)
		}
		var linked string
		if e = db.QueryRowContext(ctx, `SELECT coalesce(profile->>'reviewOf','') FROM model_catalog.capture_candidates WHERE batch_id=$1 AND status='observed'`, claimed.BatchID).Scan(&linked); e != nil || linked != candidate.ID {
			t.Fatalf("linked review %q %v", linked, e)
		}
	})
	item := captureDecisionItem{catalogQueueItem: catalogQueueItem{ID: candidate.ID, Version: strconv.FormatInt(candidate.Version, 10), FieldIDs: []string{candidate.Profile.Fields[0].ID}}}
	reviewKey := uuid.NewString()
	first, err := store.decideOne(ctx, item, "reject", "", reviewKey, 7, "运营")
	if err != nil || !first.OK {
		t.Fatalf("first %+v %v", first, err)
	}
	second, err := store.decideOne(ctx, item, "reject", "", reviewKey, 7, "运营")
	if err != nil || first != second {
		t.Fatalf("replay %+v %v", second, err)
	}
	out, err = store.queue(ctx, 1, 10, "pending", "manual", key, "newstudio", true, true)
	if err != nil || out["pendingCount"].(int) != 0 {
		t.Fatalf("after rejection %+v %v", out, err)
	}
	if _, err = store.decideOne(ctx, item, "approve", "", uuid.NewString(), 7, "运营"); !errors.Is(err, errCaptureStale) {
		t.Fatalf("stale decision %v", err)
	}
	command.RequestID = uuid.NewString()
	command.Scope = captureScope{Kind: "model", ModelID: "10"}
	if _, err = start(command); err != nil {
		t.Fatal(err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || job.Vendor != "newstudio" || len(job.ModelIDs) != 1 || job.ModelIDs[0] != "org/Model+Preview-0813" {
		t.Fatalf("claim scoped %+v %v", job, err)
	}
	if hint := job.TargetModel; hint == nil || hint.Name != "Platform Preview 0813" || hint.Company != "Original Studio" ||
		hint.OfficialID != "org/Model+Preview-0813" || hint.ModelType != "TEXT" || len(hint.NativeIDs) != 0 ||
		len(hint.Sources) != 1 || hint.Sources[0] != (captureTargetSource{Kind: "OFFICIAL_DOCS", URL: "https://docs.example/models"}) {
		t.Fatalf("unexpected official target without confirmed mapping: %+v", hint)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO model_catalog.capture_identities(vendor,native_id,standard_model_id) VALUES('newstudio','vendor/sub/model:v2',10)`); err != nil {
		t.Fatal(err)
	}
	command.RequestID = uuid.NewString()
	if _, err = start(command); err != nil {
		t.Fatal(err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || job.Vendor != "newstudio" || len(job.ModelIDs) != 1 || job.ModelIDs[0] != "vendor/sub/model:v2" {
		t.Fatalf("claim scoped with mapping %+v %v", job, err)
	}
	if hint := job.TargetModel; hint == nil || hint.OfficialID != "org/Model+Preview-0813" ||
		len(hint.NativeIDs) != 1 || hint.NativeIDs[0] != "vendor/sub/model:v2" {
		t.Fatalf("unexpected confirmed mapping: %+v", hint)
	}
	good.BatchID, good.Attempt = job.BatchID, job.Attempt
	if err = store.deliver(ctx, good); err != nil {
		t.Fatal(err)
	}
	var displayName string
	if err = db.QueryRowContext(ctx, `SELECT model_name FROM model_catalog.capture_candidates WHERE batch_id=$1`, job.BatchID).Scan(&displayName); err != nil || displayName != "Platform Preview 0813" {
		t.Fatalf("canonical platform name %q: %v", displayName, err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE model_catalog.capture_candidates SET native_id='scoped-only' WHERE batch_id=$1`, job.BatchID); err != nil {
		t.Fatal(err)
	}
	t.Run("unavailable model hints do not roll back a claim", func(t *testing.T) {
		command.RequestID = uuid.NewString()
		if _, err := start(command); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, "LOCK TABLE public.standard_model IN ACCESS EXCLUSIVE MODE"); err != nil {
			t.Fatal(err)
		}
		claimed, err := store.claim(ctx, registry)
		if err != nil || claimed == nil || claimed.BatchID != command.RequestID || claimed.TargetModel != nil ||
			len(claimed.ModelIDs) != 1 || claimed.ModelIDs[0] != "vendor/sub/model:v2" {
			t.Fatalf("unexpected claim while target unavailable: %+v %v", claimed, err)
		}
		var attempt string
		if err = tx.QueryRowContext(ctx, "SELECT attempt::text FROM model_catalog.capture_jobs WHERE batch_id=$1 AND status='RUNNING'", claimed.BatchID).Scan(&attempt); err != nil || attempt != claimed.Attempt {
			t.Fatalf("claim was not committed: %q %v", attempt, err)
		}
	})
	command.RequestID = uuid.NewString()
	command.Scope = captureScope{Kind: "vendors", Vendors: []string{"newstudio"}}
	if _, err = start(command); err != nil {
		t.Fatal(err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || len(job.PreviousModelIDs) != 1 || job.PreviousModelIDs[0] != "vendor/sub/model:v2" {
		t.Fatalf("expected previous full vendor catalog: %+v %v", job, err)
	}
	if job.FormalModelIDs == nil || len(*job.FormalModelIDs) == 0 || len(job.ModelIDs) != 0 {
		t.Fatalf("expected independent formal hints and unrestricted discovery: %+v", job)
	}
	if err = store.deliver(ctx, captureDelivery{BatchID: job.BatchID, Attempt: job.Attempt, Vendor: job.Vendor, Status: "PARTIAL"}); err != nil {
		t.Fatal(err)
	}
	command.RequestID = uuid.NewString()
	if _, err = start(command); err != nil {
		t.Fatal(err)
	}
	job, err = store.claim(ctx, registry)
	if err != nil || job == nil || len(job.PreviousModelIDs) != 1 || job.PreviousModelIDs[0] != "vendor/sub/model:v2" {
		t.Fatalf("an empty partial result must not replace the previous vendor catalog: %+v %v", job, err)
	}
	t.Run("manual inventory scope", func(t *testing.T) { testCaptureInventory(t, store, registry) })
	t.Run("trial vendor stays out of regular capture until enabled", func(t *testing.T) {
		requestID := uuid.NewString()
		vendorID := captureTrialVendorID(requestID)
		input := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update", RequestID: requestID,
			Scope: captureScope{Kind: "trial", VendorName: "Trial Studio", OfficialURL: "https://models.example.org",
				CatalogURL: "https://models.example.org/catalog"}}
		var live captureDelivery
		if path := os.Getenv("MODEL_CAPTURE_PUBLIC_TRIAL_FIXTURE"); path != "" {
			raw, e := os.ReadFile(path)
			if e != nil || json.Unmarshal(raw, &live) != nil || len(live.Models) == 0 || len(live.Models[0].Fields) == 0 {
				t.Fatal("invalid public trial observation")
			}
			input.Scope.VendorName = live.Models[0].Data.Company
			input.Scope.OfficialURL = live.Models[0].Fields[0].Candidate.SourceURL
			input.Scope.CatalogURL = input.Scope.OfficialURL
		}
		for range 2 {
			if _, err = start(input); err != nil {
				t.Fatal(err)
			}
		}
		listed := func() bool {
			t.Helper()
			vendors, e := captureVendors(ctx, db)
			if e != nil {
				t.Fatal(e)
			}
			for _, vendor := range vendors {
				if vendor.ID == vendorID {
					return true
				}
			}
			return false
		}
		selection := captureEnableInput{VendorID: vendorID, URLs: []string{input.Scope.CatalogURL}, PriceRegion: "CN_MAINLAND"}
		if listed() || !errors.Is(store.enableVendor(ctx, selection), errCaptureStale) {
			t.Fatal("trial vendor should be disabled before any result")
		}
		if _, err = store.claim(ctx, registry); err != nil {
			t.Fatal(err)
		} // Consume the earlier ordinary queued job using the old worker.
		if ordinary, e := store.claim(ctx, registry); e != nil || ordinary != nil {
			t.Fatalf("older worker unexpectedly received trial: %+v %v", ordinary, e)
		}
		trial, e := store.claimWithVendorSources(ctx, registry, true)
		if e != nil || trial == nil || trial.Vendor != vendorID || trial.Scope.Kind != "trial" ||
			trial.VendorSource == nil || trial.VendorSource.CatalogURL != input.Scope.CatalogURL {
			t.Fatalf("trial job %+v %v", trial, e)
		}
		proof := captureField{Path: "official_id", Label: "官方 ID", Group: "身份", CanAdopt: true,
			Raw: []byte(`"trial-model-1"`), Candidate: captureEvidence{
				Value: "trial-model-1", SourceURL: input.Scope.CatalogURL, Quote: "Model ID: trial-model-1",
				SHA256: strings.Repeat("a", 64), ObservedAt: time.Now().Format(time.RFC3339),
			}}
		if len(live.Models) == 0 {
			live = captureDelivery{Status: "PARTIAL", Models: []captureObservedModel{{NativeID: "trial-model-1", ModelName: "Trial Model",
				Data:   supply.ModelData{Company: input.Scope.VendorName, OfficialID: "trial-model-1", Name: "Trial Model"},
				Fields: []captureField{proof}}}}
			live.Snapshot = captureRaw(map[string]any{"sourceProfile": captureSourceProfile{PriceRegion: "UNKNOWN", Sources: []captureTrialEntry{
				{captureSource: captureSource{Kind: "catalog", URL: input.Scope.CatalogURL, Verified: true}},
				{captureSource: captureSource{Kind: "mcp", URL: "https://docs.example.org/mcp", Verified: true, Tools: []string{"get_model"}}},
				{captureSource: captureSource{Kind: "pricing", URL: "https://prices.example.net/public"}},
				{captureSource: captureSource{Kind: "docs", URL: "https://docs.example.org/skipped", Verified: true}},
			}}})
			selection.URLs = append(selection.URLs, "https://docs.example.org/mcp", "https://prices.example.net/public")
		} else {
			for _, field := range live.Models[0].Fields {
				if field.Path == "official_id" {
					selection.URLs = []string{field.Candidate.SourceURL}
					break
				}
			}
		}
		live.BatchID, live.Vendor, live.Attempt = trial.BatchID, trial.Vendor, trial.Attempt
		if err = store.deliver(ctx, live); err != nil {
			t.Fatal(err)
		}
		queue, err := store.queue(ctx, 1, 10, "all", "", requestID, vendorID, true, false)
		if err != nil || queue["total"] != len(live.Models) {
			t.Fatalf("trial review queue %+v %v", queue, err)
		}
		var runs []struct {
			Label     string `json:"label"`
			CanEnable bool   `json:"canEnable"`
		}
		batches := queue["batches"].([]gin.H)
		if err = json.Unmarshal(batches[0]["vendorRuns"].(json.RawMessage), &runs); err != nil ||
			len(runs) != 1 || runs[0].Label != input.Scope.VendorName || !runs[0].CanEnable {
			t.Fatalf("trial progress not enableable: %+v %v", runs, err)
		}
		for _, urls := range [][]string{nil, {"https://other.example.org"}, {"https://prices.example.net/public"}, {selection.URLs[0], "https://127.0.0.1"}} {
			invalid := selection
			invalid.URLs = urls
			if !errors.Is(store.enableVendor(ctx, invalid), errCaptureInvalid) || listed() {
				t.Fatal("should reject unbound or unverified selection")
			}
		}
		if err = store.enableVendor(ctx, selection); err != nil || !listed() {
			t.Fatalf("failed to enable verified trial: %v", err)
		}
		if err = store.enableVendor(ctx, selection); err != nil {
			t.Fatal(err)
		}
		if _, err = start(captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
			RequestID: uuid.NewString(), Scope: captureScope{Kind: "vendors", Vendors: []string{vendorID}}}); err != nil {
			t.Fatal(err)
		}
		active, err := store.claimWithVendorSources(ctx, registry, true)
		if err != nil || active == nil || active.Vendor != vendorID || active.Scope.Kind != "vendors" || active.VendorSource == nil {
			t.Fatalf("enabled vendor was not claimable: %+v %v", active, err)
		}
		if source := active.VendorSource; source.PriceRegion != selection.PriceRegion || len(source.Sources) != len(selection.URLs) ||
			len(selection.URLs) == 3 && (captureJSON(source.Sources[1].Tools) != `["get_model"]` || source.Sources[2].Verified || captureJSON(source.ExcludedURLs) != `["https://docs.example.org/skipped"]`) {
			t.Fatalf("unexpected saved sources: %+v", source)
		}
		query := prefillRequest{prefillInput: prefillInput{Company: input.Scope.VendorName, OfficialID: live.Models[0].NativeID}}
		if err = store.prefillHints(ctx, &query); err != nil || captureJSON(query.VendorSource) != captureJSON(active.VendorSource) {
			t.Fatalf("saved sources missing from prefill: %+v %v", query, err)
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO public.standard_model(id,company,official_id,name) VALUES(801,$1,$2,'Trial Model')`, input.Scope.VendorName, live.Models[0].NativeID); err != nil {
			t.Fatal(err)
		}
		for _, scope := range []captureScope{{Kind: "model", ModelID: "801"}, {Kind: "all"}} {
			batch := uuid.NewString()
			if _, err = start(captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update", RequestID: batch, Scope: scope}); err != nil {
				t.Fatal(err)
			}
			next, e := store.claimWithVendorSources(ctx, nil, true)
			if e != nil || next == nil || next.BatchID != batch || next.Vendor != vendorID || captureJSON(next.VendorSource) != captureJSON(active.VendorSource) {
				t.Fatalf("%s did not dispatch selected sources: %+v %v", scope.Kind, next, e)
			}
			for {
				remaining, e := store.claim(ctx, registry)
				if e != nil {
					t.Fatal(e)
				}
				if remaining == nil {
					break
				}
			}
		}
		scheduled := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
			RequestID: uuid.NewString(), Scope: captureScope{Kind: "discover"}}
		if _, err = captureTransaction(ctx, db, func(tx *sql.Tx) (string, error) {
			return store.start(ctx, tx, scheduled, 0)
		}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i <= len(registry); i++ {
			next, e := store.claimWithVendorSources(ctx, registry, true)
			if e != nil || next == nil || next.BatchID != scheduled.RequestID {
				t.Fatalf("scheduled discovery claim: %+v %v", next, e)
			}
			if next.Vendor == vendorID && next.VendorSource != nil && captureJSON(next.VendorSource) == captureJSON(active.VendorSource) {
				return
			}
		}
		t.Fatal("scheduled discovery did not include the newly enabled vendor")
	})
	t.Run("employee prefill and price-only batches", func(t *testing.T) { testCaptureInteractive(t, store, registry) })
	t.Run("dispatch recovery", func(t *testing.T) { testCaptureDispatch(t, store, registry) })
	t.Run("review details", func(t *testing.T) { testCaptureReviewDetails(t, store) })
}

func testCaptureVendorRetry(t *testing.T, ctx context.Context, store captureStore, registry []captureVendor) {
	start := func(scope captureScope, actor int64) string {
		t.Helper()
		cmd := captureStart{Kind: "start", Protocol: captureProtocol, Action: "standard-model-update",
			RequestID: uuid.NewString(), Scope: scope}
		if _, err := captureTransaction(ctx, store.db, func(tx *sql.Tx) (string, error) {
			return store.start(ctx, tx, cmd, actor)
		}); err != nil {
			t.Fatal(err)
		}
		return cmd.RequestID
	}
	claim := func(batch string) captureDelivery {
		t.Helper()
		job, err := store.claimWithVendorSources(ctx, registry, true)
		if err != nil || job == nil || job.BatchID != batch {
			t.Fatalf("claim for %s: %+v %v", batch, job, err)
		}
		if job.Scope.Kind == "all" && (len(job.ModelIDs) != 1 || job.ModelIDs[0] != "org/Model+Preview-0813") {
			t.Fatalf("lost model scope %+v", job)
		}
		return captureDelivery{BatchID: batch, Vendor: job.Vendor, Attempt: job.Attempt, Status: "FAILED"}
	}
	empty := func() {
		t.Helper()
		if job, err := store.claimWithVendorSources(ctx, registry, true); job != nil || err != nil {
			t.Fatalf("unexpected extra claim %+v %v", job, err)
		}
	}
	deliver := func(d captureDelivery) {
		t.Helper()
		if err := store.deliver(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	batch := start(captureScope{Kind: "discover"}, 0)
	results := make(chan error, 2)
	first, second := claim(batch), claim(batch)
	for _, d := range []captureDelivery{first, second} {
		go func() { results <- store.deliver(ctx, d) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	for _, old := range []captureDelivery{first, second} {
		retry := claim(batch)
		if retry.Vendor != old.Vendor || retry.Attempt == old.Attempt {
			t.Fatalf("unexpected retry %+v after %+v", retry, old)
		}
		retry.Status = "SUCCEEDED"
		deliver(retry)
	}
	empty()

	single := captureScope{Kind: "vendors", Vendors: []string{"beta"}}
	for _, scope := range []captureScope{single, {Kind: "all"}} {
		batch := start(scope, 7)
		deliver(claim(batch))
		deliver(claim(batch))
		empty()
	}
	for _, tc := range []struct {
		scope    captureScope
		status   string
		snapshot json.RawMessage
		models   []captureObservedModel
	}{
		{single, "PARTIAL", nil, nil},
		{single, "FAILED", json.RawMessage(`{"failure":{"retryable":false}}`), nil},
		{single, "FAILED", nil, []captureObservedModel{{NativeID: "already-observed"}}},
		{captureScope{Kind: "model", ModelID: "10"}, "FAILED", nil, nil},
		{captureScope{Kind: "trial", VendorName: "Retry Test", OfficialURL: "https://retry.example.org"}, "FAILED", nil, nil},
	} {
		d := claim(start(tc.scope, 7))
		d.Status, d.Snapshot, d.Models = tc.status, tc.snapshot, tc.models
		deliver(d)
		empty()
	}
}
