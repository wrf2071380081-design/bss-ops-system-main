package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"model_bss/internal/domain/customer"
)

// 客户开通流程的仓储（迁移 000050，G4-B2）。
//
// 事务纪律：
//   - StartFlow：insert flow + node(1~2) + 模型明细 + 审计，同一事务；
//   - CompleteConfig：**一次事务里写 N 条 customer_resource_link** + 更新节点 + 推进流程 + 审计。
//     半个批次写进去比不写更糟（客户会看到「有一部分模型开通了」的假象），所以任何一条绑定
//     冲突（例如该模型已有生效来源）都整体回滚，返回可读 409 语义。
//   - CompleteContract：完成 CONTRACT + 把 CONFIG 从 WAITING 推到 IN_PROGRESS + 审计。
//
// 绑定插入刻意复用 CustomerResourceLinkStore.createLinkWith(tx, ...)：唯一索引识别、
// 错误文案与单条创建完全一致，不会出现"单条建和别人批量建口径不同"。

// CustomerOnboardingStore 客户开通流程仓储。
type CustomerOnboardingStore struct {
	db     *sql.DB
	schema string
	links  *CustomerResourceLinkStore
}

var _ customer.OnboardingStore = (*CustomerOnboardingStore)(nil)

// NewCustomerOnboardingStore 构造。links 与单条绑定共用同一个仓储实例（同一个 schema）。
func NewCustomerOnboardingStore(db *sql.DB, schema string, links *CustomerResourceLinkStore) (*CustomerOnboardingStore, error) {
	if db == nil || links == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("customer onboarding store")
	}
	return &CustomerOnboardingStore{db: db, schema: schema, links: links}, nil
}

func (s *CustomerOnboardingStore) table(name string) string { return s.schema + "." + name }

// mapOnboardingError 把 PG 错误翻译成领域错误。
//
// 23505 要分两种：
//   - 流程唯一索引 → 「该客户已有进行中流程」（应用层已先查，这里是并发兜底）。
//     000072 起索引换成 (owner_id, COALESCE(customer_quote_id,0))，
//     旧名保留是为了迁移未跑的环境也能给出同一句人话；
//   - 其它唯一冲突（绑定索引）→ 沿用绑定仓储的映射，保证与单条创建同一套文案。
func mapOnboardingError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return customer.ErrOnboardingFlowNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if pgErr.ConstraintName == "uk_flow_customer_quote_processing" ||
				pgErr.ConstraintName == "uk_flow_customer_processing" {
				return customer.ErrOnboardingInProgress
			}
			return mapLinkStorageError(err)
		case "40001":
			return customer.ErrOnboardingNodeNotReady
		case "23503":
			return customer.ErrCustomerProfileNotFound
		case "42703", "42P01", "42804", "42846", "42883":
			return customer.ErrOnboardingUnavailable
		}
	}
	return err
}

// auditFlow 写一条流程审计（before/after 由调用方给，nil 表示无）。
func (s *CustomerOnboardingStore) auditFlow(ctx context.Context, tx *sql.Tx, flowID, operatorID int64, action string, before, after map[string]any, reason, requestID string) error {
	encode := func(value map[string]any) any {
		if value == nil {
			return nil
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		return string(raw)
	}
	query := fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot,
                "before", "after", reason, request_id, created_at)
VALUES ('onboarding_flow', $1, $2, $3, (SELECT name FROM %s WHERE id = $3), $4::jsonb, $5::jsonb, NULLIF($6, ''), NULLIF($7, ''), now())`,
		s.table("operation_log"), s.table("internal_staff"))
	_, err := tx.ExecContext(ctx, query, flowID, action, operatorID, encode(before), encode(after), reason, requestID)
	return err
}

// OpenCustomerTaskAssignees 读审批派发的两类待办责任人（未关闭的）。
//
// 用途：审批已经派活但历史上没建流程（000063 之前审批不建流程），靠这两个人把流程补出来。
func (s *CustomerOnboardingStore) OpenCustomerTaskAssignees(ctx context.Context, customerProfileID int64) (int64, int64, error) {
	query := fmt.Sprintf(`
SELECT COALESCE(MAX(assignee_id) FILTER (WHERE biz_type = 'CUSTOMER_MODELS'), 0)   AS models_assignee,
       COALESCE(MAX(assignee_id) FILTER (WHERE biz_type = 'CUSTOMER_CONTRACT'), 0) AS contract_assignee
  FROM %s
 WHERE biz_id = $1 AND status = 'OPEN'
   AND biz_type IN ('CUSTOMER_MODELS', 'CUSTOMER_CONTRACT')`, s.table("todo_task"))
	var modelsAssignee, contractAssignee int64
	if err := s.db.QueryRowContext(ctx, query, customerProfileID).Scan(&modelsAssignee, &contractAssignee); err != nil {
		return 0, 0, mapOnboardingError(err)
	}
	return modelsAssignee, contractAssignee, nil
}

// CustomerRegion 读客户主体区域。
func (s *CustomerOnboardingStore) CustomerRegion(ctx context.Context, customerProfileID int64) (string, error) {
	var region string
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT region FROM %s WHERE id = $1`, s.table("customer_profile")), customerProfileID).Scan(&region); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", customer.ErrCustomerProfileNotFound
		}
		return "", mapOnboardingError(err)
	}
	return region, nil
}

// CustomerBusinessDocsReady 判断客户合同与授信资料是否已齐（完成 CONTRACT 节点的前置条件）。
//
// 口径对齐原型（Token-Ops v0.1.0 里 `key==='business'` 的完成校验）：
//   - 最新合同版本：资料编号非空 + 有附件；
//   - 最新授信版本（我方→客户）：资料编号非空 + 有附件 + 额度 > 0。
//
// 原型**没有「归档」这个动作**，「合同状态：办理中 / 已归档」是节点状态与
// 「是否存在带编号的合同」推导出来的展示标签。早先这里要求 contract.status='ARCHIVED'，
// 于是商务在「合同与授信」卡片上传完资料（状态停在办理中）后，办理弹窗却提示
// 「还差：合同资料」，与原型不一致。归档仍保留为档案维护动作，但不再是办理前置条件。
//
// 只认这两条事实，不看 customer_profile.contract_status（那个字段没有写入路径）。
func (s *CustomerOnboardingStore) CustomerBusinessDocsReady(ctx context.Context, customerProfileID int64) (bool, error) {
	query := fmt.Sprintf(`
WITH latest_contract AS (
    SELECT document_no, file_id
      FROM %s
     WHERE subject_type = 'CUSTOMER' AND subject_id = $1
     ORDER BY created_at DESC, id DESC
     LIMIT 1
), latest_credit AS (
    SELECT document_no, file_id, amount
      FROM %s
     WHERE subject_type = 'CUSTOMER' AND subject_id = $1 AND direction = 'US_TO_CUSTOMER'
     ORDER BY created_at DESC, id DESC
     LIMIT 1
)
SELECT
  EXISTS (SELECT 1 FROM latest_contract
           WHERE NULLIF(btrim(COALESCE(document_no, '')), '') IS NOT NULL
             AND NULLIF(btrim(COALESCE(file_id, '')), '') IS NOT NULL)
  AND EXISTS (SELECT 1 FROM latest_credit
               WHERE NULLIF(btrim(COALESCE(document_no, '')), '') IS NOT NULL
                 AND NULLIF(btrim(COALESCE(file_id, '')), '') IS NOT NULL
                 AND amount > 0)`, s.table("contract"), s.table("credit_line"))
	var ready bool
	if err := s.db.QueryRowContext(ctx, query, customerProfileID).Scan(&ready); err != nil {
		return false, mapOnboardingError(err)
	}
	return ready, nil
}

