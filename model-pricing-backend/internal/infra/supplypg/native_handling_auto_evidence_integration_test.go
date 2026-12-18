package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
)

func TestAutomaticNativeEvidenceBinding(t *testing.T) {
	db, err := sql.Open("pgx", integrationTestDSN(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
CREATE TEMP TABLE resource (
	id bigint, supplier_id bigint, standard_model_id bigint, region text, supplier_model_name text,
	coefficient numeric(5,4), buyer_id bigint, state text, ever_admitted boolean,
	latest_test_report_id bigint, created_at timestamptz, updated_at timestamptz, updated_by bigint, request_id text
);
CREATE TEMP TABLE supplier (id bigint, name text, region text, status text);
CREATE TEMP TABLE internal_staff (id bigint, name text);
CREATE TEMP TABLE operation_log (
	id bigint GENERATED ALWAYS AS IDENTITY, entity_type text, entity_id bigint, action text,
	operator_id bigint, "before" jsonb, "after" jsonb, reason text, request_id text, created_at timestamptz,
	operator_name_snapshot text
);
CREATE TEMP TABLE submission (id bigint, kind text, supplier_id bigint, region text, status text, revision bigint);
CREATE TEMP TABLE onboarding_flow (id bigint, kind text, owner_id bigint, status text, current_node text);
CREATE TEMP TABLE onboarding_node (id bigint, flow_id bigint, node_key text, status text, enabled boolean, assignee_id bigint);
CREATE TEMP TABLE submission_row_with_config (
	id bigint, submission_id bigint, resource_id bigint, row_status text, test_job_id bigint,
	stress_job_id bigint, test_fingerprint text, stress_fingerprint text, connectivity_fingerprint text,
	connectivity_status text, connectivity_note text, test_report_id bigint,
	standard_model_id bigint, supplier_model_name text, coefficient numeric(5,4)
);
CREATE TEMP TABLE test_job AS SELECT * FROM public.test_job WITH NO DATA;
CREATE TEMP TABLE test_report AS SELECT * FROM public.test_report WITH NO DATA;
ALTER TABLE test_report ALTER COLUMN id SET NOT NULL, ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (START WITH 101);
INSERT INTO supplier VALUES (21,'Supplier','CN','ACTIVE');
INSERT INTO internal_staff VALUES (8,'Operator');
INSERT INTO submission VALUES (61,'MODEL_NEW',21,'CN','PROCESSING',2);
INSERT INTO onboarding_flow VALUES (81,'SUPPLIER',21,'PROCESSING','CONFIG');
INSERT INTO onboarding_node VALUES (82,81,'CONFIG','IN_PROGRESS',true,8);
INSERT INTO submission_row_with_config (id,submission_id,resource_id,row_status,test_job_id,test_fingerprint,
	standard_model_id,supplier_model_name,coefficient)
VALUES (71,61,31,'ADMITTED',91,'approved-target',11,'vendor-model',0.8);
INSERT INTO test_job (id,resource_id,category,status,target_fingerprint,created_by,request_payload)
VALUES (91,31,'protocolprobe','RUNNING','approved-target',8,'{"source":"INTERNAL"}'),
       (92,31,'stress','RUNNING','other-target',8,'{"source":"INTERNAL"}'),
       (93,31,'stress','RUNNING','approved-target',8,'{"source":"INTERNAL"}');
`)
	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	exec(`INSERT INTO pg_temp.resource VALUES(31,21,11,'CN','vendor-model',0.8,8,'ADMITTED',true,NULL,$1,$1,8,'fixture')`, now)
	resource := &supply.Resource{
		ID: "31", SupplierID: "21", StandardModelID: "11", Region: "CN", SupplierModelID: "vendor-model",
		Coefficient: "0.8000", BuyerID: "8", State: "ADMITTED", EverAdmitted: true, Revision: 1,
		FormalConfigID: "41", FormalConfigRevision: 1, OriginRowID: "71", OriginRowVersion: 2, TargetVersion: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	approval, err := json.Marshal(NativeApproval{
		Contract: "supply.handling_approval", SubmissionID: "61", SourceRevision: 2,
		SupplierID: "21", Region: "CN", Kind: "MODEL_NEW", FlowID: "81", NodeID: "82", AssigneeID: "8",
		Rows: []NativeApprovedRow{{ID: "71", ResourceID: "31", ModelID: "11", Model: "vendor-model", Coefficient: "0.8000", Fingerprint: "approved-target"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	control, err := json.Marshal(resourceControlFrom(resource, "FIXTURE"))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO pg_temp.operation_log(entity_type,entity_id,action,operator_id,"after",reason,request_id,created_at)
VALUES('submission',61,'APPROVE',8,$1,'fixture','fixture',$3),
      ('resource',31,'RESOURCE_REVISION',8,$2,'fixture','fixture',$3)`, string(approval), string(control), now)
	state, err := NewResourceStateStore("pg_temp", func(ctx context.Context, tx *sql.Tx, e ResourceStateLog) error {
		var before any
		if len(e.Before) > 0 {
			before = string(e.Before)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO pg_temp.operation_log
(entity_type,entity_id,action,operator_id,"before","after",reason,request_id,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, e.EntityType, e.EntityID, e.Action, e.ActorID, before, string(e.After), e.Reason, e.RequestID, e.OccurredAt)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewTestPlatformStore(db, "pg_temp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store.WithResourceState(state)
	complete := func(job string, category tpdomain.Category, connectivityPassed bool) string {
		t.Helper()
		report, err := store.CompleteJob(ctx, tpdomain.Completion{
			JobID: job, ResourceID: "31", Category: category, FinalStatus: "SUCCEEDED",
			Outcome: tpdomain.Outcome{ConnectivityPassed: connectivityPassed}, ReportJSON: []byte("{}"),
			TestedBy: "8", FinishedAt: time.Now().UTC(),
		})
		if err != nil || report == "" {
			t.Fatalf("job %s should save its report: %q, %v", job, report, err)
		}
		return report
	}
	check := func(reportID string, revision uint64) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := state.Current(ctx, tx, "31")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "ADMITTED" || !got.EverAdmitted || got.LatestReportID != reportID || got.Revision != revision {
			t.Fatalf("report %q revision %d expected with admission preserved: %+v", reportID, revision, got)
		}
		if reportID != "" {
			native := &NativeHandling{State: state}
			ref, err := native.SelectedReport(ctx, tx, got)
			if err != nil || ref == nil || !ref.Valid || ref.StressReportID != reportID || ref.BaselineReportID == reportID {
				t.Fatalf("expected a valid pair: %+v, %v", ref, err)
			}
		}
	}
	complete("91", tpdomain.CategoryProtocolProbe, true)
	check("", 1)
	complete("92", tpdomain.CategoryStress, false)
	check("", 1)
	reportID := complete("93", tpdomain.CategoryStress, false)
	check(reportID, 2)
	if repeated := complete("93", tpdomain.CategoryStress, false); repeated != reportID {
		t.Fatalf("duplicate completion changed report ID: %s -> %s", reportID, repeated)
	}
	check(reportID, 2)

	// Simulate a pending resource whose pair finished before automatic binding was enabled.
	exec(`DELETE FROM pg_temp.operation_log WHERE entity_type='resource' AND id>2;
UPDATE pg_temp.resource SET state='PENDING_ACCESS',ever_admitted=false,latest_test_report_id=NULL,updated_at=created_at;
UPDATE pg_temp.submission_row_with_config SET row_status='CONFIGURED';`)
	resource.State, resource.EverAdmitted = "PENDING_ACCESS", false
	control, err = json.Marshal(resourceControlFrom(resource, "FIXTURE"))
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE pg_temp.operation_log SET "after"=$1 WHERE id=2`, string(control))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stage := &testEvidenceAdmission{state: state, tx: tx, reportID: reportID, t: t}
	writer := NewResourceStageWriter(state, func(context.Context) (*sql.Tx, error) { return tx, nil }, stage, stage)
	receipt, err := writer.Apply(ctx, supply.WriteMeta{ActorID: "8", Reason: "fixture", RequestID: "admit"}, "21", "CONFIRM", "checked",
		supply.ResourceStageItem{ResourceID: "31", ExpectedRevision: "1"})
	if err != nil || receipt == nil || receipt.Stage != "ADMITTED" || receipt.Revision != "3" {
		t.Fatalf("expected registration to see the new evidence revision: %+v, %v", receipt, err)
	}
}

type testEvidenceAdmission struct {
	stageBinder
	state    *ResourceStateStore
	tx       *sql.Tx
	reportID string
	t        *testing.T
}

func (a *testEvidenceAdmission) Admit(ctx context.Context, _ supply.WriteMeta, cmd supply.ResourceAdmissionCommand) (*supply.Resource, error) {
	r, err := a.state.Current(ctx, a.tx, cmd.ResourceID)
	if err != nil {
		return nil, err
	}
	if r.LatestReportID != a.reportID || r.Revision != 2 || cmd.ExpectedRevision != r.Revision {
		a.t.Fatalf("registration passed mismatched evidence/version: %+v, %+v", cmd, r)
	}
	r.Revision++
	return r, nil
}
