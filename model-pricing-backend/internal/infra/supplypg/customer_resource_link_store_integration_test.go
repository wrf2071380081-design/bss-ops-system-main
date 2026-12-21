package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"model_bss/internal/domain/customer"
)

// 客户「接入模型」绑定的仓储集成校验（opt-in）：只在显式给了测试库 DSN 时跑。
//
//	CUSTOMER_RESOURCE_LINK_TEST_DSN="postgres://<user>:<password>@localhost:5433/model_bss?sslmode=disable" \
//	  go test ./internal/infra/supplypg -run TestCustomerResourceLinkStore -v
//
// 覆盖需求里「必须由真实数据库证明」的部分：
//   - 部分唯一索引 uk_crl_customer_resource 真的生效，23505 被翻译成可读的领域错误；
//     同客户同模型的**不同资源**多条 ACTIVE 自 000072 起允许（多通道并行销售）；
//   - 归档后名额释放，可以重建同客户同来源的绑定；
//   - 下架 → 待处理（archived=false，客户仍可用）→ 人工确认 → 归档，状态机与 SQL 一致；
//   - 重新配置来源在同一事务内完成；
//   - 投影 available_count 只统计「同模型 + 同 region + ADMITTED」。
//
// 隔离纪律：所有测试数据都以「本次新建的 standard_model」为根，清理时按该 model 删除，
// 绝不按 customer_profile 批量删（避免在共享库上误删真实绑定）。

func openLinkTestStore(t *testing.T) (*CustomerResourceLinkStore, *sql.DB) {
	t.Helper()
	dsn := integrationTestDSN(t, "CUSTOMER_RESOURCE_LINK_TEST_DSN")
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store, err := NewCustomerResourceLinkStore(db, "public")
	if err != nil {
		_ = db.Close()
		t.Fatalf("new store: %v", err)
	}
	// 用 t.Cleanup 关连接而不是 defer：t.Cleanup 是 LIFO，先注册的先最后执行，
	// 这样数据清理（后注册）会先跑完再关库。若写成 defer db.Close()，
	// 它会先于 t.Cleanup 执行，清理语句会以「database is closed」静默失败。
	t.Cleanup(func() { _ = db.Close() })
	return store, db
}

// linkFixture 是测试用的最小数据集：1 个客户 + 自建模型 + 3 条资源（CN×2、OVERSEAS×1）。
type linkFixture struct {
	customerID int64
	subjectID  int64 // 夹具自建的法人主体（cleanup 用）
	operatorID int64
	modelID    int64
	cnResA     int64 // 供应商甲 · CN · ADMITTED
	cnResB     int64 // 供应商乙 · CN · ADMITTED
	overseas   int64 // 供应商甲 · OVERSEAS · ADMITTED（用来证明 available_count 不跨节点）
}

