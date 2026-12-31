package repo

import (
	"context"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"model_bss/internal/domain/workbench"
	"model_bss/internal/infra/db"
)

// WorkbenchInboxRepo 工作台统一收件箱仓储（读 v_work_item 视图）。
type WorkbenchInboxRepo struct {
	base *gorm.DB
}

// NewWorkbenchInboxRepo 构造。
func NewWorkbenchInboxRepo(base *gorm.DB) *WorkbenchInboxRepo {
	return &WorkbenchInboxRepo{base: base}
}

func (r *WorkbenchInboxRepo) txOf(ctx context.Context) *gorm.DB {
	if tx := db.FromContext(ctx); tx != nil {
		return tx
	}
	return r.base
}

type inboxRow struct {
	BizType        string    `gorm:"column:biz_type"`
	BizID          int64     `gorm:"column:biz_id"`
	ItemType       string    `gorm:"column:item_type"`
	State          string    `gorm:"column:state"`
	Title          string    `gorm:"column:title"`
	BizObject      *string   `gorm:"column:biz_object"`
	Region         *string   `gorm:"column:region"`
	Priority       *string   `gorm:"column:priority"`
	OccurredAt     time.Time `gorm:"column:occurred_at"`
	TransferNodeID int64
	PlanID         int64   `gorm:"column:plan_id"`
	AssigneeID     int64   `gorm:"column:assignee_id"`
	AssigneeName   *string `gorm:"column:assignee_name"`
	// AssigneeRole 是「责任角色」：审批类待办在产品口径里责任是角色（超级管理员），
	// 落库的人只是「当前有审批权的某个人」。NULL = 没有角色，按人名显示。
	AssigneeRole *string `gorm:"column:assignee_role"`
	// CustomerProfileID 只对开通申请（CUSTOMER_QUOTE_APPROVAL）有值，用于拼跳转。
	CustomerFlowID    int64  `gorm:"column:customer_flow_id"`
	CustomerProfileID *int64 `gorm:"column:customer_profile_id"`
}