// StartFlow 建流程 + 节点 + 模型明细 + 审计（单事务）。
func (s *CustomerOnboardingStore) StartFlow(ctx context.Context, in customer.StartFlowRecord) (*customer.OnboardingFlow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	// 客户必须存在（顺带取区域，用于把 owner 语义钉死在 customer_profile 上）。
	var owner int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT id FROM %s WHERE id = $1`, s.table("customer_profile")), in.CustomerProfileID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrCustomerProfileNotFound
		}
		return nil, mapOnboardingError(err)
	}

	// 应用层先查一次，给出可读错误；真正的并发保护是部分唯一索引 uk_flow_customer_processing。
	var processing bool
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT EXISTS(SELECT 1 FROM %s WHERE kind = 'CUSTOMER' AND owner_id = $1 AND status = 'PROCESSING')`,
		s.table("onboarding_flow")), in.CustomerProfileID).Scan(&processing); err != nil {
		return nil, mapOnboardingError(err)
	}
	if processing {
		return nil, customer.ErrOnboardingInProgress
	}

	currentNode := customer.OnboardingNodeConfig
	if in.FirstOrder {
		currentNode = customer.OnboardingNodeContract
	}
	var flowID int64
	var createdAt, updatedAt time.Time
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
INSERT INTO %s (kind, owner_id, status, current_node)
VALUES ('CUSTOMER', $1, 'PROCESSING', $2)
RETURNING id, created_at, updated_at`, s.table("onboarding_flow")),
		in.CustomerProfileID, currentNode).Scan(&flowID, &createdAt, &updatedAt); err != nil {
		return nil, mapOnboardingError(err)
	}

	// 首单顺序是 CONTRACT → CONFIG：CONTRACT 立刻 IN_PROGRESS，
	// CONFIG 先挂 WAITING_PREDECESSOR，等合同授信完成后由 CompleteContract 推到 IN_PROGRESS。
	// 非首单只有 CONFIG，直接 IN_PROGRESS。
	configStatus := customer.OnboardingNodeInProgress
	if in.FirstOrder {
		configStatus = customer.OnboardingNodeWaiting
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (flow_id, node_key, status, assignee_id) VALUES ($1, 'CONTRACT', 'IN_PROGRESS', $2)`,
			s.table("onboarding_node")), flowID, in.ContractAssigneeID); err != nil {
			return nil, mapOnboardingError(err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (flow_id, node_key, status, assignee_id) VALUES ($1, 'CONFIG', $2, $3)`,
		s.table("onboarding_node")), flowID, configStatus, in.ConfigAssigneeID); err != nil {
		return nil, mapOnboardingError(err)
	}
	// 0.4.5 PRD 3.8：首次有效分派接入运营时自动确定客户长期责任人（保留超管已明确指定的人）。
	if in.ConfigAssigneeID > 0 {
		res, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s
   SET owner_sales_operator_id = $2, updated_at = now(), updated_by = $3
 WHERE id = $1
   AND owner_sales_operator_id IS NULL
   AND COALESCE(owner_assigned_by_admin, false) = false`, s.table("customer_profile")),
			in.CustomerProfileID, in.ConfigAssigneeID, in.OperatorID)
		if err != nil {
			return nil, mapOnboardingError(err)
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			afterOwner := fmt.Sprintf(`{"owner_staff_id":%d,"source":"FIRST_OPS_ASSIGNMENT"}`, in.ConfigAssigneeID)
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot, "before", "after", reason, request_id, created_at)
VALUES ('customer_profile', $1, 'ASSIGN_OWNER', $2, COALESCE((SELECT name FROM %s WHERE id = $2), ''),
        '{"owner_staff_id":null}'::jsonb, $3::jsonb, '首次有效分派接入运营自动确定客户责任人', NULLIF($4, ''), now())`,
				s.table("operation_log"), s.table("internal_staff")),
				in.CustomerProfileID, in.OperatorID, afterOwner, in.RequestID); err != nil {
				return nil, mapOnboardingError(err)
			}
		}
	}
	for _, model := range in.Models {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (flow_id, standard_model_id, resource_id) VALUES ($1, $2, $3)`,
			s.table("customer_onboarding_model")), flowID, model.StandardModelID, model.ResourceID); err != nil {
			return nil, mapOnboardingError(err)
		}
	}

	models := make([]map[string]any, 0, len(in.Models))
	for _, model := range in.Models {
		models = append(models, map[string]any{"standard_model_id": model.StandardModelID, "resource_id": model.ResourceID})
	}
	if err := s.auditFlow(ctx, tx, flowID, in.OperatorID, "START",
		nil,
		map[string]any{"kind": "CUSTOMER", "owner_id": in.CustomerProfileID, "first_order": in.FirstOrder, "current_node": currentNode, "models": models},
		in.Reason, in.RequestID); err != nil {
		return nil, mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapOnboardingError(err)
	}
	return s.GetFlow(ctx, in.CustomerProfileID)
}

