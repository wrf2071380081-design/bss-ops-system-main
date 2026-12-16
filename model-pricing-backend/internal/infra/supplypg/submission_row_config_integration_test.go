package supplypg

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestSubmissionRowConfigSavesWithPGX(t *testing.T) {
	db := openSubmissionTestDB(t)
	ctx := context.Background()
	var supplierID, modelID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.supplier ORDER BY id LIMIT 1`).Scan(&supplierID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.standard_model ORDER BY id LIMIT 1`).Scan(&modelID); err != nil {
		t.Fatal(err)
	}
	store, err := NewSubmissionStore(db, "public")
	if err != nil {
		t.Fatal(err)
	}
	row := SubmissionRowConfigInput{
		ClientRowID: uuid.NewString(), StandardModelID: modelID, InterfaceModelID: "qa-row-config",
		BaseURL: "https://example.test/v1", APIKey: "fixture-key", Coefficient: "0.7500", Region: "CN",
	}
	t.Cleanup(func() {
		if err := store.DeleteRowConfig(ctx, supplierID, row.ClientRowID); err != nil {
			t.Errorf("delete test configuration: %v", err)
		}
	})
	id, err := store.SaveRowConfig(ctx, supplierID, 0, row)
	if err != nil {
		t.Fatal(err)
	}
	row.APIKey = "updated-fixture-key"
	if repeatedID, err := store.SaveRowConfig(ctx, supplierID, 0, row); err != nil || repeatedID != id {
		t.Fatalf("save same row: id=%d, want %d, error=%v", repeatedID, id, err)
	}
	var correctKey, unattached, untested bool
	err = db.QueryRowContext(ctx, `
SELECT test_api_key_enc = $2, submission_id IS NULL, test_job_id IS NULL AND connectivity_status IS NULL
FROM public.submission_row_with_config WHERE id = $1`, id, row.APIKey).Scan(&correctKey, &unattached, &untested)
	if err != nil || !correctKey || !unattached || !untested {
		t.Fatalf("saved row: key updated=%t, unattached=%t, untested=%t, error=%v", correctKey, unattached, untested, err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE public.submission_row_with_config
SET connectivity_status = 'PASS', connectivity_fingerprint = 'fixture' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	row.Coefficient, row.ResourceType = "0.6500", "fixture"
	if _, err := store.SaveRowConfig(ctx, supplierID, 0, row); err != nil {
		t.Fatal(err)
	}
	assertConnectivity := func(wantStatus, wantFingerprint string) {
		t.Helper()
		var status, fingerprint string
		err := db.QueryRowContext(ctx, `SELECT COALESCE(connectivity_status,''), COALESCE(connectivity_fingerprint,'')
FROM public.submission_row_with_config WHERE id = $1`, id).Scan(&status, &fingerprint)
		if err != nil || status != wantStatus || fingerprint != wantFingerprint {
			t.Fatalf("connectivity = (%q, %q), want (%q, %q), error=%v", status, fingerprint, wantStatus, wantFingerprint, err)
		}
	}
	assertConnectivity("PASS", "fixture")
	row.BaseURL = "https://changed.example.test/v1"
	if _, err := store.SaveRowConfig(ctx, supplierID, 0, row); err != nil {
		t.Fatal(err)
	}
	assertConnectivity("STALE", "")
	if _, err := store.SaveRowConfig(ctx, supplierID, 0, row); err != nil {
		t.Fatal(err)
	}
	assertConnectivity("STALE", "")
}