// workbenchInboxSource keeps the shared view as the source of non-plan items,
// while projecting plans from their native table. v_work_item exposes a
// resource_id as biz_id for PLAN rows and does not expose plan.id; correlating
// back by created_at can map multiple plans created in one transaction to the
// same plan. This projection carries the stable ID without changing the shared
// migration/view contract.
// workbenchInboxSource 是收件箱的取数投影。
//
// 外层补客户审批跳转所需的客户 ID，以及未完成执行事项对应的办理节点 ID。
var workbenchInboxSource = `(
SELECT w.*,
       CASE WHEN w.biz_type = 'CUSTOMER_QUOTE_APPROVAL'
            THEN (SELECT q.customer_id
                    FROM customer_quote_approval a
                    JOIN customer_quote q ON q.id = a.customer_quote_id
                   WHERE a.id = w.biz_id)
            ELSE NULL END::bigint AS customer_profile_id,
       CASE WHEN w.state='TODO' AND w.biz_type='SUBMISSION_CONTRACT' THEN w.biz_id
            WHEN w.state='TODO' AND w.biz_type='SUBMISSION_HANDLING' AND EXISTS (
                SELECT 1 FROM operation_log approval JOIN submission_row_with_config r ON r.submission_id=approval.entity_id
                WHERE approval.entity_type='submission' AND approval.action='APPROVE'
                  AND approval."after"->>'contract'='supply.handling_approval'
                  AND approval."after"->>'node_id'=w.biz_id::text
                  AND (approval."after"->'rows') @> jsonb_build_array(jsonb_build_object('id',r.id::text))
                  AND ` + supplierRemainingRowSQL + `
            ) THEN w.biz_id
            WHEN w.state='TODO' AND w.biz_type IN ('CUSTOMER_MODELS','CUSTOMER_CONTRACT') THEN (
                SELECT node_id FROM (
                   SELECT (` + customerTransferNodeSQL + `) AS node_id
                   FROM (SELECT w.biz_id,w.biz_type,w.assignee_id,w.customer_flow_id AS flow_id) t
                ) candidate
            )
       END AS transfer_node_id
FROM (
SELECT assignee_id, item_type, state, biz_type, biz_id, title, biz_object, region, priority, occurred_at,
       NULL::bigint AS plan_id,
       -- 其他类型「能取到就取」：TODO_TASK 行回查 todo_task.assignee_role，取不到保持 NULL。
       CASE WHEN biz_type = 'TODO_TASK'
            THEN (SELECT t.assignee_role FROM todo_task t WHERE t.id = v_work_item.biz_id)
            ELSE NULL END::varchar(32) AS assignee_role, NULL::bigint AS customer_flow_id
FROM v_work_item
WHERE biz_type <> 'PLAN'
  -- 2026-11-18：只排除 CONTRACT（商务在档案页办），CONFIG（技术接入）必须留在收件箱，
  -- 否则审批一过、技术办理人的待办就凭空消失。
  AND NOT (biz_type='ONBOARDING_NODE' AND title IN ('CONTRACT') AND EXISTS(SELECT 1 FROM operation_log l WHERE l.entity_type='submission' AND l.action='APPROVE' AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=v_work_item.biz_id::text))
  -- 上下架的 CONFIG 节点由下面的申报办理分支展示，避免再展示一条「供应资源接入」。
  AND NOT (biz_type='ONBOARDING_NODE' AND title='CONFIG' AND EXISTS (
      SELECT 1 FROM operation_log l WHERE l.entity_type='submission' AND l.action='APPROVE'
        AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=v_work_item.biz_id::text
        AND l."after"->>'kind' IN ('OFFLINE','ONLINE')))
  -- 客户开通流程的节点不进收件箱（2026-11-08 走查结论）。
  --
  -- 客户侧要办的就两件事，已经由「报价审批通过即派单」写进 todo_task：
  -- 技术拿 CUSTOMER_MODELS（显示「客户模型开通」）、商务拿 CUSTOMER_CONTRACT（显示「合同与授信」）。
  -- 而审批同时会建客户开通流程并给 CONTRACT / CONFIG 节点指派办理人，节点因此也会在
  -- v_work_item 里各出一行——同一个人、同一个客户就是 4 条待办（两条「客户模型开通」、
  -- 「合同与授信」和它的节点显示名「客户商务办理」各一条）。
  --
  -- 为什么只排除 CUSTOMER：供应商侧的 CONFIG / CONTRACT 有自己的专门分支（带申报单号），
  -- 且上面那条 NOT 条件只排除带审批留痕的节点；供应商其他节点（PREP 等）仍要留在收件箱。
  --
  -- 为什么不动 onboarding_node 数据：节点是流程状态的载体，todo_task 的 state 还要靠
  -- 「对应节点 COMPLETED」算成 DONE，客户详情「接入模型」页也读它。这里只改**显示口径**。
  AND NOT (biz_type = 'ONBOARDING_NODE'
           AND EXISTS (
               SELECT 1 FROM onboarding_flow cf
                WHERE cf.id = v_work_item.biz_id AND cf.kind = 'CUSTOMER'
           ))
  AND NOT EXISTS (
      SELECT 1
      FROM todo_task t
      JOIN quote_sheet qs ON qs.id = t.biz_id
      WHERE t.id = v_work_item.biz_id
        AND t.biz_type = 'QUOTE'
        AND qs.status = 'APPROVING'
  )
  -- 客户报价审批通过后派发的两类待办走下面专门的分支（要带客户名/区域与可跳转的 deeplink），
  -- 这里排除掉，避免同一条待办在收件箱里出现两次。
  AND NOT (biz_type = 'TODO_TASK' AND biz_id IN (
      SELECT t.id FROM todo_task t WHERE t.biz_type IN ('CUSTOMER_MODELS', 'CUSTOMER_CONTRACT')
  ))
UNION ALL
-- 客户报价审批派发的办理待办（000063）：审批通过即派人，技术拿「客户模型开通」、商务拿「合同与授信」。
-- state 不落表而是算出来的：对应节点完成后自动变 DONE，不用写回路径再同步一遍状态。
SELECT t.assignee_id,
       'TODO'::varchar(8) AS item_type,
       CASE
         WHEN t.status <> 'OPEN' THEN 'DONE'
         -- 新待办（2026-11-20）：只看自己那条流程。每个报价一条流程，
         -- A 单办完不会把 B 单的待办刷成 DONE。
         WHEN t.flow_id IS NOT NULL THEN
           CASE
             WHEN EXISTS (
               SELECT 1 FROM onboarding_flow f
                WHERE f.id = t.flow_id AND f.status IN ('COMPLETED','CANCELED')
             ) THEN 'DONE'
             WHEN EXISTS (
               SELECT 1 FROM onboarding_node n
                WHERE n.flow_id = t.flow_id
                  AND n.node_key = CASE WHEN t.biz_type = 'CUSTOMER_CONTRACT' THEN 'CONTRACT' ELSE 'CONFIG' END
                  AND n.status = 'COMPLETED'
                  AND n.completed_at >= t.created_at
             ) THEN 'DONE'
             ELSE 'TODO'
           END
         -- 历史待办（flow_id 为空）：保持原口径「按客户判」，否则老数据会永远挂在待办里。
         WHEN EXISTS (
           SELECT 1 FROM onboarding_flow f
            WHERE f.kind = 'CUSTOMER' AND f.owner_id = t.biz_id AND f.status = 'COMPLETED'
         ) THEN 'DONE'
         WHEN EXISTS (
           SELECT 1 FROM onboarding_node n
             JOIN onboarding_flow f ON f.id = n.flow_id
            WHERE f.kind = 'CUSTOMER' AND f.owner_id = t.biz_id
              AND n.node_key = CASE WHEN t.biz_type = 'CUSTOMER_CONTRACT' THEN 'CONTRACT' ELSE 'CONFIG' END
              AND n.status = 'COMPLETED'
              AND n.completed_at >= t.created_at
         ) THEN 'DONE'
         ELSE 'TODO'
       END::varchar(16) AS state,
       t.biz_type::varchar(32) AS biz_type,
       t.biz_id,
       t.title::varchar(256) AS title,
       COALESCE(ls.legal_name, '')::varchar AS biz_object,
       cp.region AS region,
       t.priority::varchar(8) AS priority,
       t.created_at AS occurred_at,
       NULL::bigint AS plan_id,
       t.assignee_role::varchar(32) AS assignee_role, t.flow_id AS customer_flow_id
FROM todo_task t
JOIN customer_profile cp ON cp.id = t.biz_id
LEFT JOIN legal_subject ls ON ls.id = cp.subject_id
WHERE t.biz_type IN ('CUSTOMER_MODELS', 'CUSTOMER_CONTRACT')
UNION ALL
-- 客户报价审批（000057/000063）：只有「超管」的工作台出现「报价审批」待办。
-- 口径不是权限点 M9:A（销售也持着它），而是 internal_staff.can_approve_customer_quote
-- （迁移 000066，按平台管理员/领导回填）——谁能审是配置出来的，不是角色顺带给的。
-- 再**排除提交人本人**：后端 Decide 会拦自审，派给他只会让他点进去挨一句错。
-- 已处理的只回到处理人自己的「已办」，不把全平台的审批历史摊给每个审批人。
SELECT DISTINCT
       st.id AS assignee_id,
       'TODO'::varchar(8) AS item_type,
       CASE WHEN a.status = 'PENDING' THEN 'TODO' ELSE 'DONE' END::varchar(16) AS state,
       'CUSTOMER_QUOTE_APPROVAL'::varchar(32) AS biz_type,
       a.id AS biz_id,
       '客户模型开通申请'::varchar(256) AS title,
       (COALESCE(ls.legal_name, '') || ' · ' || a.model_count::text || ' 个模型')::varchar AS biz_object,
       cp.region AS region,
       'MID'::varchar(8) AS priority,
       CASE WHEN a.status = 'PENDING' THEN a.submitted_at
            ELSE COALESCE(a.decided_at, a.submitted_at) END AS occurred_at,
       NULL::bigint AS plan_id,
       -- 审批类：责任是**角色**，不是具体人（产品 §4.4）。落库的 st 只是当前有审批权的人。
       'LEADER'::varchar(32) AS assignee_role, NULL::bigint
  FROM customer_quote_approval a
  JOIN customer_quote q ON q.id = a.customer_quote_id
  JOIN customer_profile cp ON cp.id = q.customer_id
  LEFT JOIN legal_subject ls ON ls.id = cp.subject_id
  -- 审批待办的责任人是「领导」这个岗位，不是某个人（2026-12-11）。
  -- 判据 = 审批能力标记 OR 持有 LEADER/LEADER 角色：
  --   只在账号管理里加了角色、没同步能力标记的新领导也要看得到待办；
  --   标记仍保留（API 的审批权校验用它），两边不再各说各话。
  JOIN internal_staff st ON st.status = 'ACTIVE' AND (st.can_approve_customer_quote = true OR EXISTS (
           SELECT 1 FROM role_grant g JOIN role r ON r.id = g.role_id
            WHERE g.staff_id = st.id AND (g.expires_at IS NULL OR g.expires_at > now())
              AND r.code = 'LEADER'))
 WHERE (a.status = 'PENDING' AND st.id <> a.submitted_by)
    OR (a.status <> 'PENDING' AND a.decided_by = st.id)
UNION ALL
SELECT st.id AS assignee_id,
       'TODO'::varchar(8) AS item_type,
       'TODO'::varchar(16) AS state,
       'QUOTE_APPROVAL'::varchar(32) AS biz_type,
       qs.id AS biz_id,
       '供应商报价审批'::varchar(256) AS title,
       ls.legal_name || ' · V' || qs.version_no::text AS biz_object,
       NULL::varchar(16) AS region,
       'MID'::varchar(8) AS priority,
       COALESCE(qs.submitted_at, qs.created_at) AS occurred_at,
       NULL::bigint AS plan_id,
       'LEADER'::varchar(32) AS assignee_role, NULL::bigint
FROM quote_sheet qs
JOIN supplier_profile sp ON sp.id = qs.supplier_id
JOIN legal_subject ls ON ls.id = sp.subject_id
JOIN internal_staff st ON st.status = 'ACTIVE' AND (st.can_approve_supplier = true OR EXISTS (
           SELECT 1 FROM role_grant g JOIN role r ON r.id = g.role_id
            WHERE g.staff_id = st.id AND (g.expires_at IS NULL OR g.expires_at > now())
              AND r.code = 'LEADER'))
WHERE qs.status = 'APPROVING'
UNION ALL
-- 报价审批通过 → 技术办理人：供应与资源接入（补压测、接口配置）。
-- 完成判据：该供应商没有「还没办完的 CONFIG 节点」；连接入流程都没有就等于没活干，直接进已办。
SELECT qs.tech_assignee_id,'TODO'::varchar(8),
       CASE WHEN EXISTS(SELECT 1 FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
                         WHERE f.kind='SUPPLIER' AND f.owner_id=qs.supplier_id AND n.enabled
                           AND n.node_key='CONFIG' AND n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR'))
            THEN 'TODO' ELSE 'DONE' END::varchar(16),
       'QUOTE_TECH'::varchar(32), qs.id,'供应资源接入'::varchar(256),
       ls.legal_name||' · V'||qs.version_no::text,
       NULL::varchar(16),'MID'::varchar(8),COALESCE(qs.approved_at,qs.created_at),
       NULL::bigint,'TECH'::varchar(32), NULL::bigint
  FROM quote_sheet qs
  JOIN supplier_profile sp ON sp.id=qs.supplier_id
  JOIN legal_subject ls ON ls.id=sp.subject_id
 WHERE qs.tech_assignee_id IS NOT NULL AND qs.status IN ('APPROVED_PENDING','EFFECTIVE')
UNION ALL
-- 报价审批通过 → 商务办理人：上传合同与授信（只有首次申报、主体还没合同授信时才会被指派）。
-- 完成判据与 domain/supply.SubjectBusinessCoverageSQL 同口径：已有资料或正在办理即算覆盖。
SELECT qs.business_assignee_id,'TODO'::varchar(8),
       CASE WHEN EXISTS(SELECT 1 FROM contract c WHERE c.subject_type='SUPPLIER' AND c.subject_id=qs.supplier_id
                          AND c.status IN ('PROCESSING','ARCHIVED') AND coalesce(c.file_id,'')<>'')
              OR EXISTS(SELECT 1 FROM credit_line l WHERE l.subject_type='SUPPLIER' AND l.subject_id=qs.supplier_id)
              OR EXISTS(SELECT 1 FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
                         WHERE f.kind='SUPPLIER' AND f.owner_id=qs.supplier_id AND n.enabled
                           AND n.node_key='CONTRACT' AND n.status IN ('IN_PROGRESS','COMPLETED'))
            THEN 'DONE' ELSE 'TODO' END::varchar(16),
       'QUOTE_CONTRACT'::varchar(32), qs.id,'合同与授信办理'::varchar(256),
       ls.legal_name||' · V'||qs.version_no::text,
       NULL::varchar(16),'MID'::varchar(8),COALESCE(qs.approved_at,qs.created_at),
       NULL::bigint,'BUSINESS'::varchar(32), NULL::bigint
  FROM quote_sheet qs
  JOIN supplier_profile sp ON sp.id=qs.supplier_id
  JOIN legal_subject ls ON ls.id=sp.subject_id
 WHERE qs.business_assignee_id IS NOT NULL AND qs.status IN ('APPROVED_PENDING','EFFECTIVE')
UNION ALL
SELECT st.id,'TODO'::varchar(8),CASE WHEN s.status='PENDING_APPROVAL' THEN 'TODO' ELSE 'DONE' END::varchar(16),
 'SUBMISSION_APPROVAL'::varchar(32),s.id,'供应商模型申报审批'::varchar(256),sp.name || ' · ' || s.submission_no,s.region,'MID'::varchar(8),coalesce(s.submitted_at,s.created_at),NULL::bigint,'LEADER'::varchar(32), NULL::bigint
 FROM submission s JOIN supplier sp ON sp.id=s.supplier_id JOIN internal_staff st ON st.status='ACTIVE' AND (st.can_approve_supplier = true OR EXISTS (
           SELECT 1 FROM role_grant g JOIN role r ON r.id = g.role_id
            WHERE g.staff_id = st.id AND (g.expires_at IS NULL OR g.expires_at > now())
              AND r.code = 'LEADER'))
 LEFT JOIN LATERAL(SELECT operator_id FROM operation_log WHERE entity_type='submission' AND entity_id=s.id AND (action='REJECT' OR (action='APPROVE' AND "after"->>'contract'='supply.handling_approval')) ORDER BY id DESC LIMIT 1) decided ON TRUE
 WHERE (s.status='PENDING_APPROVAL'
        -- 上下架针对已准入资源，申报行没有模型新增流程写入的连通性结果。
        AND (s.kind IN ('OFFLINE','ONLINE')
             OR NOT EXISTS (SELECT 1 FROM submission_row_with_config r
                            WHERE r.submission_id = s.id AND COALESCE(r.connectivity_status,'') <> 'PASS')))
    OR (decided.operator_id=st.id AND s.status IN('REJECTED','PROCESSING','COMPLETED'))
UNION ALL
-- 终态同时认 'COMPLETED' 与历史遗留的 'DONE'：000051 在视图层做过同样的兼容，
-- 这里若只认 'COMPLETED'，历史节点办完了仍会挂在待办里（或整行消失、不进已办）。
SELECT n.assignee_id,'TODO'::varchar(8),CASE WHEN n.status IN('COMPLETED','DONE') THEN 'DONE' ELSE 'TODO' END::varchar(16),
 'SUBMISSION_HANDLING'::varchar(32),n.id,
 (CASE s.kind WHEN 'OFFLINE' THEN '供应资源下架' WHEN 'ONLINE' THEN '供应资源上架' ELSE '供应资源接入' END)::varchar(256),
 sp.name || ' · ' || s.submission_no,s.region,'MID'::varchar(8),coalesce(n.completed_at,f.created_at),NULL::bigint,NULL::varchar(32), NULL::bigint
 FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
 JOIN operation_log l ON l.entity_type='submission' AND l.action='APPROVE' AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'node_id'=n.id::text
 JOIN submission s ON s.id=l.entity_id JOIN supplier sp ON sp.id=s.supplier_id
 WHERE n.node_key='CONFIG' AND n.enabled AND n.assignee_id IS NOT NULL AND n.status IN('IN_PROGRESS','COMPLETED','DONE')
UNION ALL
SELECT n.assignee_id,'TODO'::varchar(8),CASE WHEN n.status IN('COMPLETED','DONE') THEN 'DONE' ELSE 'TODO' END::varchar(16),
 'SUBMISSION_CONTRACT'::varchar(32),n.id,'合同与授信办理'::varchar(256),sp.name || ' · ' || s.submission_no,s.region,'MID'::varchar(8),coalesce(n.completed_at,f.created_at),NULL::bigint,NULL::varchar(32), NULL::bigint
 FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
 JOIN operation_log l ON l.entity_type='submission' AND l.action='APPROVE' AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=n.flow_id::text
 JOIN submission s ON s.id=l.entity_id JOIN supplier sp ON sp.id=s.supplier_id
 WHERE n.node_key='CONTRACT' AND n.enabled AND n.assignee_id IS NOT NULL AND n.status IN('IN_PROGRESS','COMPLETED','DONE')
UNION ALL
SELECT CASE WHEN p.kind='PRICE_CHANGE' THEN NULLIF(p."after"->'plan'->>'assignee_id','')::bigint ELSE p.created_by END AS assignee_id,
       'TODO'::varchar(8) AS item_type,
       CASE WHEN p.status IN ('DONE', 'CANCELED') THEN 'DONE' ELSE 'TODO' END::varchar(16) AS state,
       'PLAN'::varchar(32) AS biz_type,
       p.resource_id AS biz_id,
       p.kind AS title,
       COALESCE(sm.name, '') || ' · ' || COALESCE(s.name, '') AS biz_object,
       r.region AS region,
       'MID'::varchar(8) AS priority,
       p.created_at AS occurred_at,
       p.id AS plan_id,
       NULL::varchar(32) AS assignee_role, NULL::bigint
FROM plan p
JOIN resource r ON r.id = p.resource_id
JOIN standard_model sm ON sm.id = r.standard_model_id
JOIN supplier s ON s.id = r.supplier_id
WHERE p.created_by IS NOT NULL
) w
) AS v_work_item`