// AddFlowModels 给进行中的流程追加「模型 × 资源」（单事务 + 审计）。
//
// 同一资源重复加会撞 uk_com_flow_resource：翻成业务错误，而不是 500。
func (s *CustomerOnboardingStore) AddFlowModels(ctx context.Context, flowID int64, models []customer.OnboardingModelInput, op *customer.OperationRecord, operatorID int64, requestID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT status FROM %s WHERE id = $1 AND kind = 'CUSTOMER' FOR UPDATE`, s.table("onboarding_flow")), flowID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return customer.ErrOnboardingFlowNotFound
		}
		return mapOnboardingError(err)
	}
	if status != customer.OnboardingFlowProcessing {
		return customer.ErrOnboardingConfigDone
	}

	added := make([]map[string]any, 0, len(models))
	for _, model := range models {
		res, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (flow_id, standard_model_id, resource_id) VALUES ($1, $2, $3)
ON CONFLICT (flow_id, resource_id) DO NOTHING`, s.table("customer_onboarding_model")),
			flowID, model.StandardModelID, model.ResourceID)
		if err != nil {
			return mapOnboardingError(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// 已经在这批里了：幂等语义，不报错也不算新增。
			continue
		}
		added = append(added, map[string]any{"standard_model_id": model.StandardModelID, "resource_id": model.ResourceID})
	}
	if len(added) > 0 {
		after := map[string]any{"models": added}
		// 生产侧登记原样留着（谁在什么时候、凭什么配的），和 BSS 里的操作人分开记：
		// 这一步可能是别人在生产平台做完、技术回来代填的。
		if op != nil {
			after["operation"] = map[string]any{
				"executed_at": op.ExecutedAt,
				"executed_by": op.ExecutedBy,
				"evidence":    op.Evidence,
			}
		}
		if err := s.auditFlow(ctx, tx, flowID, operatorID, "ADD_MODELS", nil,
			after, "追加待配置模型", requestID); err != nil {
			return mapOnboardingError(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return mapOnboardingError(err)
	}
	return nil
}

// CancelFlowModel 取消本次开通里一个「还没开通」的模型（单事务 + 审计）。
//
// 两条判断都必须串在同一把行锁后面：先锁流程再锁模型明细，
// 否则「完成 CONFIG 写绑定」和「取消某个模型」并发时可能把已经写成 OPENED 的行改回 CANCELED。
//
// 全部取消要顺手收口流程（对齐 06-state §127「全取消不显示全成功」，与 CompleteConfig
// 里 opened==0 的分支同口径）：否则这条流程会永远停在 PROCESSING，
// 而 uk_flow_customer_processing 又不允许同客户同报价再来一条，客户就被卡死了。
func (s *CustomerOnboardingStore) CancelFlowModel(ctx context.Context, customerProfileID, flowID, standardModelID int64, reason string, operatorID int64, requestID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID int64
	var flowStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT owner_id, status FROM %s WHERE id = $1 AND kind = 'CUSTOMER' FOR UPDATE`,
		s.table("onboarding_flow")), flowID).Scan(&ownerID, &flowStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return customer.ErrOnboardingFlowNotFound
		}
		return mapOnboardingError(err)
	}
	// 越权与不存在同一个错误：不能靠报错文案探出「这个流程是谁的」。
	if ownerID != customerProfileID {
		return customer.ErrOnboardingFlowNotFound
	}
	if flowStatus != customer.OnboardingFlowProcessing {
		return customer.ErrOnboardingConfigDone
	}

	var modelStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT status FROM %s WHERE flow_id = $1 AND standard_model_id = $2 ORDER BY id LIMIT 1 FOR UPDATE`,
		s.table("customer_onboarding_model")), flowID, standardModelID).Scan(&modelStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return customer.ErrOnboardingFlowNotFound
		}
		return mapOnboardingError(err)
	}
	if modelStatus != "PENDING" {
		return customer.ErrOnboardingModelNotCancelable
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', cancel_reason = $3 WHERE flow_id = $1 AND standard_model_id = $2 AND status = 'PENDING'`,
		s.table("customer_onboarding_model")), flowID, standardModelID, reason); err != nil {
		return mapOnboardingError(err)
	}

	// 全取消：CONFIG 节点与流程一起按取消收口，别留一条走不下去的 PROCESSING 流程。
	var pending int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT count(*) FROM %s WHERE flow_id = $1 AND status = 'PENDING'`,
		s.table("customer_onboarding_model")), flowID).Scan(&pending); err != nil {
		return mapOnboardingError(err)
	}
	after := map[string]any{"standard_model_id": standardModelID, "status": "CANCELED", "cancel_reason": reason}
	if pending == 0 {
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', completed_at = $2, note = $3
 WHERE flow_id = $1 AND node_key = 'CONFIG' AND enabled AND status <> 'COMPLETED'`,
			s.table("onboarding_node")), flowID, now, reason); err != nil {
			return mapOnboardingError(err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', current_node = NULL, updated_at = $2 WHERE id = $1`,
			s.table("onboarding_flow")), flowID, now); err != nil {
			return mapOnboardingError(err)
		}
		after["flow_status"] = "CANCELED"
	}
	if err := s.auditFlow(ctx, tx, flowID, operatorID, "CANCEL_MODEL",
		map[string]any{"standard_model_id": standardModelID, "status": modelStatus},
		after, reason, requestID); err != nil {
		return mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return mapOnboardingError(err)
	}
	return nil
}

// AutoConfigReady 判断「本次申请是否已经配齐」，供 AddFlowModels 之后自动完成 CONFIG。
//
// 口径刻意与「接入模型」页的待配置行（customer_resource_link_store.go 的 pending 分支）一致：
// 取每张报价单**最新一次**已批准（APPROVED / PARTIAL）审批的批准行，只要还有一条既不在
// 本次流程明细里、也没有未归档绑定，就不算配齐。两边口径不一致会变成「界面已经没有
// 待配置行了，节点却还挂着不让完成」。
//
// 为什么要区分「根本没有审批」：手工发起开通（StartFlow）不走审批，这次要配哪些模型
// 只存在于用户提交时的表单里，没有可对照的批准集，判不出"配齐"，返回 false 让它继续
// 走手动「完成节点」，不要把没配完的流程误收尾。
func (s *CustomerOnboardingStore) AutoConfigReady(ctx context.Context, customerProfileID, flowID int64) (bool, error) {
	if customerProfileID <= 0 || flowID <= 0 {
		return false, nil
	}
	// 2026-12-07（报价去审批）：判"配齐"的模型来源必须与接入模型页的候选**同一口径**，
	// 否则会出现「界面已经没有待配置行了，节点却还挂着不让完成」。
	//   ① 已定稿（导出过）报价的明细行 —— 新主路径；
	//   ② 存量兜底：明细已丢失的历史定稿单，仍读当年审批行（与 resource_link_store 的 b2 同源）。
	approvalScope := fmt.Sprintf(`
      FROM (
        SELECT res.standard_model_id
          FROM %s q
          JOIN %s i ON i.customer_quote_id = q.id
          JOIN %s res ON res.id = i.resource_id
         WHERE q.customer_id = $1
           AND q.exported_at IS NOT NULL
           AND i.resource_id IS NOT NULL
           AND res.standard_model_id > 0
           AND EXISTS (SELECT 1 FROM %s sm WHERE sm.id = res.standard_model_id)
        UNION
        SELECT r.standard_model_id
          FROM %s r
          JOIN %s a ON a.id = r.approval_id
          JOIN %s q ON q.id = a.customer_quote_id
         WHERE q.customer_id = $1
           AND r.standard_model_id > 0
           AND r.result = 'APPROVED'
           AND a.status IN ('APPROVED','PARTIAL')
           AND a.id = (SELECT max(a2.id) FROM %s a2
                        WHERE a2.customer_quote_id = q.id AND a2.status IN ('APPROVED','PARTIAL'))
           AND NOT EXISTS (SELECT 1 FROM %s i2 WHERE i2.customer_quote_id = q.id)
           AND EXISTS (SELECT 1 FROM %s sm WHERE sm.id = r.standard_model_id)
      ) r`,
		s.table("customer_quote"), s.table("customer_quote_item"), s.table("resource"), s.table("standard_model"),
		s.table("customer_quote_approval_row"), s.table("customer_quote_approval"), s.table("customer_quote"),
		s.table("customer_quote_approval"), s.table("customer_quote_item"), s.table("standard_model"))

	query := fmt.Sprintf(`
SELECT
  EXISTS (SELECT 1 %s)
  AND NOT EXISTS (
      SELECT 1 %s
         AND NOT EXISTS (SELECT 1 FROM %s m
                          WHERE m.flow_id = $2 AND m.standard_model_id = r.standard_model_id)
         AND NOT EXISTS (SELECT 1 FROM %s l
                          WHERE l.customer_profile_id = $1
                            AND l.standard_model_id = r.standard_model_id
                            AND l.archived = FALSE)
  )`, approvalScope, approvalScope,
		s.table("customer_onboarding_model"), s.table("customer_resource_link"))

	var ready bool
	if err := s.db.QueryRowContext(ctx, query, customerProfileID, flowID).Scan(&ready); err != nil {
		// 判据查不出来时按"没配齐"处理（调用方会继续走手动完成节点），
		// 但不能静默：否则排查"为什么没自动完成"时完全看不到线索。
		log.Printf("[auto-config] readiness sql failed: customer=%d flow=%d err=%v", customerProfileID, flowID, err)
		return false, mapOnboardingError(err)
	}
	return ready, nil
}

