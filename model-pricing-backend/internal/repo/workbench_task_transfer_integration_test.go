package repo

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"model_bss/internal/domain/supply"
	"model_bss/internal/domain/workbench"
	"model_bss/internal/infra/config"
	infradb "model_bss/internal/infra/db"
	"model_bss/internal/infra/supplypg"
)

func TestTaskTransferPostgres(t *testing.T) {
	wantDB := os.Getenv("BSS_TASK_TRANSFER_TEST_DB")
	if wantDB == "" {
		t.Skip("explicit local database opt-in required")
	}
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, wantDB, cfg.Database.DBName)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, cfg.Database.Host)
	client, err := infradb.New(cfg.Database)
	require.NoError(t, err)
	defer client.Close()

	tx := client.DB.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	ctx := infradb.WithDB(context.Background(), tx)
	repo := NewWorkbenchInboxRepo(client.DB)

	id := func(query string, args ...any) int64 {
		t.Helper()
		var value int64
		require.NoError(t, tx.Raw(query, args...).Row().Scan(&value))
		return value
	}
	orgID := id("SELECT id FROM org_unit ORDER BY id LIMIT 1")
	employee := func(name string) int64 {
		return id("INSERT INTO internal_staff(name,mobile,org_unit_id,status) VALUES (?,'',?,'ACTIVE') RETURNING id", name, orgID)
	}
	old, next, admin, outsider := employee("转派测试原办理人"), employee("转派测试无岗位员工"), employee("转派测试超管"), employee("转派测试旁观者")
	require.NoError(t, tx.Exec("INSERT INTO role_grant(staff_id,role_id,granted_by) SELECT ?,id,? FROM role WHERE code='LEADER'", admin, admin).Error)

	customerID := id("SELECT id FROM customer_profile ORDER BY id LIMIT 1")
	flow := id("INSERT INTO onboarding_flow(kind,owner_id,current_node) VALUES ('CUSTOMER',?,'CONFIG') RETURNING id", customerID)
	node := id("INSERT INTO onboarding_node(flow_id,node_key,status,assignee_id) VALUES (?,'CONFIG','IN_PROGRESS',?) RETURNING id", flow, old)
	contract := id("INSERT INTO onboarding_node(flow_id,node_key,status,assignee_id) VALUES (?,'CONTRACT','IN_PROGRESS',?) RETURNING id", flow, old)
	for _, kind := range []string{"CUSTOMER_MODELS", "CUSTOMER_CONTRACT"} {
		require.NoError(t, tx.Exec(`INSERT INTO todo_task(biz_type,biz_id,flow_id,title,assignee_id,status,priority)
VALUES (?,?,?, ?,?,'OPEN','MID')`, kind, customerID, flow, kind, old).Error)
	}
	firstResource := id("SELECT id FROM resource ORDER BY id LIMIT 1")
	secondResource := id("SELECT id FROM resource WHERE id<>? ORDER BY id LIMIT 1", firstResource)
	model := func(resource int64) int64 {
		return id(`INSERT INTO customer_onboarding_model(flow_id,standard_model_id,resource_id)
SELECT ?,standard_model_id,id FROM resource WHERE id=? RETURNING id`, flow, resource)
	}
	confirmed, pending := model(firstResource), model(secondResource)
	require.NoError(t, tx.Exec(`INSERT INTO operation_log(entity_type,entity_id,action,operator_id,"after")
VALUES ('onboarding_flow',?,'CONFIRM_TECH',?,jsonb_build_object('onboarding_model_id',CAST(? AS bigint)))`, flow, old, confirmed).Error)

	assertInbox := func(staff, nodeID int64, want bool) {
		t.Helper()
		items, _, err := repo.ListInbox(ctx, workbench.InboxQuery{AssigneeID: staff, State: "TODO", Page: 1, Size: 100})
		require.NoError(t, err)
		found := false
		for _, item := range items {
			found = found || item.TransferNodeID == nodeID
		}
		require.Equal(t, want, found, "staff %d node %d", staff, nodeID)
	}
	assertInbox(old, node, true)
	req := workbench.TaskTransferRequest{NodeID: node, ActorID: outsider, AssigneeID: old, RecipientID: next}
	_, err = repo.TransferTask(ctx, req)
	require.ErrorIs(t, err, workbench.ErrTransferForbidden)
	req.ActorID, req.RecipientID = old, admin
	_, err = repo.TransferTask(ctx, req)
	require.ErrorIs(t, err, workbench.ErrTransferRecipient)
	req.RecipientID = next
	preview, err := repo.TransferTask(ctx, req)
	require.NoError(t, err)
	require.Len(t, preview.Items, 1)
	require.Equal(t, pending, preview.Items[0].ID)
	req.Version = "previous-preview"
	_, err = repo.TransferTask(ctx, req)
	require.ErrorIs(t, err, workbench.ErrTransferChanged)
	assertInbox(old, node, true)
	req.Version = preview.Version
	_, err = repo.TransferTask(ctx, req)
	require.NoError(t, err)
	assertInbox(old, node, false)
	assertInbox(next, node, true)
	require.Equal(t, old, id(`SELECT operator_id FROM operation_log WHERE entity_type='onboarding_flow' AND entity_id=? AND action='CONFIRM_TECH'`, flow))
	require.Equal(t, old, id(`SELECT changed_by FROM assignment_log WHERE entity_type='FLOW_NODE' AND entity_id=?`, node))
	require.Equal(t, next, id(`SELECT ("after"->>'assignee_id')::bigint FROM operation_log WHERE entity_type='onboarding_node' AND entity_id=? AND action='TRANSFER_TASK'`, node))
	_, err = repo.TransferTask(ctx, req)
	require.ErrorIs(t, err, workbench.ErrTransferForbidden)

	require.NoError(t, tx.Exec("UPDATE internal_staff SET status='INACTIVE' WHERE id=?", old).Error)
	people, err := repo.ListInboxPeople(ctx)
	require.NoError(t, err)
	require.Contains(t, people, workbench.Person{ID: old, Name: "转派测试原办理人", Inactive: true})
	req = workbench.TaskTransferRequest{NodeID: contract, ActorID: admin, AssigneeID: old, RecipientID: next}
	preview, err = repo.TransferTask(ctx, req)
	require.NoError(t, err)
	require.Len(t, preview.Items, 1)
	req.Version = preview.Version
	_, err = repo.TransferTask(ctx, req)
	require.NoError(t, err)
	assertInbox(old, contract, false)
	assertInbox(next, contract, true)

	for _, kind := range []string{"MODEL_NEW", "PRICE_CHANGE", "ONLINE", "OFFLINE"} {
		t.Logf("验证 %s 申报", kind)
		supplier := id("SELECT id FROM supplier WHERE status='ACTIVE' ORDER BY id LIMIT 1")
		sub := id("INSERT INTO submission(supplier_id,kind,region,status) VALUES (?,?,'CN','PROCESSING') RETURNING id", supplier, kind)
		batch := id("INSERT INTO onboarding_flow(kind,owner_id,current_node) VALUES ('SUPPLIER',?,'CONFIG') RETURNING id", supplier)
		config := id("INSERT INTO onboarding_node(flow_id,node_key,status,assignee_id) VALUES (?,'CONFIG','IN_PROGRESS',?) RETURNING id", batch, outsider)
		business := id("INSERT INTO onboarding_node(flow_id,node_key,status,assignee_id) VALUES (?,'CONTRACT','IN_PROGRESS',?) RETURNING id", batch, outsider)
		modelID := id("SELECT standard_model_id FROM resource WHERE id=?", firstResource)
		first := insertTransferSubmissionRow(t, tx, sub, supplier, modelID, "COMPLETED", "00000000-0000-0000-0000-000000000001", flow, kind)
		second := insertTransferSubmissionRow(t, tx, sub, supplier, modelID, "PENDING", "00000000-0000-0000-0000-000000000002", flow, kind)
		require.NoError(t, tx.Exec(`INSERT INTO operation_log(entity_type,entity_id,action,operator_id,"after")
VALUES ('submission',?,'APPROVE',?,jsonb_build_object(
  'contract','supply.handling_approval','kind',CAST(? AS text),'flow_id',CAST(? AS bigint)::text,'node_id',CAST(? AS bigint)::text,
  'assignee_id',CAST(? AS bigint)::text,'rows',jsonb_build_array(jsonb_build_object('id',CAST(? AS bigint)::text),jsonb_build_object('id',CAST(? AS bigint)::text))))`,
			sub, admin, kind, batch, config, outsider, first, second).Error)
		assertInbox(outsider, config, true)
		var accessLine supplypg.ResourceAccessLineChange
		var testJob int64
		if kind == "MODEL_NEW" {
			resource := id(`INSERT INTO resource(standard_model_id,supplier_id,supplier_model_name,standard_model_name_snapshot,
region,coefficient,state,ever_admitted,flow_id,buyer_id)
VALUES (?,?,?,'转派测试模型','CN',0.5,'PENDING_ACCESS',false,?,?) RETURNING id`, modelID, supplier,
				fmt.Sprintf("transfer-qa-%d", batch), batch, outsider)
			require.NoError(t, tx.Exec("UPDATE submission_row_with_config SET resource_id=? WHERE id=?", resource, second).Error)
			line := id(`INSERT INTO resource_access_line(resource_id,name,supplier_model_id,base_url,protocols,origin_row_id,origin_row_version)
VALUES (?,'转派测试线路','qa','demo','[]',?,1) RETURNING id`, resource, second)
			testJob = id(`INSERT INTO test_job(resource_id,created_by,category,status,access_line_id,access_line_test_current)
VALUES (?,?,'protocolprobe','RUNNING',?,true) RETURNING id`, resource, outsider, line)
			accessLine = supplypg.ResourceAccessLineChange{ResourceID: strconv.FormatInt(resource, 10),
				LineID: strconv.FormatInt(line, 10), ActorID: strconv.FormatInt(outsider, 10), Name: "转派测试线路", ExpectedRevision: "1"}
		}
		req := workbench.TaskTransferRequest{NodeID: config, ActorID: outsider, AssigneeID: outsider, RecipientID: next}
		result, err := repo.TransferTask(ctx, req)
		require.NoError(t, err)
		require.Len(t, result.Items, 1)
		require.Equal(t, second, result.Items[0].ID)
		req.Version = result.Version
		_, err = repo.TransferTask(ctx, req)
		require.NoError(t, err)
		assertInbox(outsider, config, false)
		assertInbox(next, config, true)
		if kind == "MODEL_NEW" {
			require.Equal(t, outsider, id("SELECT created_by FROM test_job WHERE id=? AND status='RUNNING' AND access_line_test_current", testJob))
			store := supplypg.NewResourceAccessLineStore(nil)
			require.ErrorIs(t, store.Change(ctx, accessLine), supply.ErrForbidden)
			accessLine.ActorID = strconv.FormatInt(next, 10)
			require.NoError(t, store.Change(ctx, accessLine))
		}
		require.Equal(t, outsider, id(`SELECT ("after"->>'assignee_id')::bigint FROM operation_log WHERE entity_type='submission' AND entity_id=? AND action='APPROVE'`, sub))

		req = workbench.TaskTransferRequest{NodeID: business, ActorID: admin, AssigneeID: outsider, RecipientID: next}
		result, err = repo.TransferTask(ctx, req)
		require.NoError(t, err)
		require.Len(t, result.Items, 1)
		req.Version = result.Version
		_, err = repo.TransferTask(ctx, req)
		require.NoError(t, err)
		assertInbox(next, business, true)
	}
}

func insertTransferSubmissionRow(t *testing.T, tx *gorm.DB, sub, supplier, model int64, status, seed string, flow int64, kind string) int64 {
	t.Helper()
	var value int64
	require.NoError(t, tx.Raw(`INSERT INTO submission_row_with_config(submission_id,standard_model_id,supplier_model_name,
  coefficient,row_status,decision,supplier_id,name,client_row_id,region)
VALUES (?,?,?,1,?,'APPROVED',?,?,md5(CAST(? AS text))::uuid,'CN') RETURNING id`,
		sub, model, "转派测试模型", status, supplier, status, fmt.Sprintf("%s:%d:%s", seed, flow, kind)).Row().Scan(&value))
	return value
}
