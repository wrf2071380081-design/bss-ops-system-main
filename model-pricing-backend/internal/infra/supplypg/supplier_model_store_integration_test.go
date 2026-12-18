package supplypg

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestSupplierModelStoreDisplaysOwnAdmissionConnectivityAndOriginType(t *testing.T) {
	db, err := sql.Open("pgx", integrationTestDSN(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `
CREATE TEMP TABLE standard_model (id bigint, name text, official_id text, company text, model_type text);
CREATE TEMP TABLE resource (id bigint, standard_model_id bigint, supplier_id bigint, supplier_model_name text,
    region text, coefficient numeric, state text, ever_admitted boolean);
CREATE TEMP TABLE submission (id bigint, supplier_id bigint, kind text, status text);
CREATE TEMP TABLE submission_row_with_config (id bigint, submission_id bigint, resource_id bigint,
    supplier_id bigint, standard_model_id bigint, resource_type text);
CREATE TEMP TABLE operation_log (id bigint, entity_type text, entity_id bigint, action text, "after" jsonb);
CREATE TEMP TABLE test_job (id bigint, resource_id bigint, category text, created_by bigint, request_payload jsonb);
CREATE TEMP TABLE test_report (id bigint, resource_id bigint, test_job_id bigint, tested_at timestamptz,
    verdict text, connection_passed boolean, stress_passed boolean, connection_ms numeric(10,2), rps numeric, tps numeric);
INSERT INTO standard_model VALUES (11,'M','official-m','Model Co','TEXT');
INSERT INTO resource VALUES
    (101,11,21,'vendor-x','CN',0.68,'ADMITTED',true),
    (102,11,21,'vendor-y','CN',0.70,'OFFLINE',true),
    (103,11,22,'vendor-z','CN',0.70,'ADMITTED',true);
INSERT INTO submission VALUES (201,21,'MODEL_NEW','APPROVED'),(202,21,'MODEL_NEW','APPROVED'),(203,21,'PRICE_CHANGE','APPROVED');
INSERT INTO submission_row_with_config VALUES
    (301,201,101,21,11,'专属'),
    (302,202,101,21,11,'另一次申报'),
    (303,203,102,21,11,'改价类型');
INSERT INTO operation_log VALUES (1,'resource',101,'RESOURCE_REVISION','{"resource":{"origin_row_id":"301"}}');
INSERT INTO test_job VALUES
    (401,101,'protocolprobe',21,'{"source":"SUPPLIER"}'),
    (402,101,'stress',21,'{"source":"SUPPLIER"}'),
    (403,101,'protocolprobe',22,'{"source":"SUPPLIER"}'),
    (404,101,'protocolprobe',7,'{"source":"INTERNAL"}'),
    (405,102,'protocolprobe',7,'{"source":"INTERNAL"}'),
    (406,101,'protocolprobe',21,'{"source":"SUPPLIER"}');
INSERT INTO test_report VALUES
    (501,101,401,'2026-12-01','fail',false,NULL,0,NULL,NULL),
    (502,101,402,'2026-12-03','pass',true,true,42,30,500),
    (503,101,403,'2026-12-04','pass',true,NULL,80,NULL,NULL),
    (504,101,404,'2026-12-05','pass',true,NULL,90,NULL,NULL),
    (505,102,405,'2026-12-05','pass',true,NULL,50,NULL,NULL),
    (506,101,406,'2026-12-02',NULL,NULL,NULL,NULL,NULL,NULL);
`); err != nil {
		t.Fatal(err)
	}
	store, err := NewSupplierModelStore(db, "pg_temp")
	if err != nil {
		t.Fatal(err)
	}
	rows, total, err := store.List(ctx, 21, 1, 10)
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("supplier list changed scope or count: %+v %d %v", rows, total, err)
	}
	selected := rows[0]
	if selected.ResourceType != "专属" {
		t.Fatalf("resource type should come from the origin row, got %q", selected.ResourceType)
	}
	if got := selected.AdmissionConnectivity; got == nil || got.Passed != nil || got.ConnectionMS != nil {
		t.Fatalf("the latest supplier connectivity record should keep its missing fields: %+v", got)
	}
	if !selected.ConnectionPassed || selected.ConnectionMS == nil || *selected.ConnectionMS != "90.00" {
		t.Fatalf("existing report fields used by quote readiness changed: %+v", selected)
	}
	if rows[1].AdmissionConnectivity != nil || rows[1].ResourceType != "" {
		t.Fatalf("internal test and price change should not provide these display fields: %+v", rows[1])
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM test_report WHERE id=506"); err != nil {
		t.Fatal(err)
	}
	rows, _, err = store.List(ctx, 21, 1, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("supplier list unavailable: %+v %v", rows, err)
	}
	if got := rows[0].AdmissionConnectivity; got == nil || got.Passed == nil || *got.Passed || got.ConnectionMS == nil || *got.ConnectionMS != "0.00" {
		t.Fatalf("a failed supplier test and zero latency must be kept together: %+v", got)
	}
}

