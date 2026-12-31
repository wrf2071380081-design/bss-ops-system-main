package repo

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/db"
	"model_bss/internal/infra/supplypg"
)

func TestSupplierCommercialPlatformPostgres(t *testing.T) {
	database := os.Getenv("BSS_TASK_TRANSFER_TEST_DB")
	if database == "" {
		t.Skip("explicit local database opt-in required")
	}
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, database, cfg.Database.DBName)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, cfg.Database.Host)
	client, err := db.New(cfg.Database)
	require.NoError(t, err)
	defer client.Close()
	tx := client.DB.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	ctx := db.WithDB(context.Background(), tx)
	raw, err := client.DB.DB()
	require.NoError(t, err)
	id := func(query string, args ...any) int64 {
		t.Helper()
		var result int64
		require.NoError(t, tx.Raw(query, args...).Row().Scan(&result))
		return result
	}
	run := func(query string, args ...any) {
		t.Helper()
		require.NoError(t, tx.Exec(query, args...).Error)
	}
	supplier := id(`SELECT id FROM supplier sp WHERE NOT EXISTS
(SELECT 1 FROM onboarding_flow f WHERE f.owner_id=sp.id AND f.kind='SUPPLIER')
AND NOT EXISTS (SELECT 1 FROM contract c WHERE c.subject_type='SUPPLIER' AND c.subject_id=sp.id)
AND NOT EXISTS (SELECT 1 FROM credit_line c WHERE c.subject_type='SUPPLIER' AND c.subject_id=sp.id)
ORDER BY id LIMIT 1`)
	staff := id("SELECT id FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1")
	checkNeeds := func(platform string, want bool) {
		t.Helper()
		var result bool
		require.NoError(t, tx.Raw("SELECT "+supply.SupplierNeedsCommercialSQL("public.", "scope.supplier", "scope.platform")+
			" FROM (SELECT CAST(? AS bigint) AS supplier,CAST(? AS text) AS platform) scope", supplier, platform).Row().Scan(&result))
		require.Equal(t, want, result, "platform %s", platform)
	}
	checkNeeds("CN", true)
	checkNeeds("OVERSEAS", true)

	submission := id(`INSERT INTO submission(supplier_id,kind,region,status) VALUES (?,'MODEL_NEW','CN','PROCESSING') RETURNING id`, supplier)
	flow := id(`INSERT INTO onboarding_flow(owner_id,kind,current_node) VALUES (?,'SUPPLIER','CONFIG') RETURNING id`, supplier)
	node := id(`INSERT INTO onboarding_node(flow_id,node_key,status,assignee_id) VALUES (?,'CONTRACT','IN_PROGRESS',?) RETURNING id`, flow, staff)
	run(`INSERT INTO operation_log(entity_type,entity_id,action,operator_id,"after")
VALUES ('submission',?,'APPROVE',?,jsonb_build_object('contract','supply.handling_approval','flow_id',CAST(? AS bigint)::text,'supplier_id',CAST(? AS bigint)::text))`,
		submission, staff, flow, supplier)
	checkNeeds("CN", false)
	checkNeeds("OVERSEAS", true)

	evidence, err := supplypg.NewF12ReadStore("public", supplypg.F12ReadTransactions(raw))
	require.NoError(t, err)
	flowProvider, err := supplypg.NewNativeSupplierF12(raw, "public")
	require.NoError(t, err)
	readiness := supply.NewF12ReadinessService(flowProvider, evidence)
	request := supply.F12ReadinessRequest{
		SubjectType: "SUPPLIER", SubjectID: strconv.FormatInt(supplier, 10), FlowID: strconv.FormatInt(flow, 10), ModuleKey: "CONTRACT",
	}
	load := func(want bool) *supply.F12ReadinessSnapshot {
		t.Helper()
		snapshot, err := readiness.Get(ctx, request)
		require.NoError(t, err)
		require.Equal(t, "CN", snapshot.Platform)
		require.Equal(t, want, snapshot.Ready)
		return snapshot
	}
	load(false)

	file := "contracts/2026/12/0123456789abcdef0123456789abcdef.pdf"
	contract := id(`INSERT INTO contract(subject_type,subject_id,status,document_no,file_id,applies_to_platforms)
VALUES ('SUPPLIER',?,'PROCESSING','TEST-SUPPLY-83',?,'["CN"]') RETURNING id`, supplier, file)
	load(false)
	credit := id(`INSERT INTO credit_line(subject_type,subject_id,direction,platform,amount,currency,status,document_no,file_id,reason,created_by)
VALUES ('SUPPLIER',?,'SUPPLIER_TO_US','CN',10,'CNY','ACTIVE','TEST-SUPPLY-83',?,'test fixture',?) RETURNING id`, supplier, file, staff)
	snapshot := load(true)
	require.Equal(t, strconv.FormatInt(contract, 10), snapshot.Contracts[0].RecordID)
	require.Equal(t, strconv.FormatInt(credit, 10), snapshot.Credits[0].RecordID)
	require.Equal(t, uint64(1), snapshot.Contracts[0].Version)
	require.Equal(t, uint64(1), snapshot.Credits[0].Version)
	run("UPDATE onboarding_node SET status='COMPLETED' WHERE id=?", node)
	checkNeeds("CN", false)
	checkNeeds("OVERSEAS", true)
	run("UPDATE credit_line SET status='ARCHIVED' WHERE id=?", credit)
	checkNeeds("CN", true)
	load(false)
	require.Equal(t, strconv.FormatInt(credit, 10), snapshot.Credits[0].RecordID)
}
