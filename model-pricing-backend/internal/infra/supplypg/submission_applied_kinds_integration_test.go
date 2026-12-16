package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"model_bss/internal/domain/supply"
)

// 供应商「申请改价 / 申请下架 / 申请上架」的仓储链路（opt-in 真库）：
//
//	TEST_DSN="postgres://app:dev_only@127.0.0.1:5433/model_bss?sslmode=disable" \
//	  go test ./internal/infra/supplypg -run TestSubmissionAppliedKinds -v
//
// 这里验的是「只有真库能证明」的部分：
//   - 行的 resource_id 真的落库（改价/上下架全靠它定位资源与归属）；
//   - 审批把「当时的资源版本」钉进信封，执行方才能判断资源是否已被改过；
//   - 未结申请互斥查得出同一资源的在途申请（原型 b4Conflict）；
//   - 归属校验：拿别人的 supplier_id 读同一个资源只能是「不存在」；
//   - 上下架申报行办完后，分单与办理流程一起收口（不然待办永远挂着）。

func openSubmissionTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := integrationTestDSN(t, "SUBMISSION_TEST_DSN")
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type appliedFixture struct {
	supplierID int64
	otherID    int64
	modelID    int64
	actorID    int64
	assigneeID int64
	// resourceID 是字符串形态的主键（供应域的身份类型），resourceKey 是同一行的 bigint 形态，供 SQL 使用。
	resourceID  string
	resourceKey int64
	// submissions / flows 记录本次创建的主键：清理按精确 id 删，
	// 不用「最近 N 小时」这种窗口——那会波及同一库里别人的在途数据。
	submissions []int64
	flows       []int64
}

// newAppliedFixture 造一套「供应商 + 已准入资源」。
//
// 这里用裸 INSERT 写 resource，而不是 ResourceStateStore.Insert，只为了让夹具
// 不依赖「标准模型 + 申报行」这条更长的链；**不是**因为 Insert 不可用：
// 2026-12-07 已证明 Insert 只校验 Resource 自身字段（OriginRowID 必填），
// 与标准模型快照无关（见 resource_canonical_guard_test.go 与 cmd/seedchain）。
// 裸行足够验证本文件要验的仓储 SQL（ResourceFact / 在途互斥 / 行 resource_id / 收口）；
// 真库端到端（审批 → 执行 → 系数/状态变化）走的是 seedchain 造出的规范资源。
func newAppliedFixture(t *testing.T, db *sql.DB) *appliedFixture {
	t.Helper()
	ctx := context.Background()
	f := &appliedFixture{}
	rows, err := db.QueryContext(ctx, `SELECT id FROM public.supplier ORDER BY id LIMIT 2`)
	if err != nil {
		t.Fatalf("load suppliers: %v", err)
	}
	var suppliers []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan supplier: %v", err)
		}
		suppliers = append(suppliers, id)
	}
	_ = rows.Close()
	if len(suppliers) < 2 {
		t.Skip("need at least 2 suppliers")
	}
	f.supplierID, f.otherID = suppliers[0], suppliers[1]
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.standard_model ORDER BY id LIMIT 1`).Scan(&f.modelID); err != nil {
		t.Skipf("no standard_model: %v", err)
	}
	staff := make([]int64, 0, 2)
	staffRows, err := db.QueryContext(ctx, `SELECT id FROM public.internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2`)
	if err != nil {
		t.Fatalf("load staff: %v", err)
	}
	for staffRows.Next() {
		var id int64
		if err := staffRows.Scan(&id); err != nil {
			t.Fatalf("scan staff: %v", err)
		}
		staff = append(staff, id)
	}
	_ = staffRows.Close()
	if len(staff) < 2 {
		t.Skip("need at least 2 ACTIVE internal_staff")
	}
	f.actorID, f.assigneeID = staff[0], staff[1]

	name := fmt.Sprintf("qa-applied-%d", time.Now().UnixNano())
	if err := db.QueryRowContext(ctx, `INSERT INTO public.resource