// LoadNodeContext 读完成节点前的上下文。
func (s *CustomerOnboardingStore) LoadNodeContext(ctx context.Context, nodeID int64) (*customer.OnboardingNodeContext, error) {
	query := fmt.Sprintf(`
SELECT n.id, n.node_key, n.status, COALESCE(n.assignee_id, 0),
       f.id, f.status, f.owner_id,
       COALESCE((SELECT c.status FROM %s c WHERE c.flow_id = f.id AND c.node_key = 'CONFIG' AND c.enabled), ''),
       COALESCE((SELECT c.status = 'COMPLETED' FROM %s c WHERE c.flow_id = f.id AND c.node_key = 'CONTRACT' AND c.enabled), FALSE)
  FROM %s n
  JOIN %s f ON f.id = n.flow_id
 WHERE n.id = $1 AND f.kind = 'CUSTOMER' AND n.enabled`,
		s.table("onboarding_node"), s.table("onboarding_node"), s.table("onboarding_node"), s.table("onboarding_flow"))
	var out customer.OnboardingNodeContext
	if err := s.db.QueryRowContext(ctx, query, nodeID).Scan(
		&out.NodeID, &out.NodeKey, &out.NodeStatus, &out.NodeAssigneeID,
		&out.FlowID, &out.FlowStatus, &out.CustomerProfileID, &out.ConfigNodeStatus, &out.ContractCompleted,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrOnboardingNodeNotFound
		}
		return nil, mapOnboardingError(err)
	}
	return &out, nil
}

// CompleteConfig 写绑定 + 完成 CONFIG + 推进/收尾流程（单事务）。
// QuoteAppliedModels 读该客户最近一张已导出报价的「模型 × 资源」，按模型去重。
//
// 为什么以「已导出报价」为准：报价没导出就等于还没定稿（2026-12-07 口径），
// 拿它开通会把还在改的模型开给客户。deselected == nil 时返回全部，非空时只返回这些模型。
func (s *CustomerOnboardingStore) QuoteAppliedModels(ctx context.Context, customerProfileID int64, modelIDs []int64) ([]customer.OnboardingModelInput, error) {
	if customerProfileID <= 0 {
		return nil, customer.ErrCustomerProfileNotFound
	}
	return quoteAppliedModels(ctx, s.db, s.table, customerProfileID, modelIDs)
}