// ListInbox 查询某人的收件箱（按状态/类型/区域/关键字过滤 + 分页）。
func (r *WorkbenchInboxRepo) ListInbox(ctx context.Context, q workbench.InboxQuery) ([]workbench.InboxItem, int64, error) {
	apply := func(tx *gorm.DB) *gorm.DB {
		tx = tx.Where("assignee_id = ?", q.AssigneeID)
		if q.State != "" {
			tx = tx.Where("state = ?", q.State)
		}
		if q.BizType != "" {
			tx = tx.Where("biz_type = ?", q.BizType)
		}
		if q.Region != "" {
			// 2026-10-21 口径：没有平台属性的待办（region 为空）不参与平台归属，
			// 选国内/海外时也一并显示，避免"筛个选东西全没了"。
			tx = tx.Where("(region = ? OR region IS NULL OR region = '')", q.Region)
		}
		if q.Keyword != "" {
			kw := "%" + q.Keyword + "%"
			tx = tx.Where("(title ILIKE ? OR biz_object ILIKE ?)", kw, kw)
		}
		return tx
	}

	// 责任人姓名来自 internal_staff；视图只带 assignee_id。
	source := func(tx *gorm.DB) *gorm.DB {
		return tx.Table(workbenchInboxSource).Joins("LEFT JOIN internal_staff st ON st.id = v_work_item.assignee_id")
	}

	// 口径（v2 任务 05 §3.3）：**先去重再计数**，total 与可见条数同源。
	//
	// 同一件事可能被视图从两个来源各产一行（流程节点 CONFIG + todo_task「供应资源接入」），
	// 去重规则依赖「业务对象互为前缀」，SQL 里难以等价表达（试过 row_number 分区，
	// 会把标题/对象都不同的行误并成一条——通知类会整批消失）。
	// 所以按人一次性取回，用同一份 Go 规则去重后再分页：单个员工的收件箱是有限集合
	// （待办 + 通知），不做 LIMIT 是可接受的代价，换来 total 与列表严格一致，
	// 不再出现「最后一页空页」。
	var rows []inboxRow
	err := apply(source(r.txOf(ctx))).
		Select("v_work_item.biz_type, v_work_item.biz_id, v_work_item.item_type, v_work_item.state, v_work_item.title, v_work_item.biz_object, v_work_item.region, v_work_item.priority, v_work_item.occurred_at, v_work_item.plan_id, v_work_item.assignee_id, v_work_item.assignee_role, v_work_item.customer_profile_id, v_work_item.customer_flow_id, v_work_item.transfer_node_id, st.name AS assignee_name").
		Order("v_work_item.occurred_at DESC, v_work_item.biz_id DESC, v_work_item.plan_id DESC NULLS LAST").
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	list := make([]workbench.InboxItem, 0, len(rows))
	for _, row := range rows {
		item := workbench.InboxItem{
			BizType:        row.BizType,
			BizID:          row.BizID,
			ItemType:       row.ItemType,
			State:          row.State,
			Title:          row.Title,
			OccurredAt:     row.OccurredAt,
			PlanID:         row.PlanID,
			TransferNodeID: row.TransferNodeID,
			AssigneeID:     row.AssigneeID,
		}
		if row.AssigneeName != nil {
			item.AssigneeName = *row.AssigneeName
		}
		if row.AssigneeRole != nil {
			item.AssigneeRole = *row.AssigneeRole
		}
		if row.BizObject != nil {
			item.BizObject = *row.BizObject
		}
		if row.Region != nil {
			item.Region = *row.Region
		}
		if row.Priority != nil {
			item.Priority = *row.Priority
		}
		item.CustomerFlowID = row.CustomerFlowID
		if row.CustomerProfileID != nil {
			item.CustomerProfileID = *row.CustomerProfileID
		}
		list = append(list, item)
	}
	list = dedupeInbox(list)
	total := int64(len(list))

	start := (q.Page - 1) * q.Size
	if start >= len(list) {
		return []workbench.InboxItem{}, total, nil
	}
	end := start + q.Size
	if end > len(list) {
		end = len(list)
	}
	return list[start:end], total, nil
}