(standard_model_id, supplier_id, supplier_model_name, standard_model_name_snapshot, region, coefficient, state, ever_admitted, buyer_id)
VALUES ($1,$2,$3,'QA 上下架夹具','CN',0.5000,'ADMITTED',TRUE,$4) RETURNING id`,
		f.modelID, f.supplierID, name, f.actorID).Scan(&f.resourceKey); err != nil {
		t.Fatalf("insert resource: %v", err)
	}
	f.resourceID = fmt.Sprint(f.resourceKey)

	t.Cleanup(func() {
		ctx := context.Background()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		defer func() { _ = tx.Rollback() }()
		for _, id := range f.submissions {
			_, _ = tx.ExecContext(ctx, `DELETE FROM public.operation_log WHERE entity_type='submission' AND entity_id=$1`, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM public.submission WHERE id=$1`, id)
		}
		for _, id := range f.flows {
			_, _ = tx.ExecContext(ctx, `DELETE FROM public.operation_log WHERE entity_type='onboarding_flow' AND entity_id=$1`, id)
			_, _ = tx.ExecContext(ctx, `DELETE FROM public.onboarding_flow WHERE id=$1`, id)
		}
		_, _ = tx.ExecContext(ctx, `DELETE FROM public.resource WHERE id=$1`, f.resourceKey)
		_ = tx.Commit()
	})
	return f
}