// quoteApplicableQuerier 是 *sql.DB 与 *sql.Tx 的公共读能力（补建流程与完成配置都用它）。
type quoteApplicableQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// quoteAppliedModels 从最近一张已导出报价里取「标准模型 × 资源」，每个模型只留一条（资源 id 最小）。
//
// 同一模型可能挂多条来源（多资源），但开通流程的模型明细**一个模型一行**
// （uk_com_flow_resource 是 flow+resource 唯一，模型维度去重交给这里）。
func quoteAppliedModels(ctx context.Context, q quoteApplicableQuerier, table func(string) string, customerProfileID int64, modelIDs []int64) ([]customer.OnboardingModelInput, error) {
	args := []any{customerProfileID}
	filter := ""
	if len(modelIDs) > 0 {
		args = append(args, modelIDs)
		filter = " AND res.standard_model_id = ANY($2)"
	}
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`
SELECT DISTINCT ON (res.standard_model_id) res.standard_model_id, res.id
  FROM %s cq
  JOIN %s i ON i.customer_quote_id = cq.id
  JOIN %s res ON res.id = i.resource_id
 WHERE cq.customer_id = $1
   AND cq.exported_at IS NOT NULL
   AND i.resource_id IS NOT NULL%s
   AND cq.id = (SELECT id FROM %s
                 WHERE customer_id = $1 AND exported_at IS NOT NULL
                 ORDER BY exported_at DESC, id DESC LIMIT 1)
 ORDER BY res.standard_model_id, res.id`,
		table("customer_quote"), table("customer_quote_item"), table("resource"), filter, table("customer_quote")), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]customer.OnboardingModelInput, 0, 4)
	for rows.Next() {
		var model customer.OnboardingModelInput
		if err := rows.Scan(&model.StandardModelID, &model.ResourceID); err != nil {
			return nil, err
		}
		out = append(out, model)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *CustomerOnboardingStore) CompleteConfig(ctx context.Context, in customer.CompleteConfigRecord) (*customer.OnboardingFlow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID int64
	var flowStatus, currentNode string
	var flowQuoteID sql.NullInt64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT owner_id, status, COALESCE(current_node, ''), customer_quote_id FROM %s WHERE id = $1 AND kind = 'CUSTOMER' FOR UPDATE`,
		s.table("onboarding_flow")), in.FlowID).Scan(&ownerID, &flowStatus, &currentNode, &flowQuoteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrOnboardingFlowNotFound
		}
		return nil, mapOnboardingError(err)
	}
	if flowStatus != customer.OnboardingFlowProcessing {
		return nil, customer.ErrOnboardingNodeCompleted
	}

	var nodeID int64
	var nodeStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT id, status FROM %s WHERE flow_id = $1 AND node_key = 'CONFIG' AND enabled FOR UPDATE`,
		s.table("onboarding_node")), in.FlowID).Scan(&nodeID, &nodeStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrOnboardingNodeNotFound
		}
		return nil, mapOnboardingError(err)
	}
	if nodeStatus == customer.OnboardingNodeCompleted {
		return nil, customer.ErrOnboardingNodeCompleted
	}
	if nodeStatus != customer.OnboardingNodeInProgress {
		return nil, customer.ErrOnboardingNodeNotReady
	}

	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`
SELECT standard_model_id, resource_id FROM %s WHERE flow_id = $1 ORDER BY id`,
		s.table("customer_onboarding_model")), in.FlowID)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	type modelRow struct{ standardModelID, resourceID int64 }
	models := make([]modelRow, 0, 4)
	for rows.Next() {
		var m modelRow
		if err := rows.Scan(&m.standardModelID, &m.resourceID); err != nil {
			_ = rows.Close()
			return nil, mapOnboardingError(err)
		}
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, mapOnboardingError(err)
	}
	_ = rows.Close()
	// 2026-12-07（防御）：历史上已经存在的「空壳流程」（customer_onboarding_model 0 行）
	// 靠界面勾选救回来 —— 请求里带 model_ids 就按「已导出报价明细 → 资源 → 标准模型」反查补齐。
	// 必须校验：请求的模型必须在客户的已导出报价里出现过，否则 400（防越权开模型）。
	if len(models) == 0 {
		if len(in.ModelIDs) == 0 {
			return nil, customer.ErrOnboardingModelsRequired
		}
		recovered, rerr := quoteAppliedModels(ctx, tx, s.table, ownerID, in.ModelIDs)
		if rerr != nil {
			return nil, mapOnboardingError(rerr)
		}
		if len(recovered) == 0 {
			return nil, customer.ErrOnboardingModelNotInQuote
		}
		wanted := make(map[int64]bool, len(in.ModelIDs))
		for _, id := range in.ModelIDs {
			if id > 0 {
				wanted[id] = true
			}
		}
		if len(recovered) != len(wanted) {
			// 请求里混了不在报价里的模型：整体拒绝，不"忽略多余的那几个"——
			// 静默忽略会让操作人以为都开了。
			return nil, customer.ErrOnboardingModelNotInQuote
		}
		models = make([]modelRow, 0, len(recovered))
		for _, item := range recovered {
			// 顺手把明细补进流程：否则流程仍是空壳（后续「取消办理」「进度展示」都看不到模型），
			// 而且下面把 status 置 OPENED 的 UPDATE 会命中 0 行。
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
INSERT INTO %s (flow_id, standard_model_id, resource_id, status) VALUES ($1, $2, $3, 'PENDING')
ON CONFLICT DO NOTHING`, s.table("customer_onboarding_model")),
				in.FlowID, item.StandardModelID, item.ResourceID); err != nil {
				return nil, mapOnboardingError(err)
			}
			models = append(models, modelRow{standardModelID: item.StandardModelID, resourceID: item.ResourceID})
		}
	}

	// 逐条写绑定：任何一条撞唯一索引（该资源已绑定）都整体回滚。
	// 多通道（同客户同模型多条来源）已放开，这里不再会因为「同模型已有生效来源」整批失败。
	now := time.Now().UTC()
	note := fmt.Sprintf("客户开通流程完成资源配置（流程 %d）", in.FlowID)
	// 绑定记住"依据哪张报价"：流程按报价拆分后，这是按报价追溯绑定/待配置的唯一线索。
	var quoteRef *int64
	if flowQuoteID.Valid && flowQuoteID.Int64 > 0 {
		quoteID := flowQuoteID.Int64
		quoteRef = &quoteID
	}
	// 本次确认的范围：ModelIDs 为空视为整批（历史行为）；非空时未列出的按取消处理。
	selected := make(map[int64]bool, len(in.ModelIDs))
	for _, id := range in.ModelIDs {
		if id > 0 {
			selected[id] = true
		}
	}
	partial := len(selected) > 0
	opened, canceled := 0, 0
	for _, m := range models {
		if partial && !selected[m.standardModelID] {
			// 取消只针对未开通模型，并留原因（15-ux §79）。
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', cancel_reason = $3 WHERE flow_id = $1 AND standard_model_id = $2 AND status = 'PENDING'`,
				s.table("customer_onboarding_model")), in.FlowID, m.standardModelID, in.Reason); err != nil {
				return nil, mapOnboardingError(err)
			}
			canceled++
			continue
		}
		// 若单模型确认开通已提前建立有效绑定，直接视为已开通并推进节点，避免重复插入撞 uk_crl_customer_resource。
		var alreadyLinked bool
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT EXISTS(SELECT 1 FROM %s WHERE customer_profile_id = $1 AND resource_id = $2 AND archived = FALSE)`,
			s.table("customer_resource_link")), ownerID, m.resourceID).Scan(&alreadyLinked); err != nil {
			return nil, mapOnboardingError(err)
		}
		if !alreadyLinked {
			if _, err := s.links.createLinkWith(ctx, tx, customer.CreateLinkRecord{
				CustomerProfileID: ownerID,
				StandardModelID:   m.standardModelID,
				ResourceID:        m.resourceID,
				QuoteID:           quoteRef,
				State:             customer.LinkStateActive,
				ActivationNote:    note,
				ActivatedAt:       &now,
				CreatedBy:         in.OperatorID,
				RequestID:         in.RequestID,
			}); err != nil {
				return nil, err // 已经是领域错误（ErrLinkDuplicateResource 等），整批回滚
			}
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'OPENED' WHERE flow_id = $1 AND standard_model_id = $2 AND status <> 'CANCELED'`,
			s.table("customer_onboarding_model")), in.FlowID, m.standardModelID); err != nil {
			return nil, mapOnboardingError(err)
		}
		opened++
	}
	// 需求 11：真正开通出至少一个模型 = 商机转合作。
	//
	// 只把 false 置 true，**没有任何路径改回 false** —— 所以「停用」不会让阶段回退
	// （停用是 status 维度的事，阶段是 established 维度的事，两个维度分开）。
	// 放在「全取消」判断之前：全部取消时 opened==0，本句自然不会执行。
	if opened > 0 {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET established = TRUE, updated_at = $2 WHERE id = $1 AND established = FALSE`,
			s.table("customer_profile")), ownerID, now); err != nil {
			return nil, mapOnboardingError(err)
		}
	}

	// 全取消不等于全成功（06-state §127）：一个都没开通时把流程按取消收口，不写 COMPLETED。
	if opened == 0 && canceled > 0 {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', completed_at = $2, note = $3 WHERE id = $1`,
			s.table("onboarding_node")), nodeID, time.Now().UTC(), in.Reason); err != nil {
			return nil, mapOnboardingError(err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', current_node = NULL, updated_at = $2 WHERE id = $1`,
			s.table("onboarding_flow")), in.FlowID, time.Now().UTC()); err != nil {
			return nil, mapOnboardingError(err)
		}
		return s.GetFlow(ctx, ownerID)
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'COMPLETED', completed_at = $2, note = $3 WHERE id = $1`,
		s.table("onboarding_node")), nodeID, now, in.Reason); err != nil {
		return nil, mapOnboardingError(err)
	}

	var remaining int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT count(*) FROM %s WHERE flow_id = $1 AND enabled AND status NOT IN ('COMPLETED','DONE','CANCELED')`,
		s.table("onboarding_node")), in.FlowID).Scan(&remaining); err != nil {
		return nil, mapOnboardingError(err)
	}
	after := map[string]any{"node_key": "CONFIG", "node_status": "COMPLETED"}
	// 本节点没有办理人（历史/补建）：放行了，但审计要能看出「这不是本人办的」。
	if in.UnassignedNode {
		after["unassigned_node"] = true
	}
	if remaining == 0 {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'COMPLETED', current_node = NULL, updated_at = $2 WHERE id = $1`,
			s.table("onboarding_flow")), in.FlowID, now); err != nil {
			return nil, mapOnboardingError(err)
		}
		after["flow_status"] = customer.OnboardingFlowCompleted
	} else {
		// 理论上不会发生（CONFIG 是最后一个节点），保留推进逻辑以防将来加节点。
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'IN_PROGRESS' WHERE flow_id = $1 AND enabled AND status = 'WAITING_PREDECESSOR'`,
			s.table("onboarding_node")), in.FlowID); err != nil {
			return nil, mapOnboardingError(err)
		}
	}
	if err := s.auditFlow(ctx, tx, in.FlowID, in.OperatorID, "COMPLETE_CONFIG",
		map[string]any{"node_key": "CONFIG", "node_status": nodeStatus, "flow_status": flowStatus, "current_node": currentNode},
		after, in.Reason, in.RequestID); err != nil {
		return nil, mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapOnboardingError(err)
	}
	return s.GetFlow(ctx, ownerID)
}

