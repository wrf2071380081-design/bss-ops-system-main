package supplypg

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	tpdomain "model_bss/internal/domain/testplatform"
)

// TestInternalRetestUsesSupplierTarget 钉死任务 21 的根因：
// 内部补测必须用**供应商申报时提供的那套 URL/Key**。否则 TargetFingerprint 与申报行的
// test_fingerprint 不同源，pair() 的三方相等永远不成立 → 成对证据 invalid →
// quote_readiness 恒为 TESTS_REQUIRED、报价候选恒为 0。
//
// 用独立 schema（跑完 DROP）建最小表，不碰 public 里的演示数据。
func TestInternalRetestUsesSupplierTarget(t *testing.T) {
	if os.Getenv("BSS_LOCAL_INTEGRATION_DB") != "model_bss" {
		t.Skip("需要本机 PostgreSQL：BSS_LOCAL_INTEGRATION_DB=model_bss")
	}
	db, err := sql.Open("pgx", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const schema = "uat21_retest_target"
	if _, err := db.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) }()

	tables := []string{"resource", "submission", "submission_row", "supplier",
		"supplier_test_config_group", "onboarding_flow", "onboarding_node", "standard_model"}
	for _, table := range tables {
		if _, err := db.ExecContext(ctx,
			`CREATE TABLE `+schema+`.`+table+` (LIKE public.`+table+` INCLUDING DEFAULTS)`); err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
	}

	const (
		modelID  = int64(9911)
		assignee = "9911"
		baseURL  = "https://supplier.example/v1"
		apiKey   = "sk-supplier-snapshot"
	)
	statements := []string{
		`INSERT INTO ` + schema + `.supplier(id,name,region,status) VALUES(9911,'同源供应商','CN','ACTIVE')`,
		`INSERT INTO ` + schema + `.standard_model(id,official_id,name,company,model_type,status)
		   VALUES(9911,'deepseek-v3','DeepSeek-V3','DeepSeek','TEXT','ACTIVE')`,
		`INSERT INTO ` + schema + `.submission(id,supplier_id,region,status,kind) VALUES(9911,9911,'CN','PROCESSING','MODEL_NEW')`,
		`INSERT INTO ` + schema + `.onboarding_flow(id,kind,owner_id,status,current_node) VALUES(9911,'SUPPLIER',9911,'PROCESSING','CONFIG')`,
		`INSERT INTO ` + schema + `.onboarding_node(id,flow_id,node_key,status,assignee_id,enabled) VALUES(9911,9911,'CONFIG','IN_PROGRESS',9911,true)`,
		`INSERT INTO ` + schema + `.supplier_test_config_group(id,supplier_id,name,base_url,api_key_enc,enabled)
		   VALUES(9911,9911,'同源测试组','https://supplier.example/v1','sk-supplier-snapshot',true)`,
		`INSERT INTO ` + schema + `.resource(id,supplier_id,standard_model_id,supplier_model_name,standard_model_name_snapshot,region,coefficient,state,ever_admitted,buyer_id)
		   VALUES(9911,9911,9911,'deepseek-v3','DeepSeek-V3','CN',0.75,'PENDING_TEST',false,9911)`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	// 申报行快照 = 供应商申报时的 URL/Key；指纹用供应商侧同一套入参算。
	want := tpdomain.TargetFingerprint(modelID, "deepseek-v3", baseURL, apiKey, tpdomain.ProtocolSignatureEmpty)
	if _, err := db.ExecContext(ctx, `INSERT INTO `+schema+`.submission_row
(id,submission_id,standard_model_id,supplier_model_name,coefficient,row_status,resource_id,test_config_group_id,
 test_base_url,test_api_key_enc,test_fingerprint,connectivity_fingerprint)
 VALUES(9911,9911,9911,'deepseek-v3',0.75,'PENDING',9911,9911,$1,$2,$3,$3)`,
		baseURL, apiKey, want); err != nil {
		t.Fatalf("row fixture: %v", err)
	}

	store, err := NewTestPlatformStore(db, schema, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	target, err := store.InternalRetestResource(ctx, assignee, "9911")
	if err != nil {
		t.Fatalf("InternalRetestResource: %v", err)
	}
	if target.TargetSource != TargetSourceRowSnapshot {
		t.Fatalf("目标来源应为申报行快照，实际 %s", target.TargetSource)
	}
	if target.BaseURL != baseURL || target.SealedAPIKey != apiKey {
		t.Fatalf("目标凭据应取自申报行快照，实际 %q / %q", target.BaseURL, target.SealedAPIKey)
	}
	got := tpdomain.TargetFingerprint(modelID, target.Model, target.BaseURL, target.SealedAPIKey, tpdomain.ProtocolSignature(target.Protocols))
	if got != want {
		t.Fatalf("内部补测指纹必须与申报行同源：want %s got %s", want, got)
	}

	// 行快照缺失时退回配置组当前值，并把结果同步回行（否则本次指纹与行不同源）。
	if _, err := db.ExecContext(ctx, `UPDATE `+schema+`.submission_row
SET test_base_url=NULL, test_api_key_enc=NULL, test_fingerprint=NULL, connectivity_fingerprint=NULL
WHERE id=9911`); err != nil {
		t.Fatal(err)
	}
	fallback, err := store.InternalRetestResource(ctx, assignee, "9911")
	if err != nil {
		t.Fatalf("InternalRetestResource(配置组): %v", err)
	}
	if fallback.TargetSource != TargetSourceConfigGroup {
		t.Fatalf("行快照为空时应退回配置组，实际 %s", fallback.TargetSource)
	}
	var synced string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(test_fingerprint,'') FROM `+schema+`.submission_row WHERE id=9911`).Scan(&synced); err != nil {
		t.Fatal(err)
	}
	wantSynced := tpdomain.TargetFingerprint(modelID, fallback.Model, fallback.BaseURL, fallback.SealedAPIKey, tpdomain.ProtocolSignatureEmpty)
	if synced != wantSynced {
		t.Fatalf("配置组回退时必须同步行指纹：want %s got %s", wantSynced, synced)
	}
}