func dedupeInbox(list []workbench.InboxItem) []workbench.InboxItem {
	if len(list) < 2 {
		return list
	}
	out := make([]workbench.InboxItem, 0, len(list))
	for _, item := range list {
		merged := false
		for i := range out {
			// 同一件事的两个来源：标题+状态相同，且业务对象互为前缀
			// （"企业10" 与 "企业10 · S00000056"）。保留更具体的那个。
			if dedupeTitle(out[i]) != dedupeTitle(item) || out[i].State != item.State {
				continue
			}
			if (item.TransferNodeID > 0 && out[i].TransferNodeID > 0 && item.TransferNodeID != out[i].TransferNodeID) ||
				(item.CustomerFlowID > 0 && out[i].CustomerFlowID > 0 && item.CustomerFlowID != out[i].CustomerFlowID) ||
				(item.PlanID > 0 && out[i].PlanID > 0 && item.PlanID != out[i].PlanID) {
				continue
			}
			if strings.HasPrefix(item.BizObject, out[i].BizObject) || strings.HasPrefix(out[i].BizObject, item.BizObject) {
				if (item.TransferNodeID > 0 && out[i].TransferNodeID == 0) ||
					(item.TransferNodeID == out[i].TransferNodeID && len(item.BizObject) > len(out[i].BizObject)) {
					out[i] = item
				}
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, item)
		}
	}
	return out
}