// CompleteContract 完成 CONTRACT 并把 CONFIG 推到 IN_PROGRESS（单事务）。
func (s *CustomerOnboardingStore) CompleteContract(ctx context.Context, in customer.CompleteContractRecord) (*customer.OnboardingFlow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID int64
	var flowStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT owner_id, status FROM %s WHERE id = $1 AND kind = 'CUSTOMER' FOR UPDATE`,
		s.table("onboarding_flow")), in.FlowID).Scan(&ownerID, &flowStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrOnboardingFlowNotFound
		}
		return nil, mapOnboardingError(err)
	}
	if flowStatus != customer.OnboardingFlowProcessing {
		return nil, customer.ErrOnboardingNodeCompleted
	}

	var status string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT status FROM %s WHERE id = $1 AND flow_id = $2 AND node_key = 'CONTRACT' AND enabled FOR UPDATE`,
		s.table("onboarding_node")), in.NodeID, in.FlowID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrOnboardingNodeNotFound
		}
		return nil, mapOnboardingError(err)
	}
	if status == customer.OnboardingNodeCompleted {
		return nil, customer.ErrOnboardingNodeCompleted
	}
	if status != customer.OnboardingNodeInProgress {
		return nil, customer.ErrOnboardingNodeNotReady
	}

	now := time.Now().UTC()
	// 节点 note 同时记录「当前是按办理人确认完成的」这件事：
	// 客户版 F12 provider 尚未实现，若不写清楚，后来人会以为这里漏了就绪校验。
	note := strings.TrimSpace(in.Reason) + "\nF12 就绪能力待客户版 provider 就绪后启用（当前按办理人确认完成）"
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'COMPLETED', completed_at = $2, note = $3 WHERE id = $1`,
		s.table("onboarding_node")), in.NodeID, now, note); err != nil {
		return nil, mapOnboardingError(err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'IN_PROGRESS' WHERE flow_id = $1 AND enabled AND node_key = 'CONFIG' AND status = 'WAITING_PREDECESSOR'`,
		s.table("onboarding_node")), in.FlowID); err != nil {
		return nil, mapOnboardingError(err)
	}
	// 收口判断（2026-11-19 修）：CONFIG 与 CONTRACT 现在是并行办理，技术可能先办完 CONFIG。
	// 此前这里无条件把 current_node 改回 'CONFIG'，于是「先 CONFIG 后 CONTRACT」时
	// 两个节点都已完成、流程却永远停在 PROCESSING，档案页一直显示「办理中」，
	// 也无法再发起下一单。改为：没有剩余节点就整单收口。
	var remaining int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT count(*) FROM %s WHERE flow_id = $1 AND enabled AND status NOT IN ('COMPLETED','DONE','CANCELED')`,
		s.table("onboarding_node")), in.FlowID).Scan(&remaining); err != nil {
		return nil, mapOnboardingError(err)
	}
	nextNode := "CONFIG"
	if remaining == 0 {
		nextNode = ""
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'COMPLETED', current_node = NULL, updated_at = $2 WHERE id = $1`,
			s.table("onboarding_flow")), in.FlowID, now); err != nil {
			return nil, mapOnboardingError(err)
		}
	} else if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET current_node = 'CONFIG', updated_at = $2 WHERE id = $1`,
		s.table("onboarding_flow")), in.FlowID, now); err != nil {
		return nil, mapOnboardingError(err)
	}
	after := map[string]any{
		"node_key": "CONTRACT", "node_status": "COMPLETED", "current_node": nextNode,
		"confirmation": "合同与授信已归档（办理人确认，客户侧不走 F12 就绪快照）",
	}
	if in.UnassignedNode {
		after["unassigned_node"] = true
	}
	if in.F12Reference != "" {
		after["f12_reference"] = in.F12Reference
	}
	if err := s.auditFlow(ctx, tx, in.FlowID, in.OperatorID, "COMPLETE_CONTRACT",
		map[string]any{"node_key": "CONTRACT", "node_status": status, "current_node": "CONTRACT"},
		after,
		in.Reason, in.RequestID); err != nil {
		return nil, mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapOnboardingError(err)
	}
	return s.GetFlow(ctx, ownerID)
}

// GetFlow 读该客户**当前**的一条开通流程（含节点、模型明细、绑定）。
//
// 2026-11-20 起一个客户可以有多条流程（每张报价一条）。"当前"取法：
// 先取进行中（PROCESSING），都没有再取最新一条历史流程——否则第二张报价一提交，
// 第一张还在办的流程就从客户详情里消失，办理人点进去看不到自己在办的那一单。
func (s *CustomerOnboardingStore) GetFlow(ctx context.Context, customerProfileID int64) (*customer.OnboardingFlow, error) {
	flowQuery := fmt.Sprintf(`
SELECT id, owner_id, status, COALESCE(current_node, ''), created_at, updated_at
  FROM %s WHERE kind = 'CUSTOMER' AND owner_id = $1
 ORDER BY (status = 'PROCESSING') DESC, id DESC LIMIT 1`, s.table("onboarding_flow"))
	flow := customer.OnboardingFlow{CustomerProfileID: customerProfileID}
	if err := s.db.QueryRowContext(ctx, flowQuery, customerProfileID).Scan(
		&flow.ID, &flow.CustomerProfileID, &flow.Status, &flow.CurrentNode, &flow.CreatedAt, &flow.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // 由领域层翻译成 ErrOnboardingFlowNotFound
		}
		return nil, mapOnboardingError(err)
	}

	nodesQuery := fmt.Sprintf(`
SELECT n.id, n.node_key, n.status, COALESCE(n.assignee_id, 0), COALESCE(st.name, ''), n.completed_at, COALESCE(n.note, '')
  FROM %s n LEFT JOIN %s st ON st.id = n.assignee_id
 WHERE n.flow_id = $1 AND n.enabled
 ORDER BY CASE n.node_key WHEN 'CONTRACT' THEN 1 WHEN 'CONFIG' THEN 2 ELSE 3 END, n.id`,
		s.table("onboarding_node"), s.table("internal_staff"))
	rows, err := s.db.QueryContext(ctx, nodesQuery, flow.ID)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	flow.Nodes = make([]customer.OnboardingNode, 0, 2)
	for rows.Next() {
		var node customer.OnboardingNode
		var completed sql.NullTime
		if err := rows.Scan(&node.ID, &node.Key, &node.Status, &node.AssigneeID, &node.AssigneeName, &completed, &node.Note); err != nil {
			_ = rows.Close()
			return nil, mapOnboardingError(err)
		}
		if completed.Valid {
			value := completed.Time.UTC()
			node.CompletedAt = &value
		}
		flow.Nodes = append(flow.Nodes, node)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, mapOnboardingError(err)
	}
	_ = rows.Close()

	modelsQuery := fmt.Sprintf(`
