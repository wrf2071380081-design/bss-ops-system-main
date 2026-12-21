package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"model_bss/internal/domain/supply"
)

func TestSubmissionReportsAtomicPublication(t *testing.T) {
	dsn := os.Getenv("SUPPLIER_REPORT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	schema := "report_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Error(err)
			return
		}
		defer db.Close()
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	fixture := `
CREATE TABLE supplier(id bigint PRIMARY KEY);
CREATE TABLE submission(id bigint PRIMARY KEY,supplier_id bigint,kind text,status text,revision bigint,updated_at timestamptz,submitted_at timestamptz,submitter_name text,submitter_account_id bigint);
CREATE TABLE standard_model(id bigint PRIMARY KEY,name text,status text);
CREATE TABLE resource(id bigint PRIMARY KEY,supplier_id bigint,standard_model_id bigint,supplier_model_name text,region text);
CREATE TABLE test_job(id bigint PRIMARY KEY,status text,verdict text,target_fingerprint text);
CREATE TABLE test_report(test_job_id bigint,resource_id bigint);
CREATE TABLE submission_row_with_config(id bigint PRIMARY KEY,submission_id bigint,supplier_id bigint,standard_model_id bigint,supplier_model_name text,region text,row_status text,resource_id bigint,test_job_id bigint,connectivity_status text,connectivity_fingerprint text);
INSERT INTO supplier VALUES(1),(2);
INSERT INTO submission VALUES(3,1,'MODEL_NEW','DRAFT',1,now(),NULL,NULL,NULL);
INSERT INTO standard_model VALUES(4,'model','ACTIVE');
INSERT INTO resource VALUES(5,1,4,'model','CN'),(9,2,4,'model','CN');
INSERT INTO test_job VALUES(6,'SUCCEEDED','pass','fingerprint');
INSERT INTO test_report VALUES(6,5);
INSERT INTO submission_row_with_config VALUES(7,3,1,4,'model','CN','PENDING',5,6,'PASS','fingerprint');
`
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("SET LOCAL search_path TO " + schema); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(fixture); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../../migrations/20261218120000_supplier_submission_report.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := tx.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	store, err := NewSubmissionStore(db, schema)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(row int64, upload func() error) (int64, error) {
		id := uuid.NewString()
		return store.SubmitWithReports(ctx, 1, 3, 1, []string{"DRAFT"}, "PENDING_APPROVAL", "supplier", 14,
			[]SubmissionReport{{ID: id, RowID: row, Name: "readme.HTML", Size: 42, ObjectKey: "supplier-performance-reports/test/3/7/" + id}}, upload)
	}
	uploadFailed := errors.New("failed second upload")
	if _, err := submit(7, func() error { return uploadFailed }); !errors.Is(err, uploadFailed) {
		t.Fatalf("failure was not propagated: %v", err)
	}
	reports, err := store.SubmissionReports(ctx, 1, 3, 7, 0, "")
	if err != nil || len(reports) != 0 {
		t.Fatalf("partial attachment committed: %v %v", reports, err)
	}
	if _, err := submit(8, func() error { t.Error("uploaded for wrong row"); return nil }); !errors.Is(err, supply.ErrRevisionConflict) {
		t.Fatalf("unknown row must be rejected: %v", err)
	}
	if revision, err := submit(7, func() error { return nil }); err != nil || revision != 2 {
		t.Fatalf("submit returned revision %d: %v", revision, err)
	}
	if _, err := submit(7, func() error { t.Error("uploaded a duplicate batch"); return nil }); !errors.Is(err, supply.ErrRevisionConflict) {
		t.Fatalf("replay must be rejected: %v", err)
	}
	reports, err = store.SubmissionReports(ctx, 1, 3, 7, 0, "")
	if err != nil || len(reports) != 1 || reports[0].Name != "readme.HTML" || reports[0].Revision != 2 {
		t.Fatalf("unexpected attachment projection: %v %v", reports, err)
	}
	id := reports[0].ID
	for _, route := range []struct {
		supplier, sub, row, resource int64
		want                         int
	}{
		{2, 3, 7, 0, 0}, {1, 3, 8, 0, 0}, {0, 3, 7, 0, 1}, {0, 0, 0, 5, 1}, {0, 0, 0, 9, 0},
	} {
		found, err := store.SubmissionReports(ctx, route.supplier, route.sub, route.row, route.resource, id)
		if err != nil || len(found) != route.want {
			t.Fatalf("attachment scope %v: %v %v", route, found, err)
		}
	}
	if _, err := db.Exec("DELETE FROM " + schema + ".submission_row_with_config WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	history, err := store.SubmissionReports(ctx, 1, 3, 0, 0, id)
	if err != nil || len(history) != 1 || history[0].RowID != 7 {
		t.Fatalf("historical attachment lost after deleting the source row: %v %v", history, err)
	}
	down, err := os.ReadFile("../../../migrations/20261218120000_supplier_submission_report.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	rollback, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer rollback.Rollback()
	if _, err := rollback.Exec("SET LOCAL search_path TO " + schema); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := rollback.Exec(string(down)); err != nil {
			t.Fatal(err)
		}
	}
}