// 供应商模型列表的可见行规则集成校验（opt-in）：
//
//	SUPPLIER_MODEL_TEST_DSN="postgres://app:***@localhost:5433/model_bss?sslmode=disable" \
//	  go test ./internal/infra/supplypg -run TestSupplierModelStoreVisibility -v
//
// 规则来自原型 sPortalResourceRows()：
//   - 待测试/待接入且从没接入过、也没有「通过」申报的资源 → 不显示；
//   - 有过 APPROVED 申报（行里带该标准模型）→ 显示；
//   - ever_admitted=true 或 已接入/已下架 → 显示。
//
// 顺带确认 company / model_type 有带出来（原型表格要用）。
func TestSupplierModelStoreVisibility(t *testing.T) {
	dsn := os.Getenv("SUPPLIER_MODEL_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUPPLIER_MODEL_TEST_DSN to run supplier model store test")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	store, err := NewSupplierModelStore(db, "public")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	ctx := t.Context()

	var supplierID, modelID int64
	if err := db.QueryRowContext(ctx,
		`INSERT INTO public.supplier (name, region) VALUES ('单测主体-模型列表', 'CN') RETURNING id`).Scan(&supplierID); err != nil {
		t.Skipf("insert supplier: %v", err)
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM public.submission WHERE supplier_id = $1`, supplierID)
		_, _ = db.ExecContext(ctx, `DELETE FROM public.resource WHERE supplier_id = $1`, supplierID)
		_, _ = db.ExecContext(ctx, `DELETE FROM public.supplier WHERE id = $1`, supplierID)
	}()
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.standard_model LIMIT 1`).Scan(&modelID); err != nil {
		t.Skipf("no standard model: %v", err)
	}
	var resourceID int64
	if err := db.QueryRowContext(ctx, `
INSERT INTO public.resource (standard_model_id, supplier_id, supplier_model_name, standard_model_name_snapshot, region, coefficient, state, ever_admitted)
VALUES ($1, $2, 'vendor-x', '标准模型', 'CN', 0.68, 'PENDING_TEST', false) RETURNING id`, modelID, supplierID).Scan(&resourceID); err != nil {
		t.Fatalf("insert resource: %v", err)
	}

	// 1) 待测试 + 没接入过 + 没申报 → 不显示
	rows, total, err := store.List(ctx, supplierID, 1, 50)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if total != 0 || len(rows) != 0 {
		t.Fatalf("未接入且无通过申报的资源不该显示，实际 total=%d rows=%d", total, len(rows))
	}

	// 2) 有 APPROVED 申报（行里带同一标准模型）→ 显示
	var submissionID int64
	if err := db.QueryRowContext(ctx, `
INSERT INTO public.submission (supplier_id, kind, region, status, revision)
VALUES ($1, 'MODEL_NEW', 'CN', 'APPROVED', 1) RETURNING id`, supplierID).Scan(&submissionID); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO public.submission_row (submission_id, standard_model_id, supplier_model_name, coefficient)
VALUES ($1, $2, 'vendor-x', 0.68)`, submissionID, modelID); err != nil {
		t.Fatalf("insert submission row: %v", err)
	}
	rows, total, err = store.List(ctx, supplierID, 1, 50)
	if err != nil {
		t.Fatalf("list after submission: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0].ID != itoa64(resourceID) {
		t.Fatalf("有通过申报后应显示该资源，实际 total=%d rows=%+v", total, rows)
	}
	if rows[0].Company == "" || rows[0].ModelType == "" {
		t.Fatalf("company / model_type 没带出来：%+v", rows[0])
	}

	// 3) ever_admitted=true 也可见（不再依赖申报）
	if _, err := db.ExecContext(ctx, `UPDATE public.resource SET ever_admitted = true WHERE id = $1`, resourceID); err != nil {
		t.Fatalf("update resource: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM public.submission WHERE supplier_id = $1`, supplierID); err != nil {
		t.Fatalf("delete submission: %v", err)
	}
	if _, total, err = store.List(ctx, supplierID, 1, 50); err != nil || total != 1 {
		t.Fatalf("曾接入的资源应显示，实际 total=%d err=%v", total, err)
	}

	// 4) 分页与计数一致
	if _, total, err = store.List(ctx, supplierID, 2, 1); err != nil || total != 1 {
		t.Fatalf("分页时总数应保持 1，实际 total=%d err=%v", total, err)
	}
}