func newLinkFixture(t *testing.T, db *sql.DB) *linkFixture {
	t.Helper()
	ctx := context.Background()
	var f linkFixture
	// 客户由 fixture 自己造，**不再借库里"第一个 customer_profile"**。
	//
	// 2026-12-18 踩过：库里第一个客户是 OVERSEAS（id=24），而本夹具的资源固定 region='CN'，
	// 于是开通流程一进来就报「供应资源的部署节点与客户主体区域不一致」——
	// 看起来像业务 bug，其实是夹具借了别人的数据、又按另一套区域造资源。
	// 现在显式建一个 CN 客户，测试与存量数据彻底解耦（跑完连主体一起删）。
	if err := db.QueryRowContext(ctx, `
INSERT INTO public.legal_subject (subject_type, legal_name, real_name, verification_status, created_at, updated_at)
VALUES ('COMPANY', $1, 'QA', 'VERIFIED', now(), now()) RETURNING id`,
		fmt.Sprintf("QA-夹具客户-%d", time.Now().UnixNano())).Scan(&f.subjectID); err != nil {
		t.Fatalf("insert legal_subject: %v", err)
	}
	t.Cleanup(func() {
		// 先删档案再删主体：customer_profile.subject_id 指向它。
		// 清理失败要报出来，否则下次跑会以"重复键/残留"假失败。
		if _, err := db.ExecContext(context.Background(), `DELETE FROM public.customer_profile WHERE id = $1`, f.customerID); err != nil {
			t.Logf("cleanup customer_profile failed: %v", err)
		}
		if _, err := db.ExecContext(context.Background(), `DELETE FROM public.legal_subject WHERE id = $1`, f.subjectID); err != nil {
			t.Logf("cleanup legal_subject failed: %v", err)
		}
	})
	// 审核日志的 operator_id 外键指向 internal_staff。以前测试硬编码 1，
	// 但员工表清库重建后 id 从 49 起（2026-12-18 实测），1 不存在 → 写审计就撞外键，
	// 被兜底成「客户绑定引用的对象不存在」，指错了方向。这里改成取库里真实的第一条。
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.internal_staff ORDER BY id LIMIT 1`).Scan(&f.operatorID); err != nil {
		t.Skipf("database has no internal_staff: %v", err)
	}
	// 客户档案（CN）：字段值照现有记录的合法枚举填，避免撞 ck_customer_* 约束。
	if _, err := db.ExecContext(ctx, `
INSERT INTO public.customer_profile
  (subject_id, level_code, payment_type, billing_cycle, credit_limit, credit_used,
   deposit_amount, deposit_status, credit_status, invoice_type, owner_sales_operator_id, status,
   created_at, updated_at, region, settlement_currency, contract_status, subject_attribute, first_region, established)
VALUES ($1, 'BASIC', 'PREPAID', '30', 0, 0, 0, 'UNPAID', 'NORMAL', 'SPECIAL', $2, 'ACTIVE',
        now(), now(), 'CN', 'CNY', '待记录', 'DOMESTIC', 'CN', true)`,
		f.subjectID, f.operatorID); err != nil {
		t.Fatalf("insert customer_profile: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT id FROM public.customer_profile WHERE subject_id = $1 ORDER BY id DESC LIMIT 1`, f.subjectID).
		Scan(&f.customerID); err != nil {
		t.Fatalf("load inserted customer_profile: %v", err)
	}

	// 合同 + 授信：客户开通的「完成合同节点」现在要求两者齐备（10/11 之后的口径）。
	// 老夹具没造这两样，一走到 complete contract 就报「合同与授信资料未齐」。
	// 注意：这是**按当前业务规则补齐前置**，不是把校验关掉。
	// document_no 与 file_id 都必须非空——判定 SQL 两个都查（file_id 走 COS/本地 blob 的引用）。
	// file_id 的形状被 ck_contract_f12_record / ck_credit_line_f12_record 卡着
	// （contracts/YYYY/MM/<32 位小写 hex>[.后缀]），随便编会 23514；
	// contract_key 留 NULL 可以让那条大 CHECK 短路，不需要凑 reason/created_by。
	contractNo := fmt.Sprintf("QA-CONTRACT-%d", time.Now().UnixNano())
	fileID := fmt.Sprintf("contracts/%d/%02d/%032x", time.Now().Year(), int(time.Now().Month()), time.Now().UnixNano())
	// **注册要在插入之前**：清理是 t.Cleanup（LIFO），而 `t.Fatalf` 会跳过后续代码——
	// 如果先插合同、插授信时才失败（比如 created_by 撞外键），注册语句根本执行不到，
	// 合同行就留在库里了。2026-12-20 实测留下过 10 条孤儿合同，就是这个顺序造成的。
	// 也顺手把错误日志打出来，不再用 `_` 静默吞掉。
	t.Cleanup(func() {
		c := context.Background()
		if _, err := db.ExecContext(c, `DELETE FROM public.contract WHERE subject_type = 'CUSTOMER' AND subject_id = $1`, f.customerID); err != nil {
			t.Logf("cleanup contract failed: %v", err)
		}
		if _, err := db.ExecContext(c, `DELETE FROM public.credit_line WHERE subject_type = 'CUSTOMER' AND subject_id = $1`, f.customerID); err != nil {
			t.Logf("cleanup credit_line failed: %v", err)
		}
	})
	if _, err := db.ExecContext(ctx, `
INSERT INTO public.contract (subject_type, subject_id, status, version, created_at, updated_at,
                             document_name, document_no, file_id)
VALUES ('CUSTOMER', $1, 'ARCHIVED', 1, now(), now(), 'QA 合同', $2, $3)`,
		f.customerID, contractNo, fileID); err != nil {
		t.Fatalf("insert contract: %v", err)
	}
	// 授信的 ck_credit_line_f12_record 在 document_name 非空时同样校验 file_id 形状；
	// reason 与 created_by 也要有值（那条 CHECK 没有"短路"分支）。
	if _, err := db.ExecContext(ctx, `
INSERT INTO public.credit_line (subject_type, subject_id, direction, amount, currency, version,
                                status, created_at, document_name, document_no, file_id, reason, created_by)
VALUES ('CUSTOMER', $1, 'US_TO_CUSTOMER', 10000, 'CNY', 1, 'ACTIVE', now(), 'QA 授信', $2, $3, 'QA 夹具', $4)`,
		f.customerID, contractNo, fileID, f.operatorID); err != nil {
		t.Fatalf("insert credit_line: %v", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT id FROM public.supplier ORDER BY id LIMIT 2`)
	if err != nil {
		t.Skipf("load suppliers: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var suppliers []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan supplier: %v", err)
		}
		suppliers = append(suppliers, id)
	}
	if len(suppliers) < 2 {
		t.Skip("need at least 2 suppliers to build two resources of the same model+region")
	}

	// 自建标准模型：避免与库里已有绑定撞车，也让清理范围收敛到本次数据。
	// official_id 带时间戳后缀：standard_model 对 (company, official_id) 有唯一约束，
	// 固定值会让「上一次失败未清理干净」变成下一次的假失败。
	officialID := fmt.Sprintf("qa-customer-link-it-%d", time.Now().UnixNano())
	if err := db.QueryRowContext(ctx, `
INSERT INTO public.standard_model (company, model_type, name, official_id)
VALUES ('QA', 'TEXT', 'QA-客户绑定集成', $1) RETURNING id`, officialID).Scan(&f.modelID); err != nil {
		t.Fatalf("insert standard_model: %v", err)
	}
	f.cnResA = insertLinkTestResource(t, db, f.modelID, suppliers[0], officialID+"-cn-a")
	f.cnResB = insertLinkTestResource(t, db, f.modelID, suppliers[1], officialID+"-cn-b")
	f.overseas = insertOverseasResource(t, db, f.modelID, suppliers[0], officialID+"-overseas")

	t.Cleanup(func() {
		// 清理失败必须报出来：静默失败会在库里留垃圾，并让下一次运行以「重复键」假失败。
		for _, stmt := range []struct {
			sql  string
			args []any
		}{
			// 先删审计再删绑定：绑定迁移现在与审计同事务写入（operation_log.entity_type='customer_resource_link'），
			// 只删绑定会在库里留下指向已删除 link 的孤儿审计——QA 就撞到过这种残留。
			// 用子查询在一次 Exec 里完成，避免"先查 id 再删"的两步窗口。
			{`DELETE FROM public.operation_log
			   WHERE entity_type = 'customer_resource_link'
			     AND entity_id IN (SELECT id FROM public.customer_resource_link WHERE standard_model_id = $1)`, []any{f.modelID}},
			{`DELETE FROM public.customer_resource_link WHERE standard_model_id = $1`, []any{f.modelID}},
			{`DELETE FROM public.resource WHERE standard_model_id = $1`, []any{f.modelID}},
			{`DELETE FROM public.standard_model WHERE id = $1`, []any{f.modelID}},
		} {
			if _, err := db.ExecContext(context.Background(), stmt.sql, stmt.args...); err != nil {
				t.Logf("cleanup %q failed: %v", stmt.sql, err)
			}
		}
	})
	return &f
}

func insertLinkTestResource(t *testing.T, db *sql.DB, modelID, supplierID int64, name string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(), `
INSERT INTO public.resource (standard_model_id, supplier_id, supplier_model_name, standard_model_name_snapshot,
                             region, coefficient, state, ever_admitted)
VALUES ($1, $2, $3, 'QA-客户绑定集成', 'CN', 0.5000, 'ADMITTED', TRUE) RETURNING id`,
		modelID, supplierID, name).Scan(&id); err != nil {
		t.Fatalf("insert resource %s: %v", name, err)
	}
	return id
}

func insertOverseasResource(t *testing.T, db *sql.DB, modelID, supplierID int64, name string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(), `
INSERT INTO public.resource (standard_model_id, supplier_id, supplier_model_name, standard_model_name_snapshot,
                             region, coefficient, state, ever_admitted)
VALUES ($1, $2, $3, 'QA-客户绑定集成', 'OVERSEAS', 0.5000, 'ADMITTED', TRUE) RETURNING id`,
		modelID, supplierID, name).Scan(&id); err != nil {
		t.Fatalf("insert overseas resource %s: %v", name, err)
	}
	return id
}

// TestCustomerResourceLinkStoreUniqueIndexes 锁住两个部分唯一索引的语义与错误可读性。
func TestCustomerResourceLinkStoreUniqueIndexes(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()

	base := customer.CreateLinkRecord{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
		State: customer.LinkStateActive, ActivationNote: "集成测试开通",
	}
	first, err := store.CreateLink(ctx, base)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	if first.State != customer.LinkStateActive || first.Revision != 1 || first.Archived {
		t.Fatalf("新建绑定字段不符：%+v", first)
	}

	// ① 同客户同资源重复建 → 必须报「已绑定此供应资源」而不是原始 SQL 错误。
	if _, err := store.CreateLink(ctx, base); !errors.Is(err, customer.ErrLinkDuplicateResource) {
		t.Fatalf("同资源重复：期望 ErrLinkDuplicateResource，got %v", err)
	}
	// ② 同客户同模型、**不同资源**的第二条 ACTIVE → 多通道，必须允许（000072 起）。
	second := base
	second.ResourceID = f.cnResB
	multi, err := store.CreateLink(ctx, second)
	if err != nil {
		t.Fatalf("同模型第二条来源应允许（多通道）：%v", err)
	}
	if multi.State != customer.LinkStateActive || multi.ResourceID != f.cnResB {
		t.Fatalf("第二条来源字段不符：%+v", multi)
	}
	// ③ 乐观锁：旧 revision 更新被拒。
	if _, err := store.ApplyTransition(ctx, customer.TransitionRecord{
		ID: first.ID, ExpectedRevision: first.Revision + 5, To: customer.LinkStateDisablePending,
	}); !errors.Is(err, customer.ErrLinkRevisionConflict) {
		t.Fatalf("revision 冲突：期望 ErrLinkRevisionConflict，got %v", err)
	}
}

// TestCustomerResourceLinkStoreOfflineLinkage 下架联动：待处理不停用客户，人工确认后才归档并释放名额。
func TestCustomerResourceLinkStoreOfflineLinkage(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()
	svc := customer.NewResourceLinkService(store)

	created, err := svc.Create(ctx, customer.CreateLinkInput{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
	}, f.operatorID, "it-offline")
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// 资源下架 → 来源待处理，但 archived 必须仍为 false（客户仍可用）。
	pending, err := svc.MarkSupplyOffline(ctx, created.ID, created.Revision, "供应商主动下架", "it-offline")
	if err != nil {
		t.Fatalf("mark supply offline: %v", err)
	}
	if pending.State != customer.LinkStateSupplyOfflinePending {
		t.Fatalf("state got %s", pending.State)
	}
	if pending.Archived {
		t.Fatal("下架不能自动停用客户（archived 必须为 false）")
	}
	if pending.StateBeforeOffline != customer.LinkStateActive {
		t.Fatalf("必须记住下架前状态，got %q", pending.StateBeforeOffline)
	}
	// 此时「同客户同模型第二条 ACTIVE」仍然不被允许（原绑定仍是未归档的 ACTIVE 语义→已变待处理，
	// 所以这一条实际放开了；这里断言的是「同资源重复」仍被挡）。
	if _, err := svc.Create(ctx, customer.CreateLinkInput{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
	}, f.operatorID, "it-offline"); !errors.Is(err, customer.ErrLinkDuplicateResource) {
		t.Fatalf("待处理期间同资源重复绑定应被拒，got %v", err)
	}

	// 人工确认停用 → SUPPLY_OFFLINE + archived。
	archived, err := svc.Act(ctx, customer.LinkActionInput{
		ID: pending.ID, Action: customer.LinkActionOfflineConfirm, Reason: "客户已迁移", ExpectedRevision: pending.Revision,
	}, f.operatorID, "it-offline")
	if err != nil {
		t.Fatalf("offline confirm: %v", err)
	}
	if archived.State != customer.LinkStateSupplyOffline || !archived.Archived {
		t.Fatalf("确认停用后必须 SUPPLY_OFFLINE + archived，got state=%s archived=%v", archived.State, archived.Archived)
	}

	// 归档释放 uk_crl_customer_resource：同客户同来源可以重新建。
	recreated, err := svc.Create(ctx, customer.CreateLinkInput{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
	}, f.operatorID, "it-offline")
	if err != nil {
		t.Fatalf("归档后应能重建同来源绑定：%v", err)
	}
	if recreated.State != customer.LinkStateActive {
		t.Fatalf("重建绑定 state got %s", recreated.State)
	}
}

// TestCustomerResourceLinkStoreRebind 重新配置来源：同一事务内归档旧的 + 建新的。
func TestCustomerResourceLinkStoreRebind(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()
	svc := customer.NewResourceLinkService(store)

	old, err := svc.Create(ctx, customer.CreateLinkInput{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
	}, f.operatorID, "it-rebind")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	fresh, err := svc.Rebind(ctx, customer.RebindInput{
		ID: old.ID, ExpectedRevision: old.Revision, ResourceID: f.cnResB, Note: "换更便宜的来源",
	}, f.operatorID, "it-rebind")
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if fresh.ID == old.ID || fresh.ResourceID != f.cnResB || fresh.State != customer.LinkStateActive {
		t.Fatalf("新绑定不符：%+v", fresh)
	}
	reloaded, err := store.GetLink(ctx, old.ID)
	if err != nil {
		t.Fatalf("get old: %v", err)
	}
	if !reloaded.Archived {
		t.Fatal("旧绑定必须被归档：换源是归档旧的 + 新建一条，历史不能删")
	}

	// 审计：换源是"这个客户的这个模型改由哪个货源供给"，比禁用/恢复更实质，必须留痕。
	// 断言三条：恰好 1 条、entity_id 指向新绑定、before/after 里两个 link id 都在（能看出从哪换到哪）。
	var auditCount int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM public.operation_log
 WHERE entity_type='customer_resource_link' AND action='REBIND' AND entity_id=$1`, fresh.ID).Scan(&auditCount); err != nil {
		t.Fatalf("count rebind audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("换源审计应恰好 1 条，got %d", auditCount)
	}
	var before, after, requestID, operator string
	if err := db.QueryRowContext(ctx, `
SELECT "before"::text, "after"::text, COALESCE(request_id,''), COALESCE(operator_id::text,'')
  FROM public.operation_log
 WHERE entity_type='customer_resource_link' AND action='REBIND' AND entity_id=$1`, fresh.ID).
		Scan(&before, &after, &requestID, &operator); err != nil {
		t.Fatalf("load rebind audit: %v", err)
	}
	if !strings.Contains(before, fmt.Sprintf(`"old_link_id": %d`, old.ID)) ||
		!strings.Contains(before, fmt.Sprintf(`"old_resource_id": %d`, f.cnResA)) {
		t.Fatalf("before 应记录被归档的旧绑定与旧货源：%s", before)
	}
	if !strings.Contains(after, fmt.Sprintf(`"new_link_id": %d`, fresh.ID)) ||
		!strings.Contains(after, fmt.Sprintf(`"new_resource_id": %d`, f.cnResB)) ||
		!strings.Contains(after, `"archived_old": true`) {
		t.Fatalf("after 应记录新绑定、新货源与归档标记：%s", after)
	}
	if requestID != "it-rebind" || operator == "" {
		t.Fatalf("审计应带请求号与操作人：request=%q operator=%q", requestID, operator)
	}
}

// TestCustomerResourceLinkStoreForeignKeyMapping 23503 必须按约束名指向真正缺失的对象。
//
// 这条只能靠真实 PG 证明：外键约束名是 PostgreSQL 自动生成的
// （customer_resource_link_{customer_profile_id,standard_model_id,resource_id}_fkey），
// 靠读代码猜不出来；一旦名字对不上，就会静默退化成「客户绑定引用的对象不存在」兜底文案。
func TestCustomerResourceLinkStoreForeignKeyMapping(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()

	// 一个几乎不可能存在的 bigint（bigint 上限 - 1）。
	const ghost int64 = 9223372036854775806
	base := customer.CreateLinkRecord{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
		State: customer.LinkStateActive, ActivationNote: "外键映射测试",
	}

	missingCustomer := base
	missingCustomer.CustomerProfileID = ghost
	if _, err := store.CreateLink(ctx, missingCustomer); !errors.Is(err, customer.ErrLinkCustomerNotFound) {
		t.Fatalf("客户缺失：期望 ErrLinkCustomerNotFound，got %v", err)
	}

	missingModel := base
	missingModel.StandardModelID = ghost
	if _, err := store.CreateLink(ctx, missingModel); !errors.Is(err, customer.ErrLinkStandardModelNotFound) {
		t.Fatalf("模型缺失：期望 ErrLinkStandardModelNotFound（不能报成客户不存在），got %v", err)
	}

	missingResource := base
	missingResource.ResourceID = ghost
	if _, err := store.CreateLink(ctx, missingResource); !errors.Is(err, customer.ErrLinkResourceNotFound) {
		t.Fatalf("资源缺失：期望 ErrLinkResourceNotFound（不能报成客户不存在），got %v", err)
	}
}

// TestCustomerResourceLinkStoreProjection 投影：available_count 只统计同模型同 region 且已准入。
func TestCustomerResourceLinkStoreProjection(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()
	svc := customer.NewResourceLinkService(store)

	if _, err := svc.Create(ctx, customer.CreateLinkInput{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
	}, f.operatorID, "it-projection"); err != nil {
		t.Fatalf("create: %v", err)
	}

	list, err := svc.ListCustomerModels(ctx, f.customerID, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var row *customer.CustomerModelService
	for i := range list {
		if list[i].StandardModelID == f.modelID {
			row = &list[i]
			break
		}
	}
	if row == nil {
		t.Fatalf("投影里找不到本次模型 %d", f.modelID)
	}
	if row.Region != "CN" {
		t.Fatalf("region 应取绑定资源的部署节点，got %q", row.Region)
	}
	// CN 下同模型 ADMITTED 资源恰好 2 条（resA / resB），OVERSEAS 那条不能算进来。
	if row.AvailableCount != 2 {
		t.Fatalf("available_count 只统计同模型同 region 且已准入，期望 2，got %d", row.AvailableCount)
	}
	if row.BoundCount != 1 || row.ServiceState != customer.ServiceStateServing {
		t.Fatalf("投影行不符：%+v", *row)
	}

	// 把另一条 CN 资源改为已下架 → available_count 应降到 1。
	if _, err := db.ExecContext(ctx, `UPDATE public.resource SET state = 'OFFLINE' WHERE id = $1`, f.cnResB); err != nil {
		t.Fatalf("update resource: %v", err)
	}
	list, err = svc.ListCustomerModels(ctx, f.customerID, 0)
	if err != nil {
		t.Fatalf("list again: %v", err)
	}
	for _, item := range list {
		if item.StandardModelID == f.modelID && item.AvailableCount != 1 {
			t.Fatalf("下架后 available_count 期望 1，got %d", item.AvailableCount)
		}
	}
}

// TestCustomerResourceLinkStoreConfigReady 锁住 config_ready 的口径：
// **按模型行配置**（submission_row_with_config 的 base_url + key + enabled）判断，
// 不看申报快照（submission_row.test_base_url），也不允许表为空时 panic。
//
// 为什么需要这条测试：
//  1. 这段 SQL 在 ListCustomerModelServices 里是 30 来个 %s 的 Sprintf，
//     改条件时很容易把参数顺序弄错——错了不会编译报错，而是 SQL 里出现 %!s(MISSING)；
//  2. 生产库上 submission_row_with_config 可能整表为空（新库/清理过），
//     这时必须稳定返回 false，而不是靠 COALESCE 之外的某处炸掉。
func TestCustomerResourceLinkStoreConfigReady(t *testing.T) {
	store, db := openLinkTestStore(t)
	f := newLinkFixture(t, db)
	ctx := context.Background()

	// 一条 ACTIVE 绑定：让该模型出现在列表里（bound 分支）。
	now := time.Now().UTC()
	if _, err := store.CreateLink(ctx, customer.CreateLinkRecord{
		CustomerProfileID: f.customerID, StandardModelID: f.modelID, ResourceID: f.cnResA,
		State: customer.LinkStateActive, ActivationNote: "config_ready 用例", ActivatedAt: &now, CreatedBy: 1,
	}); err != nil {
		t.Fatalf("create link: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.ExecContext(context.Background(),
			`DELETE FROM public.submission_row_with_config WHERE resource_id = $1`, f.cnResA); err != nil {
			t.Logf("cleanup submission_row_with_config failed: %v", err)
		}
	})

	configReady := func() bool {
		t.Helper()
		rows, err := store.ListCustomerModelServices(ctx, f.customerID)
		if err != nil {
			t.Fatalf("list customer model services: %v", err)
		}
		for _, row := range rows {
			if row.StandardModelID == f.modelID {
				return row.ConfigReady
			}
		}
		t.Fatalf("模型 %d 没出现在接入模型列表里", f.modelID)
		return false
	}

	// ① 该资源没有任何模型行配置 → false，且不 panic（等价于整表为空的情形）。
	if configReady() {
		t.Fatal("没有 submission_row_with_config 行时 config_ready 必须是 false")
	}

	// ② 有地址 + 有 key + 启用 → true
	insertConfig := func(baseURL, key string, enabled bool, groupID any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
-- 必填列按迁移里的 NOT NULL 现状补齐：supplier_id / name / region / client_row_id 都是 NOT NULL。
INSERT INTO public.submission_row_with_config
  (submission_id, standard_model_id, supplier_model_name, coefficient, test_base_url, test_api_key_enc,
   resource_id, enabled, name, supplier_id, region, client_row_id)
VALUES ((SELECT id FROM public.submission ORDER BY id LIMIT 1), $1, 'qa-config-ready', 0.5000, $2, $3,
        $4, $5, 'QA 配置组', (SELECT supplier_id FROM public.resource WHERE id = $4), 'CN', gen_random_uuid())`,
			f.modelID, baseURL, key, f.cnResA, enabled); err != nil {
			t.Fatalf("insert submission_row_with_config: %v", err)
		}
	}
	insertConfig("https://qa-config.invalid/v1", "sk-qa-key", true, nil)
	if !configReady() {
		t.Fatal("有地址 + 有 key + enabled=true 时 config_ready 必须是 true")
	}

	// ③ 行被停用 → 等于没配置
	if _, err := db.ExecContext(ctx, `UPDATE public.submission_row_with_config SET enabled = FALSE WHERE resource_id = $1`, f.cnResA); err != nil {
		t.Fatalf("disable config row: %v", err)
	}
	if configReady() {
		t.Fatal("enabled=false 时 config_ready 必须是 false")
	}

	// ④ 有地址但没 key → 仍然算没配置
	if _, err := db.ExecContext(ctx,
		`UPDATE public.submission_row_with_config SET enabled = TRUE, test_api_key_enc = '' WHERE resource_id = $1`, f.cnResA); err != nil {
		t.Fatalf("clear key: %v", err)
	}
	if configReady() {
		t.Fatal("缺 key 时 config_ready 必须是 false")
	}
}