SELECT m.standard_model_id, COALESCE(sm.name, ''), m.resource_id, COALESCE(s.name, ''), COALESCE(r.region, '')
  FROM %s m
  JOIN %s sm ON sm.id = m.standard_model_id
  JOIN %s r ON r.id = m.resource_id
  JOIN %s s ON s.id = r.supplier_id
 WHERE m.flow_id = $1 ORDER BY m.id`,
		s.table("customer_onboarding_model"), s.table("standard_model"), s.table("resource"), s.table("supplier"))
	modelRows, err := s.db.QueryContext(ctx, modelsQuery, flow.ID)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	flow.Models = make([]customer.OnboardingModelRow, 0, 4)
	for modelRows.Next() {
		var row customer.OnboardingModelRow
		if err := modelRows.Scan(&row.StandardModelID, &row.ModelName, &row.ResourceID, &row.SupplierName, &row.Region); err != nil {
			_ = modelRows.Close()
			return nil, mapOnboardingError(err)
		}
		flow.Models = append(flow.Models, row)
	}
	if err := modelRows.Err(); err != nil {
		_ = modelRows.Close()
		return nil, mapOnboardingError(err)
	}
	_ = modelRows.Close()

	linksQuery := fmt.Sprintf(`
SELECT %s FROM %s
 WHERE customer_profile_id = $1 AND archived = FALSE
   AND standard_model_id IN (SELECT standard_model_id FROM %s WHERE flow_id = $2)
 ORDER BY id`, linkColumns, s.table("customer_resource_link"), s.table("customer_onboarding_model"))
	linkRows, err := s.db.QueryContext(ctx, linksQuery, customerProfileID, flow.ID)
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	flow.Links = make([]customer.ResourceLink, 0, 4)
	for linkRows.Next() {
		link, err := scanLink(linkRows)
		if err != nil {
			_ = linkRows.Close()
			return nil, mapOnboardingError(err)
		}
		flow.Links = append(flow.Links, *link)
	}
	if err := linkRows.Err(); err != nil {
		_ = linkRows.Close()
		return nil, mapOnboardingError(err)
	}
	_ = linkRows.Close()
	return &flow, nil
}

// ------------------------------------------------------------------
// 需求 08：单模型确认开通 / 按明细取消
// ------------------------------------------------------------------

// LoadModelDetailContext 读确认/取消前的明细上下文（只读，不加锁；真正判定在事务里做）。
func (s *CustomerOnboardingStore) LoadModelDetailContext(ctx context.Context, onboardingModelID int64) (*customer.ModelDetailContext, error) {
	var out customer.ModelDetailContext
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(`
SELECT m.id, m.flow_id, f.owner_id, m.standard_model_id, COALESCE(m.resource_id, 0), m.status, f.status,
       COALESCE(cp.region, ''), COALESCE(r.region, ''), COALESCE(r.standard_model_id, 0), COALESCE(r.state, ''),
       COALESCE((SELECT n.assignee_id FROM %s n
                  WHERE n.flow_id = f.id AND n.node_key = 'CONFIG' AND n.enabled LIMIT 1), 0)
  FROM %s m
  JOIN %s f ON f.id = m.flow_id
  LEFT JOIN %s cp ON cp.id = f.owner_id
  LEFT JOIN %s r ON r.id = m.resource_id
 WHERE m.id = $1`, s.table("onboarding_node"), s.table("customer_onboarding_model"), s.table("onboarding_flow"),
		s.table("customer_profile"), s.table("resource")), onboardingModelID).
		Scan(&out.ID, &out.FlowID, &out.CustomerID, &out.StandardModelID, &out.ResourceID, &out.Status, &out.FlowStatus,
			&out.CustomerRegion, &out.ResourceRegion, &out.ResourceModelID, &out.ResourceState, &out.ConfigAssignee)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, customer.ErrOnboardingModelNotFound
	}
	if err != nil {
		return nil, mapOnboardingError(err)
	}
	return &out, nil
}

// ConfirmOnboardingModel 单事务确认一个明细（需求 08 §4.2）。
//
// 顺序不能改：锁流程 → 锁明细 → 逐条校验 → 写绑定 → 改明细（RowsAffected 必须=1）→ 审计。
// 校验全部在**持锁之后**做，否则两个人同时点确认会都通过校验、只有一条能插进去，
// 另一条拿到唯一索引冲突而不是可读的"已开通"。
func (s *CustomerOnboardingStore) ConfirmOnboardingModel(ctx context.Context, in customer.ConfirmModelRecord) (int64, error) {
	if in.OnboardingModelID <= 0 || in.OperatorID <= 0 {
		return 0, customer.ErrOnboardingModelNotFound
	}
	at := in.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var flowID, customerID, modelID, resourceID int64
	var flowStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT flow_id, status FROM %s WHERE id = $1 FOR UPDATE`,
		s.table("customer_onboarding_model")), in.OnboardingModelID).Scan(&flowID, &flowStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, customer.ErrOnboardingModelNotFound
		}
		return 0, mapOnboardingError(err)
	}
	var ownerID int64
	var kind, flowRowStatus string
	// 需求 09 修补：建绑定要把「开通时依据的报价单」一起记下来。
	// 之前这里没取 customer_quote_id，导致按明细开通的 link.quote_id 恒为 NULL，
	// 重新报价入口因此报「该模型没有历史报价单」（2026-12-21 实测）。
	var flowQuoteID sql.NullInt64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT owner_id, kind, status, customer_quote_id FROM %s WHERE id = $1 FOR UPDATE`,
		s.table("onboarding_flow")), flowID).Scan(&ownerID, &kind, &flowRowStatus, &flowQuoteID); err != nil {
		return 0, mapOnboardingError(err)
	}
	if kind != "CUSTOMER" || flowRowStatus != customer.OnboardingFlowProcessing {
		return 0, customer.ErrOnboardingConfigDone
	}
	customerID = ownerID

	// 明细状态 + 资源事实一次取出（锁住明细行，避免并发改状态）。
	var modelStatus string
	var resID, resModelID int64
	var resRegion, resState string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT m.status, COALESCE(m.standard_model_id, 0), COALESCE(m.resource_id, 0),
       COALESCE(r.region, ''), COALESCE(r.standard_model_id, 0), COALESCE(r.state, '')
  FROM %s m LEFT JOIN %s r ON r.id = m.resource_id
 WHERE m.id = $1 FOR UPDATE OF m`,
		s.table("customer_onboarding_model"), s.table("resource")), in.OnboardingModelID).
		Scan(&modelStatus, &modelID, &resID, &resRegion, &resModelID, &resState); err != nil {
		return 0, mapOnboardingError(err)
	}
	resourceID = resID
	// ① 明细状态
	switch modelStatus {
	case customer.OnboardingModelOpened:
		return 0, customer.ErrOnboardingModelAlreadyOpened
	case customer.OnboardingModelCanceled:
		return 0, customer.ErrOnboardingModelCanceled
	case customer.OnboardingModelPending:
	default:
		return 0, customer.ErrOnboardingModelCanceled
	}
	// ② 办理人
	var assignee int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT COALESCE(assignee_id, 0) FROM %s WHERE flow_id = $1 AND node_key = 'CONFIG' AND enabled LIMIT 1`,
		s.table("onboarding_node")), flowID).Scan(&assignee); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, mapOnboardingError(err)
	}
	if assignee > 0 && assignee != in.OperatorID {
		return 0, customer.ErrNotAssignee
	}
	// ③ 资源与明细自洽 + 已准入
	if resourceID <= 0 || resModelID != modelID {
		return 0, customer.ErrOnboardingModelMismatch
	}
	if !strings.EqualFold(resState, "ADMITTED") {
		return 0, customer.ErrOnboardingModelNotReady
	}
	// ④ 客户区域与资源区域一致（不一致是数据异常，不拿谁覆盖谁）
	var customerRegion string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT COALESCE(region, '') FROM %s WHERE id = $1`, s.table("customer_profile")), customerID).Scan(&customerRegion); err != nil {
		return 0, mapOnboardingError(err)
	}
	// 空值单独报：客户没填注册地区时，说"不一致"会让人去查资源，方向全错
	// （2026-12-21 实测：运营看到"区域不一致"，其实只是客户没填地区）。
	if customerRegion == "" {
		return 0, customer.ErrCustomerRegionMissing
	}
	if resRegion == "" {
		return 0, customer.ErrOnboardingResourceRegionMissing
	}
	if !strings.EqualFold(customerRegion, resRegion) {
		return 0, customer.ErrOnboardingRegionMismatch
	}
	// ⑤ 该客户该模型不能已有生效绑定
	var active int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT count(*) FROM %s WHERE customer_profile_id = $1 AND standard_model_id = $2 AND archived = FALSE AND state = 'ACTIVE'`,
		s.table("customer_resource_link")), customerID, modelID).Scan(&active); err != nil {
		return 0, mapOnboardingError(err)
	}
	if active > 0 {
		return 0, customer.ErrOnboardingModelActive
	}

	// 写绑定：走同一套 createLinkWith（与完成节点一致的状态/字段口径）。
	note := in.Note
	if note == "" {
		note = "确认开通（单模型办理登记）"
	}
	var quoteRef *int64
	if flowQuoteID.Valid && flowQuoteID.Int64 > 0 {
		q := flowQuoteID.Int64
		quoteRef = &q
	}
	link, err := s.links.createLinkWith(ctx, tx, customer.CreateLinkRecord{
		CustomerProfileID: customerID,
		StandardModelID:   modelID,
		ResourceID:        resourceID,
		QuoteID:           quoteRef,
		State:             customer.LinkStateActive,
		ActivationNote:    note,
		ActivatedAt:       &at,
		CreatedBy:         in.OperatorID,
		RequestID:         in.RequestID,
	})
	if err != nil {
		return 0, err
	}

	// 改明细状态：**按明细主键**，RowsAffected 必须恰好 1。
	// 只写 link 不改这里的话，列表仍会把这行当"待开通"，与事实矛盾。
	res, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'OPENED' WHERE id = $1 AND status = 'PENDING'`,
		s.table("customer_onboarding_model")), in.OnboardingModelID)
	if err != nil {
		return 0, mapOnboardingError(err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		// 0 = 被并发改过；>1 理论上不可能（主键更新）。两者都回滚，不猜。
		return 0, customer.ErrOnboardingModelAlreadyOpened
	}

	// 需求 11：首次真正开通 = 商机转合作（与 CompleteConfig 的 opened>0 那条同口径）。
	// 08 的按明细确认开通是新增路径，之前漏了这句 → 周宁开通后合作阶段仍显示「潜在」。
	// 只 FALSE → TRUE，没有任何路径改回 false（停用不回退）。
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET established = TRUE, updated_at = $2 WHERE id = $1 AND established = FALSE`,
		s.table("customer_profile")), customerID, at); err != nil {
		return 0, mapOnboardingError(err)
	}

	if err := s.auditFlow(ctx, tx, flowID, in.OperatorID, "CONFIRM_MODEL",
		map[string]any{"onboarding_model_id": in.OnboardingModelID, "status": modelStatus},
		map[string]any{"onboarding_model_id": in.OnboardingModelID, "status": "OPENED", "link_id": link.ID},
		note, in.RequestID); err != nil {
		return 0, mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, mapOnboardingError(err)
	}
	return link.ID, nil
}

// CancelOnboardingModelDetail 按明细取消（需求 08 §4.3）。
//
// 与旧 CancelFlowModel 的两点不同：
//  1. 定位按 **明细 id**（旧接口按 (flow, model)，多资源会误伤同行）；
//  2. 收口判据是 PENDING+OPENED 都为 0（旧接口只看 PENDING，
//     会把"还有已开通模型"的流程整条置 CANCELED）。
func (s *CustomerOnboardingStore) CancelOnboardingModelDetail(ctx context.Context, in customer.CancelModelDetailRecord) error {
	if in.OnboardingModelID <= 0 || in.OperatorID <= 0 {
		return customer.ErrOnboardingModelNotFound
	}
	if !in.ProductionConfirmed {
		return customer.ErrOnboardingProductionNotConfirmed
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapOnboardingError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var flowID, modelID int64
	var modelStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT flow_id, standard_model_id, status FROM %s WHERE id = $1 FOR UPDATE`,
		s.table("customer_onboarding_model")), in.OnboardingModelID).Scan(&flowID, &modelID, &modelStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return customer.ErrOnboardingModelNotFound
		}
		return mapOnboardingError(err)
	}
	var flowStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT status FROM %s WHERE id = $1 AND kind = 'CUSTOMER' FOR UPDATE`,
		s.table("onboarding_flow")), flowID).Scan(&flowStatus); err != nil {
		return mapOnboardingError(err)
	}
	if flowStatus != customer.OnboardingFlowProcessing {
		return customer.ErrOnboardingConfigDone
	}
	switch modelStatus {
	case customer.OnboardingModelCanceled:
		return nil // 幂等：已取消的直接返回成功，不报错
	case customer.OnboardingModelOpened:
		return customer.ErrOnboardingModelAlreadyOpened
	}
	res, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', cancel_reason = $2 WHERE id = $1 AND status = 'PENDING'`,
		s.table("customer_onboarding_model")), in.OnboardingModelID, in.Reason)
	if err != nil {
		return mapOnboardingError(err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return customer.ErrOnboardingModelNotCancelable
	}

	// 全收口：PENDING 与 OPENED 都为 0 才把节点/流程置 CANCELED。
	// 只查 PENDING 会在"还有已开通模型"时也把流程取消，状态就错乱了。
	var remaining int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT count(*) FROM %s WHERE flow_id = $1 AND status IN ('PENDING','OPENED')`,
		s.table("customer_onboarding_model")), flowID).Scan(&remaining); err != nil {
		return mapOnboardingError(err)
	}
	after := map[string]any{
		"onboarding_model_id": in.OnboardingModelID, "standard_model_id": modelID,
		"status": "CANCELED", "cancel_reason": in.Reason,
		"production_confirmed": in.ProductionConfirmed,
	}
	if remaining == 0 {
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', completed_at = $2, note = $3
 WHERE flow_id = $1 AND node_key = 'CONFIG' AND enabled AND status <> 'COMPLETED'`,
			s.table("onboarding_node")), flowID, now, in.Reason); err != nil {
			return mapOnboardingError(err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s SET status = 'CANCELED', current_node = NULL, updated_at = $2 WHERE id = $1`,
			s.table("onboarding_flow")), flowID, now); err != nil {
			return mapOnboardingError(err)
		}
		after["flow_status"] = "CANCELED"
	}
	if err := s.auditFlow(ctx, tx, flowID, in.OperatorID, "CANCEL_MODEL",
		map[string]any{"onboarding_model_id": in.OnboardingModelID, "status": modelStatus},
		after, in.Reason, in.RequestID); err != nil {
		return mapOnboardingError(err)
	}
	if err := tx.Commit(); err != nil {
		return mapOnboardingError(err)
	}
	return nil
}