// dedupeTitle 把 ONBOARDING_NODE 的原始节点名翻成展示名，
// 否则 "CONFIG" 与 "供应资源接入" 会被当成两条不同的事（标题在这里还没被 domain 翻译）。
func dedupeTitle(item workbench.InboxItem) string {
	if item.BizType != "ONBOARDING_NODE" {
		return item.Title
	}
	switch item.Title {
	case "CONFIG":
		return "供应资源接入"
	case "CONTRACT":
		return "合同与授信办理"
	}
	return item.Title
}

type personRow struct {
	CustomerHandler bool   `gorm:"column:customer_handler"`
	ID              int64  `gorm:"column:id"`
	Name            string `gorm:"column:name"`
	Inactive        bool
}

// ListPeople 人员选择器：所有在用内部人员。
func (r *WorkbenchInboxRepo) ListPeople(ctx context.Context) ([]workbench.Person, error) {
	return r.listPeople(ctx, false)
}

func (r *WorkbenchInboxRepo) ListInboxPeople(ctx context.Context) ([]workbench.Person, error) {
	return r.listPeople(ctx, true)
}

func (r *WorkbenchInboxRepo) listPeople(ctx context.Context, includeInactive bool) ([]workbench.Person, error) {
	var rows []personRow
	tx := r.txOf(ctx).Table("internal_staff")
	if includeInactive {
		tx = tx.Where(`status = 'ACTIVE' OR EXISTS (
			SELECT 1 FROM onboarding_node n JOIN onboarding_flow f ON f.id=n.flow_id
			WHERE n.assignee_id=internal_staff.id AND n.enabled AND n.node_key IN ('CONFIG','CONTRACT')
			  AND n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR') AND f.status='PROCESSING')`)
	} else {
		tx = tx.Where("status = 'ACTIVE'")
	}
	err := tx.Select(`id, name, status <> 'ACTIVE' AS inactive, status = 'ACTIVE' AND NOT EXISTS(SELECT 1 FROM role_grant g JOIN role r ON r.id=g.role_id
             WHERE g.staff_id=internal_staff.id AND r.code IN ('LEADER','PLATFORM_ADMIN')
             AND (g.expires_at IS NULL OR g.expires_at>now())) AS customer_handler`).
		Order("name ASC, id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	list := make([]workbench.Person, 0, len(rows))
	for _, row := range rows {
		list = append(list, workbench.Person{ID: row.ID, Name: row.Name, CustomerHandler: row.CustomerHandler, Inactive: row.Inactive})
	}
	return list, nil
}

// flowOwnerRow 是 onboarding_flow 的主体投影（只为拼 deeplink）。
type flowOwnerRow struct {
	ID      int64  `gorm:"column:id"`
	Kind    string `gorm:"column:kind"`
	OwnerID int64  `gorm:"column:owner_id"`
}

// FlowOwners 批量取「流程 → 主体类型 + 主体 id」。
//
// 只被 ONBOARDING_NODE 行用到；一次查询覆盖整页，避免 N+1。
func (r *WorkbenchInboxRepo) FlowOwners(ctx context.Context, flowIDs []int64) (map[int64]workbench.FlowOwner, error) {
	out := make(map[int64]workbench.FlowOwner, len(flowIDs))
	if len(flowIDs) == 0 {
		return out, nil
	}
	var rows []flowOwnerRow
	if err := r.txOf(ctx).Table("onboarding_flow").
		Select("id, kind, owner_id").
		Where("id IN ?", flowIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = workbench.FlowOwner{Kind: row.Kind, OwnerID: row.OwnerID}
	}
	return out, nil
}

type operationRow struct {
	ID           int64     `gorm:"column:id"`
	Action       string    `gorm:"column:action"`
	EntityType   string    `gorm:"column:entity_type"`
	EntityID     int64     `gorm:"column:entity_id"`
	OperatorName *string   `gorm:"column:operator_name"`
	Reason       *string   `gorm:"column:reason"`
	CreatedAt    time.Time `gorm:"column:created_at"`
}

// ListOperations 操作记录（可按操作人/操作类型/对象类型/时间区间/关键词过滤）。
func (r *WorkbenchInboxRepo) ListOperations(ctx context.Context, q workbench.OperationQuery) ([]workbench.OperationItem, int64, error) {
	apply := func(tx *gorm.DB) *gorm.DB {
		tx = tx.Table("operation_log")
		if len(q.OperatorIDs) > 0 {
			tx = tx.Where("operator_id IN ?", q.OperatorIDs)
		}
		if len(q.Actions) > 0 {
			tx = tx.Where("action IN ?", q.Actions)
		}
		if len(q.EntityTypes) > 0 {
			tx = tx.Where("entity_type IN ?", q.EntityTypes)
		}
		if q.EntityID > 0 {
			tx = tx.Where("entity_id = ?", q.EntityID)
		}
		// 右端不含：handler 已把日期选择器的末日 +1 天。
		if q.DateFrom != nil {
			tx = tx.Where("created_at >= ?", *q.DateFrom)
		}
		if q.DateTo != nil {
			tx = tx.Where("created_at < ?", *q.DateTo)
		}
		if q.Keyword != "" {
			kw := "%" + q.Keyword + "%"
			// 原型搜索框是「搜索操作 / 业务对象」：操作码、操作人、说明直接匹配；
			// 业务对象名是跨表拼出来的（供应商 / 模型、供应商 · 申报单号），
			// operation_log 里只有 id，所以按类型用 EXISTS 关联真实业务表匹配。
			// 表很小（演示库几十行），不做额外索引优化。
			cond := `(action ILIKE ? OR operator_name_snapshot ILIKE ? OR reason ILIKE ?
				OR (entity_type = 'resource' AND EXISTS (
					SELECT 1 FROM resource r JOIN supplier s ON s.id = r.supplier_id
					 WHERE r.id = operation_log.entity_id
					   AND (s.name ILIKE ? OR r.supplier_model_name ILIKE ?)))
				OR (entity_type = 'submission' AND EXISTS (
					SELECT 1 FROM submission sb JOIN supplier s ON s.id = sb.supplier_id
					 WHERE sb.id = operation_log.entity_id
					   AND (s.name ILIKE ? OR sb.submission_no ILIKE ?)))
				OR (entity_type = 'supplier_formal_config' AND EXISTS (
					SELECT 1 FROM supplier_formal_config fc JOIN supplier s ON s.id = fc.supplier_id
					 WHERE fc.id = operation_log.entity_id AND s.name ILIKE ?))
				OR (entity_type = 'customer_profile' AND EXISTS (
					SELECT 1 FROM customer_profile cpx JOIN legal_subject ls ON ls.id = cpx.subject_id
					 WHERE cpx.id = operation_log.entity_id AND ls.legal_name ILIKE ?)))`
			args := []any{kw, kw, kw, kw, kw, kw, kw, kw, kw}
			if id, err := strconv.ParseInt(q.Keyword, 10, 64); err == nil && id > 0 {
				// 整个条件必须在一对括号里：否则 OR 会跟外层其它筛选条件平级，把过滤条件废掉。
				cond = "(" + cond + " OR entity_id = ?)"
				args = append(args, id)
			}
			tx = tx.Where(cond, args...)
		}
		return tx
	}

	var total int64
	if err := apply(r.txOf(ctx)).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []operationRow
	err := apply(r.txOf(ctx)).
		Select("id, action, entity_type, entity_id, operator_name_snapshot AS operator_name, reason, created_at").
		Order("created_at DESC, id DESC").
		Offset((q.Page - 1) * q.Size).
		Limit(q.Size).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	list := make([]workbench.OperationItem, 0, len(rows))
	for _, row := range rows {
		item := workbench.OperationItem{
			ID:         row.ID,
			Action:     row.Action,
			EntityType: row.EntityType,
			EntityID:   row.EntityID,
			CreatedAt:  row.CreatedAt,
		}
		if row.OperatorName != nil {
			item.OperatorName = *row.OperatorName
		}
		if row.Reason != nil {
			item.Reason = *row.Reason
		}
		list = append(list, item)
	}
	return list, total, nil
}

// ObjectNames 按实体类型批量取展示名（原型「对象」列：供应商 / 模型）。
// 只覆盖收件箱里真实出现的类型；未识别的类型返回空 map，由前端退回「类型 #id」。
func (r *WorkbenchInboxRepo) ObjectNames(ctx context.Context, entityType string, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var query string
	switch entityType {
	case "resource":
		query = `SELECT r.id AS id, (s.name || ' / ' || COALESCE(r.supplier_model_name, '')) AS name
		           FROM resource r JOIN supplier s ON s.id = r.supplier_id
		          WHERE r.id IN ?`
	case "submission":
		query = `SELECT sb.id AS id, (s.name || ' · ' || COALESCE(sb.submission_no, '')) AS name
		           FROM submission sb JOIN supplier s ON s.id = sb.supplier_id
		          WHERE sb.id IN ?`
	case "supplier_formal_config":
		query = `SELECT fc.id AS id, s.name AS name
		           FROM supplier_formal_config fc JOIN supplier s ON s.id = fc.supplier_id
		          WHERE fc.id IN ?`
	case "onboarding_flow":
		query = `SELECT f.id AS id, COALESCE(s.name, ls.legal_name, '') AS name
		           FROM onboarding_flow f
		           LEFT JOIN supplier s ON f.kind = 'SUPPLIER' AND s.id = f.owner_id
		           LEFT JOIN customer_profile cp ON f.kind = 'CUSTOMER' AND cp.id = f.owner_id
		           LEFT JOIN legal_subject ls ON ls.id = cp.subject_id
		          WHERE f.id IN ?`
	case "onboarding_node":
		query = `SELECT n.id AS id, COALESCE(s.name, ls.legal_name, '') AS name
		           FROM onboarding_node n
		           JOIN onboarding_flow f ON f.id = n.flow_id
		           LEFT JOIN supplier s ON f.kind = 'SUPPLIER' AND s.id = f.owner_id
		           LEFT JOIN customer_profile cp ON f.kind = 'CUSTOMER' AND cp.id = f.owner_id
		           LEFT JOIN legal_subject ls ON ls.id = cp.subject_id
		          WHERE n.id IN ?`
	case "customer_profile":
		query = `SELECT cp.id AS id, ls.legal_name AS name
		           FROM customer_profile cp JOIN legal_subject ls ON ls.id = cp.subject_id
		          WHERE cp.id IN ?`
	default:
		return out, nil
	}
	var rows []struct {
		ID   int64   `gorm:"column:id"`
		Name *string `gorm:"column:name"`
	}
	if err := r.txOf(ctx).Raw(query, ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Name != nil && *row.Name != "" {
			out[row.ID] = *row.Name
		}
	}
	return out, nil
}

// OperationFacets 筛选条可选项：库里真实出现过的 action 与 entity_type。
func (r *WorkbenchInboxRepo) OperationFacets(ctx context.Context) ([]string, []string, error) {
	actions := make([]string, 0, 8)
	if err := r.txOf(ctx).Table("operation_log").Distinct().Order("action").Pluck("action", &actions).Error; err != nil {
		return nil, nil, err
	}
	types := make([]string, 0, 8)
	if err := r.txOf(ctx).Table("operation_log").Distinct().Order("entity_type").Pluck("entity_type", &types).Error; err != nil {
		return nil, nil, err
	}
	return actions, types, nil
}

// MarkNoticeRead 标记公告已读（幂等）；公告不存在返回 false。
func (r *WorkbenchInboxRepo) MarkNoticeRead(ctx context.Context, noticeID, staffID int64) (bool, error) {
	var n int64
	if err := r.txOf(ctx).Table("notice").Where("id = ?", noticeID).Count(&n).Error; err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	err := r.txOf(ctx).Exec(
		"INSERT INTO notice_read (notice_id, staff_id) VALUES (?, ?) ON CONFLICT (notice_id, staff_id) DO NOTHING",
		noticeID, staffID,
	).Error
	return err == nil, err
}
