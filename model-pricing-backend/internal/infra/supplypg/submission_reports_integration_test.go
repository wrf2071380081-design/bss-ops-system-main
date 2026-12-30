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
CREATE TABLE submission(id bigint PRIMARY KEY,supplier_id bigint,kind text,status text,revision bigint,updated_at timestamptz,submitted_at timestamptz,submitter_name text,submitter_account_id bigint,region text DEFAULT 'CN');
CREATE TABLE standard_model(id bigint PRIMARY KEY,name text,status text);
CREATE TABLE resource(id bigint PRIMARY KEY,supplier_id bigint,standard_model_id bigint,supplier_model_name text,region text,coefficient numeric,state text,ever_admitted boolean,flow_id bigint,updated_at timestamptz);
CREATE TABLE operation_log(entity_type text,entity_id bigint,action text,id bigint GENERATED ALWAYS AS IDENTITY,"after" jsonb);
CREATE TABLE test_job(id bigint PRIMARY KEY,status text,verdict text,target_fingerprint text,resource_id bigint);
CREATE TABLE test_report(test_job_id bigint,resource_id bigint);
CREATE TABLE submission_row_with_config(id bigint PRIMARY KEY,submission_id bigint,supplier_id bigint,standard_model_id bigint,supplier_model_name text,region text,row_status text,resource_id bigint,test_job_id bigint,connectivity_status text,connectivity_fingerprint text,client_row_id uuid,resource_type text,coefficient numeric,sort_order int DEFAULT 0,decision text DEFAULT 'PENDING',stress_job_id bigint);
INSERT INTO supplier VALUES(1),(2);
INSERT INTO submission VALUES(3,1,'MODEL_NEW','DRAFT',1,now(),NULL,NULL,NULL);
INSERT INTO standard_model VALUES(4,'model','ACTIVE');
INSERT INTO resource VALUES(5,1,4,'model','CN',0,'PENDING_TEST',false,NULL,now()),(9,2,4,'model','CN',1,'ADMITTED',true,NULL,now());
INSERT INTO test_job VALUES(6,'SUCCEEDED','pass','fingerprint',5);
INSERT INTO test_report VALUES(6,5);
INSERT INTO submission_row_with_config VALUES(7,3,1,4,'model','CN','PENDING',5,6,'PASS','fingerprint','6e08554a-89a3-461c-9eba-2638ad82db30',NULL,0);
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
	if _, err := submit(7, func() error { t.Error("uploaded before validating resource type"); return nil }); !errors.Is(err, ErrInvalidSubmissionResourceType) {
		t.Fatalf("missing resource type must be rejected: %v", err)
	}
	if _, err := db.Exec("UPDATE " + schema + ".submission_row_with_config SET resource_type='官 Key' WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	if _, err := submit(7, func() error { t.Error("uploaded before validating multiplier"); return nil }); !errors.Is(err, ErrInvalidSubmissionQuoteMultiplier) {
		t.Fatalf("zero quote multiplier must be rejected: %v", err)
	}
	if _, err := db.Exec("UPDATE " + schema + ".submission_row_with_config SET coefficient=0.750 WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO " + schema + `.submission_row_with_config
VALUES(8,3,1,4,'other-model-id','CN','PENDING',NULL,NULL,NULL,NULL,'81426820-51db-41ca-9804-18b4f60c5e18','官 Key',0.75)`); err != nil {
		t.Fatal(err)
	}
	if _, err := submit(7, func() error { t.Error("uploaded before checking duplicate rows"); return nil }); !errors.Is(err, ErrDuplicateSubmissionRows) {
		t.Fatalf("duplicate rows must be rejected: %v", err)
	}
	if _, err := db.Exec("DELETE FROM " + schema + ".submission_row_with_config WHERE id=8"); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"PENDING_TEST", "PENDING_ACCESS", "ADMITTED", "OFFLINE"} {
		conflictTx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer conflictTx.Rollback()
			if _, err := conflictTx.Exec("SET LOCAL search_path TO " + schema); err != nil {
				t.Fatal(err)
			}
			if _, err := conflictTx.Exec(`INSERT INTO submission VALUES(21,1,'MODEL_NEW','PROCESSING',1,now(),now(),NULL,NULL);
INSERT INTO submission_row_with_config VALUES(22,21,1,4,'different-interface','OVERSEAS','PENDING',23,NULL,NULL,NULL,gen_random_uuid(),'官 Key',0.75,0,'APPROVED');
INSERT INTO operation_log(entity_type,entity_id,action,"after")
VALUES ('resource',23,'RESOURCE_REVISION','{"resource":{"origin_row_id":"22"}}');`); err != nil {
				t.Fatal(err)
			}
			if _, err := conflictTx.Exec(`INSERT INTO resource VALUES(23,1,4,'different-interface','OVERSEAS',0.75,$1,$1 IN ('ADMITTED','OFFLINE'),31,now())`, state); err != nil {
				t.Fatal(err)
			}
			err = CheckSubmissionResourceConflicts(ctx, conflictTx, schema, 1, 3, nil)
			var conflict *SubmissionResourceConflictsError
			if !errors.As(err, &conflict) || len(conflict.Conflicts) != 1 || conflict.Conflicts[0].RowID != "7" {
				t.Fatalf("%s resource did not block submission: %v", state, err)
			}
			if state == "OFFLINE" && !strings.Contains(err.Error(), "请在原资源申请上架") {
				t.Fatalf("missing relisting guidance: %v", err)
			}
		}()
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
	t.Run("withdraw keeps the submitted evidence and seals the original", func(t *testing.T) {
		withdraw := func(supplier, revision int64) (int64, error) {
			return store.Transition(ctx, supplier, 3, revision, []string{"PENDING_APPROVAL", "PENDING_TEST"}, "WITHDRAWN", false, "", 14)
		}
		for _, input := range [][2]int64{{1, 1}, {2, 2}} {
			if _, err := withdraw(input[0], input[1]); !errors.Is(err, supply.ErrRevisionConflict) {
				t.Fatalf("stale version or other supplier can withdraw: %v", err)
			}
		}
		if _, err := db.Exec("INSERT INTO " + schema + ".test_job VALUES(26,'QUEUED',NULL,'fingerprint',5)"); err != nil {
			t.Fatal(err)
		}
		if _, err := withdraw(1, 2); !errors.Is(err, supply.ErrTestInProgress) {
			t.Fatalf("queued test not yet attached to the row must block withdrawal: %v", err)
		}
		if _, err := db.Exec("UPDATE " + schema + ".test_job SET status='SUCCEEDED' WHERE id=26"); err != nil {
			t.Fatal(err)
		}
		if got, err := withdraw(1, 2); got != 3 || err != nil {
			t.Fatalf("withdraw revision=%d error=%v", got, err)
		}
		if _, err := store.Transition(ctx, 1, 3, 3, []string{"WITHDRAWN"}, "PENDING_APPROVAL", true, "supplier", 14); !errors.Is(err, supply.ErrRevisionConflict) {
			t.Fatalf("closed submission can be resubmitted: %v", err)
		}
		if _, err := store.DeleteAttachedRowConfig(ctx, 1, 3, 7, 3); !errors.Is(err, supply.ErrRevisionConflict) {
			t.Fatalf("closed submission rows can be deleted: %v", err)
		}
		history, err := store.SubmissionReports(ctx, 1, 3, 7, 0, "")
		if err != nil || len(history) != 1 || history[0].ID != id || history[0].Revision != 2 {
			t.Fatalf("withdrawal changed submitted evidence: %v %v", history, err)
		}
	})
	t.Run("concurrent submissions", func(t *testing.T) {
		setup, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer setup.Rollback()
		if _, err := setup.Exec("SET LOCAL search_path TO " + schema); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Exec(`
INSERT INTO submission(id,supplier_id,kind,status,revision,updated_at,submitted_at,submitter_name,submitter_account_id)
SELECT n,1,'MODEL_NEW','DRAFT',1,now(),NULL,NULL,NULL FROM generate_series(31,32) n;
INSERT INTO submission VALUES
 (33,1,'MODEL_NEW','PENDING_APPROVAL',1,now(),now(),NULL,NULL),
 (34,1,'MODEL_NEW','REJECTED',1,now(),now(),NULL,NULL),
 (35,1,'MODEL_NEW','WITHDRAWN',1,now(),now(),NULL,NULL);
INSERT INTO resource
SELECT n,1,4,'model','CN',0.75,'PENDING_TEST',false,NULL,now() FROM generate_series(41,42) n;
INSERT INTO resource VALUES(43,1,4,'model','CN',0.75,'PENDING_TEST',false,31,now());
INSERT INTO test_report VALUES(6,41),(6,42);
INSERT INTO submission_row_with_config
SELECT n,n-30,1,4,'model','CN','PENDING',n-20,6,'PASS','fingerprint',gen_random_uuid(),'号池',0.75,0,'PENDING',NULL
FROM generate_series(61,62) n;
INSERT INTO submission_row_with_config VALUES
 (63,33,1,4,'model','CN','CANCELED',NULL,NULL,NULL,NULL,gen_random_uuid(),'号池',0.75,0,'PENDING'),
 (64,34,1,4,'model','CN','REJECTED',43,NULL,NULL,NULL,gen_random_uuid(),'号池',0.75,0,'REJECTED'),
 (65,35,1,4,'model','CN','PENDING',NULL,NULL,NULL,NULL,gen_random_uuid(),'号池',0.75,0,'PENDING');`); err != nil {
			t.Fatal(err)
		}
		if err := setup.Commit(); err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{})
		results := make(chan error, 2)
		for _, draftID := range []int64{31, 32} {
			go func() {
				<-ready
				_, err := store.Transition(ctx, 1, draftID, 1, []string{"DRAFT"}, "PENDING_APPROVAL", true, "supplier", 14)
				results <- err
			}()
		}
		close(ready)
		success, conflicts := 0, 0
		for range 2 {
			var conflict *SubmissionResourceConflictsError
			switch err := <-results; {
			case err == nil:
				success++
			case errors.As(err, &conflict) && strings.Contains(err.Error(), "已有待审批申报"):
				conflicts++
			default:
				t.Fatalf("unexpected concurrent submission error: %v", err)
			}
		}
		if success != 1 || conflicts != 1 {
			t.Fatalf("concurrent results: %d submitted, %d conflicts", success, conflicts)
		}
		var losingID int64
		if err := db.QueryRow("SELECT id FROM " + schema + ".submission WHERE id IN (31,32) AND status='DRAFT' AND revision=1").Scan(&losingID); err != nil {
			t.Fatal(err)
		}
		_, err = store.SubmitWithReports(ctx, 1, losingID, 1, []string{"DRAFT"}, "PENDING_APPROVAL", "supplier", 14,
			[]SubmissionReport{{ID: uuid.NewString(), RowID: losingID + 30, Name: "report.html", Size: 1, ObjectKey: "test/report.html"}},
			func() error { t.Error("uploaded before detecting a pending conflict"); return nil })
		var conflict *SubmissionResourceConflictsError
		if !errors.As(err, &conflict) {
			t.Fatalf("submission with attachments did not detect a pending conflict: %v", err)
		}
	})
	t.Run("withdraw rechecks after approval changes the locked header", func(t *testing.T) {
		approval, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer approval.Rollback()
		if _, err := approval.Exec("SELECT id FROM " + schema + ".supplier WHERE id=1 FOR NO KEY UPDATE"); err != nil {
			t.Fatal(err)
		}
		if _, err := approval.Exec("UPDATE " + schema + ".submission SET status='PROCESSING',revision=2 WHERE id=33"); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() {
			_, err := store.Transition(ctx, 1, 33, 1, []string{"PENDING_APPROVAL"}, "WITHDRAWN", false, "", 14)
			result <- err
		}()
		if err := approval.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-result; !errors.Is(err, supply.ErrRevisionConflict) {
			t.Fatalf("approval that won the lock should block withdrawal: %v", err)
		}
	})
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
