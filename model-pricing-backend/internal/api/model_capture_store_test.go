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
	migration, err := os.ReadFile("../../migrations/000106_model_capture.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		"CREATE SCHEMA model_catalog;",
		"CREATE TABLE public.standard_model (id bigint PRIMARY KEY, company text NOT NULL, official_id text NOT NULL, name text NOT NULL);",
		string(migration),
		"INSERT INTO public.standard_model VALUES(10,'Original Studio','org/Model+Preview-0813','Platform Preview 0813');",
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
	if err != nil || job == nil || job.Vendor != "beta" {
		t.Fatalf("claim first %+v %v", job, err)
	}
	bad := captureDelivery{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: uuid.NewString(), Status: "FAILED"}
	if err = store.deliver(ctx, bad); !errors.Is(err, errCaptureStale) {
		t.Fatalf("bad delivery %v", err)
	}
	bad.Attempt = job.Attempt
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
	out, err := store.queue(ctx, 1, 10, "pending", "manual", key, "newstudio", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if out["pendingCount"].(int) != 1 {
		t.Fatalf("queue = %+v", out)
	}
	batches := out["batches"].([]gin.H)
	var progress []struct{ Vendor, Status string }
	if len(batches) != 1 || batches[0]["status"] != "partial" ||
		json.Unmarshal(batches[0]["vendorRuns"].(json.RawMessage), &progress) != nil ||
		len(progress) != 2 || progress[0].Vendor != "beta" || progress[0].Status != "FAILED" ||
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
	item := catalogQueueItem{ID: candidate.ID, Version: strconv.FormatInt(candidate.Version, 10), FieldIDs: []string{candidate.Profile.Fields[0].ID}}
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
	good.BatchID, good.Attempt = job.BatchID, job.Attempt
	if err = store.deliver(ctx, good); err != nil {
		t.Fatal(err)
	}
	var displayName string
	if err = db.QueryRowContext(ctx, `SELECT model_name FROM model_catalog.capture_candidates WHERE batch_id=$1`, job.BatchID).Scan(&displayName); err != nil || displayName != "Platform Preview 0813" {
		t.Fatalf("canonical platform name %q: %v", displayName, err)
	}
}