func TestSubmissionAppliedKinds(t *testing.T) {
	db := openSubmissionTestDB(t)
	f := newAppliedFixture(t, db)
	store, err := NewSubmissionStore(db, "public")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	ctx := context.Background()

	t.Run("归属校验：别人的资源按不存在处理", func(t *testing.T) {
		if _, err := store.ResourceFact(ctx, f.otherID, f.resourceKey); !errors.Is(err, supply.ErrNotFound) {
			t.Fatalf("跨供应商读资源应 ErrNotFound，got %v", err)
		}
		fact, err := store.ResourceFact(ctx, f.supplierID, f.resourceKey)
		if err != nil {
			t.Fatalf("own resource: %v", err)
		}
		if fact.State != "ADMITTED" || !fact.EverAdmitted || fact.Region != "CN" || fact.Coefficient != "0.5000" {
			t.Fatalf("资源事实不符：%+v", fact)
		}
	})

	t.Run("下架申请：行落 resource_id + 在途互斥 + 审批版本 + 办完收口", func(t *testing.T) {
		rows := []SubmissionRowInput{{
			StandardModelID: f.modelID, SupplierModelName: "qa-applied", Coefficient: "0.5000", ResourceID: f.resourceKey,
		}}
		submissionID, err := store.CreateDraft(ctx, f.supplierID, "OFFLINE", "CN", "QA 申请下架", rows)
		if err != nil {
			t.Fatalf("create draft: %v", err)
		}
		f.submissions = append(f.submissions, submissionID)
		var storedResource sql.NullInt64
		var storedCoefficient string
		if err := db.QueryRowContext(ctx, `SELECT resource_id, coefficient::text FROM public.submission_row_with_config WHERE submission_id=$1`, submissionID).
			Scan(&storedResource, &storedCoefficient); err != nil {
			t.Fatalf("load row: %v", err)
		}
		if !storedResource.Valid || storedResource.Int64 != f.resourceKey {
			t.Fatalf("行的 resource_id 必须落库（改价/上下架全靠它定位资源），got %+v", storedResource)
		}
		if storedCoefficient != "0.5000" {
			t.Fatalf("下架申请要快照当前系数，got %s", storedCoefficient)
		}

		if _, err := store.Transition(ctx, f.supplierID, submissionID, 1, []string{"DRAFT"}, "PENDING_APPROVAL", true, "QA", 0); err != nil {
			t.Fatalf("submit: %v", err)
		}
		open, err := store.OpenAppliedResourceIDs(ctx, f.supplierID, []string{"OFFLINE", "ONLINE"}, []int64{f.resourceKey})
		if err != nil {
			t.Fatalf("open conflicts: %v", err)
		}
		if _, ok := open[f.resourceKey]; !ok {
			t.Fatal("在途的下架申请必须被互斥查询抓到（原型 b4Conflict）")
		}

		// 审批信封：与 approve() + RecordNativeApproval 写下的内容同形
		// （flow_id + 逐行 expected_resource_revision），只是这里手工落一份，
		// 因为 RecordNativeApproval 要走资源规范信封（本地标准模型快照不一致，跑不了）。
		var flowID, nodeID int64
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin approval: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `UPDATE public.submission SET status='PROCESSING',revision=revision+1,updated_at=now() WHERE id=$1`, submissionID); err != nil {
			t.Fatalf("mark processing: %v", err)
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO public.onboarding_flow(kind,owner_id,status,current_node) VALUES('SUPPLIER',$1,'PROCESSING','CONFIG') RETURNING id`, f.supplierID).Scan(&flowID); err != nil {
			t.Fatalf("insert flow: %v", err)
		}
		f.flows = append(f.flows, flowID)
		if err := tx.QueryRowContext(ctx, `INSERT INTO public.onboarding_node(flow_id,node_key,status,assignee_id) VALUES($1,'CONFIG','IN_PROGRESS',$2) RETURNING id`, flowID, f.assigneeID).Scan(&nodeID); err != nil {
			t.Fatalf("insert node: %v", err)
		}
		var rowID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM public.submission_row_with_config WHERE submission_id=$1`, submissionID).Scan(&rowID); err != nil {
			t.Fatalf("load row id: %v", err)
		}
		envelope := fmt.Sprintf(`{"contract":"supply.handling_approval","submission_id":"%d","source_revision":"2","supplier_id":"%d","region":"CN","kind":"OFFLINE","flow_id":"%d","node_id":"%d","assignee_id":"%d","rows":[{"id":"%d","model_id":"%d","model":"qa-applied","coefficient":"0.5000","fingerprint":"","resource_id":"%d","expected_resource_revision":"3"}]}`,
			submissionID, f.supplierID, flowID, nodeID, f.assigneeID, rowID, f.modelID, f.resourceKey)
		if _, err := tx.ExecContext(ctx, `INSERT INTO public.operation_log(entity_type,entity_id,action,operator_id,"after",reason,request_id,created_at)
VALUES('submission',$1,'APPROVE',$2,$3::jsonb,'QA 审批通过下架','qa-approve-offline',now())`, submissionID, f.actorID, envelope); err != nil {
			t.Fatalf("insert approval envelope: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit approval: %v", err)
		}

		expected, err := store.ApprovalExpectedRevisions(ctx, submissionID)
		if err != nil {
			t.Fatalf("expected revisions: %v", err)
		}
		if got := expected[rowID]; got != 3 {
			t.Fatalf("审批应把当时的资源版本(3)钉进信封，got %d", got)
		}
		_, _, assignee, err := store.FlowAssigneeForSubmission(ctx, submissionID)
		if err != nil || assignee != f.assigneeID {
			t.Fatalf("办理人读取不符：assignee=%d err=%v", assignee, err)
		}

		remaining, err := store.CompleteStateRow(ctx, submissionID, rowID, f.assigneeID, "qa-state-change", "已在生产网关下架")
		if err != nil {
			t.Fatalf("complete row: %v", err)
		}
		if remaining != 0 {
			t.Fatalf("只有一行，办完应剩 0，got %d", remaining)
		}
		var status, nodeStatus, flowStatus string
		if err := db.QueryRowContext(ctx, `SELECT status FROM public.submission WHERE id=$1`, submissionID).Scan(&status); err != nil {
			t.Fatalf("load submission: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT status FROM public.onboarding_node WHERE id=$1`, nodeID).Scan(&nodeStatus); err != nil {
			t.Fatalf("load node: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT status FROM public.onboarding_flow WHERE id=$1`, flowID).Scan(&flowStatus); err != nil {
			t.Fatalf("load flow: %v", err)
		}
		if status != "COMPLETED" || nodeStatus != "COMPLETED" || flowStatus != "COMPLETED" {
			t.Fatalf("办完应单据/节点/流程全 COMPLETED，got %s/%s/%s", status, nodeStatus, flowStatus)
		}
	})
}
