package api

import (
	"context"
	"database/sql"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplypg"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// CustomerWorkspaceRuntime 提供「客户管理」页合并后需要的三段只读数据：
// 客户列表（含合同/合作/办理的派生列）、客户报价、特价审批记录。
//
// 为什么是独立只读运行时而不是扩写 domain/customer：
// 9a/9b 的正式 Service 只覆盖单客户操作，没有「跨客户 + 派生列」的查询口；
// 这里全部走只读 SQL，不写库、不碰状态机，避免与 C 侧正式链路产生第二套写入口。
//
// 数据口径（缺列一律留空/派生，不编造）：
//   - 国内/海外、结算币种、税率、合同状态：000037 已落库（原型列），直接读
//   - 客户来源：customer_profile 无来源列 → 返回空串，前端显示「—」
//   - 合作阶段：存在任意报价 → 已有；否则 潜在
//   - 服务状态：有 EFFECTIVE 报价 **或** 存在未归档且 ACTIVE 的客户资源绑定 → 服务中；
//     仅有未完成报价 → 接入中；否则 潜在客户（A1：2026-11-03 加绑定口径，见 ListCustomers 注释）
//   - 办理状态：存在 DRAFT/PENDING/APPROVED 报价 → 有未完成事项；否则 无未完成事项
type CustomerWorkspaceRuntime struct{ raw *sql.DB }

func NewCustomerWorkspaceRuntime(raw *sql.DB) *CustomerWorkspaceRuntime {
	return &CustomerWorkspaceRuntime{raw: raw}
}

// CustomerWorkspaceRow 客户列表行。
type CustomerWorkspaceRow struct {
	workspaceCredits
	RegistrationCountry string `json:"registration_country"`
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	InternalRemark      string `json:"internal_remark"`
	LevelCode           string `json:"level_code"`
	Source              string `json:"source"`
	OwnerName           string `json:"owner_name"`
	OwnerSalesOperator  int64  `json:"owner_sales_operator_id"`
	Region              string `json:"region"`
	// SubjectAttribute 商务主体属性；历史 NULL 时回退到 region（都空才是空串 → 前端「待核对」）。
	SubjectAttribute   string `json:"subject_attribute"`
	SettlementCurrency string `json:"settlement_currency"`
	// SettleCurrency 是 settlement_currency 的同值别名（v2 契约名），不新增库列。
	SettleCurrency   string `json:"settle_currency"`
	TaxRate          string `json:"tax_rate"`
	ContractStatus   string `json:"contract_status"`
	ServiceStatus    string `json:"service_status"`
	CooperationStage string `json:"cooperation_stage"`
	HandlingStatus   string `json:"handling_status"`
	Status           string `json:"status"`
	// Established 是否已转合作（需求 11）：true=已合作、false=商机。
	// 合作阶段现在**读这个字段**，不再由"有报价/有绑定"推算。
	Established   bool   `json:"established"`
	CreditLimit   string `json:"credit_limit"`
	CreditUsed    string `json:"credit_used"`
	ActiveQuotes  int    `json:"active_quotes"`
	PendingQuotes int    `json:"pending_quotes"`
	// OpenedModelCount 已开通模型数：按 standard_model_id 去重，只算当前生效（ACTIVE）的绑定。
	// 与原型一致（proto-app.js 的「已开通模型数」= 未归档且 state='已开通' 的模型去重计数）；
	// 禁用/禁用待确认/恢复待确认/来源待处理/停供**都不计入**——「已开通」表示"现在能用"，
	// 不是"曾经有过关系"。这些状态在客户详情「接入模型」Tab 里仍然可见，只是不进这个计数。
	OpenedModelCount int64 `json:"opened_model_count"`
	// 0.4.5 PRD 3.10：当前有效开通记录（archived=FALSE AND state='ACTIVE'）涉及的实际生产平台去重列表，
	// 以及是否存在缺平台（actual_platform IS NULL）的有效记录。
	OpenedPlatforms       []string `json:"opened_platforms"`
	HasUnrecordedPlatform bool     `json:"has_unrecorded_platform"`
}

// CustomerQuoteRow 客户报价行。
type CustomerQuoteRow struct {
	CreatedByName    string `json:"created_by_name"`
	ID               int64  `json:"id"`
	CustomerID       int64  `json:"customer_id"`
	CustomerName     string `json:"customer_name"`
	VersionNo        int    `json:"version_no"`
	QuoteType        string `json:"quote_type"`
	Status           string `json:"status"`
	PriceBookVersion int    `json:"price_book_version"`
	ValidUntil       string `json:"valid_until"`
	OwnerName        string `json:"owner_name"`
	ItemCount        int    `json:"item_count"`
	// OurCompany 我方签约主体：报价记录里回填「继续编辑」时要用它，不能丢。
	OurCompany string `json:"our_company"`
	// ExportedAt 最后导出时间（原型：导出即定稿）。空串 = 还没导出过，
	// 客户「接入模型」的可开通候选只认导出的单。
	ExportedAt string `json:"exported_at"`
	// QuoteNo 对外报价单号（需求 07）：正式导出时分配，草稿为空。
	QuoteNo string `json:"quote_no"`
	// ExportedByName 导出人姓名（需求 07 的列表要显示"谁出的单"）。
	ExportedByName string `json:"exported_by_name"`
	CreatedAt      string `json:"created_at"`
}

// CustomerApprovalRow 特价审批记录行。
type CustomerApprovalRow struct {
	ID           int64  `json:"id"`
	QuoteID      int64  `json:"quote_id"`
	CustomerName string `json:"customer_name"`
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	CreatedBy    string `json:"created_by"`
	CreatedAt    string `json:"created_at"`
}

func timeText(v sql.NullTime) string {
	if !v.Valid {
		return ""
	}
	return v.Time.UTC().Format("2006-01-02T15:04:05Z")
}

// ListCustomers 客户列表 + 派生列。
func (rt *CustomerWorkspaceRuntime) ListCustomers(ctx context.Context, op *middleware.Operator, keyword string, page, size int) ([]CustomerWorkspaceRow, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 20
	}
	where := []string{"1=1"}
	args := []any{}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		args = append(args, "%"+keyword+"%")
		n := strconv.Itoa(len(args))
		where = append(where, "(ls.legal_name ILIKE $"+n+" OR COALESCE(cp.internal_remark, '') ILIKE $"+n+")")
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := rt.raw.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM customer_profile cp JOIN legal_subject ls ON ls.id = cp.subject_id WHERE `+cond,
		args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []CustomerWorkspaceRow{}, 0, nil
	}

	args = append(args, size, (page-1)*size)
	rows, err := rt.raw.QueryContext(ctx, `
		SELECT cp.id, ls.legal_name, COALESCE(cp.internal_remark, ''), cp.level_code, COALESCE(st.name, ''), COALESCE(cp.owner_sales_operator_id, 0), cp.status,
		       cp.credit_limit::text, cp.credit_used::text,
		       -- region 可为 NULL（需求 11：商机可以没有注册地区），扫描目标是 string，
		       -- 不 COALESCE 会直接 scan error 把整个列表打成 500。
		       COALESCE(cp.region, ''), COALESCE(cp.registration_country, ''),COALESCE(cp.tax_rate::text,''),
		       -- 在办优先。没有商务节点时，档案中有编号的现行合同也计入已归档。
		       CASE WHEN cf.contract_state IS NOT NULL THEN cf.contract_state
		            WHEN EXISTS (SELECT 1 FROM contract c WHERE c.subject_type='CUSTOMER'
		               AND c.subject_id=cp.id AND c.status<>'ARCHIVED' AND btrim(c.document_no)<>''
		               AND NOT EXISTS (SELECT 1 FROM contract newer WHERE newer.subject_type=c.subject_type
		                 AND newer.subject_id=c.subject_id AND newer.contract_key IS NOT DISTINCT FROM c.contract_key
		                 AND newer.version>c.version)) THEN '已归档'
		            ELSE '暂无' END,
		       COALESCE(q.active_cnt, 0), COALESCE(q.pending_cnt, 0),
		       -- 已开通模型数：与原型一致；禁用/待处理/停供不计入（只算 archived=FALSE AND state='ACTIVE'）。
		       -- 用 count(DISTINCT standard_model_id) 而不是数绑定行：与原型 new Set(...).size 同语义。
		       -- 说明：当前的 state='ACTIVE' 过滤 + 部分唯一索引 uk_crl_customer_model 已保证
		       -- 「同客户同模型最多一条 ACTIVE」，所以 DISTINCT 目前是防御性写法（实测去掉它结果不变）；
		       -- 保留它是为了让口径与原型逐字对应，且万一将来放宽索引/加状态时不会静默变错。
		       (SELECT count(DISTINCT l.standard_model_id)
		          FROM customer_resource_link l
		         WHERE l.customer_profile_id = cp.id
		           AND l.archived = FALSE
		           AND l.state = 'ACTIVE'),
		       -- 需求 11：合作阶段的事实来源（顺序必须与 Scan 一致，放在已开通模型数之后）。
		       cp.established,
		       -- 0.4.5 办理状态：只看真实在办事项（待审批申请或进行中的开通流程），不把历史草稿报价算作未完成事项。
		       (EXISTS (SELECT 1 FROM onboarding_flow f WHERE f.kind = 'CUSTOMER' AND f.owner_id = cp.id AND f.status = 'PROCESSING')
		        OR EXISTS (SELECT 1 FROM customer_quote_approval a JOIN customer_quote cq ON cq.id = a.customer_quote_id WHERE cq.customer_id = cp.id AND a.status = 'PENDING')) AS has_pending_tasks
		  FROM customer_profile cp
		  JOIN legal_subject ls ON ls.id = cp.subject_id
		  LEFT JOIN internal_staff st ON st.id = cp.owner_sales_operator_id
		  LEFT JOIN (
		        SELECT customer_id,
		               COUNT(*) FILTER (WHERE status = 'EFFECTIVE') AS active_cnt,
		               COUNT(*) FILTER (WHERE status IN ('DRAFT','PENDING','APPROVED')) AS pending_cnt
		          FROM customer_quote
		         GROUP BY customer_id
		       ) q ON q.customer_id = cp.id
		  -- 一次聚合出全部客户的合同状态，避免逐行子查询。
		  -- 「办理中」压过「已归档」：还有在办节点却显示已归档，会让人以为这单结束了。
		  LEFT JOIN (
		        SELECT f.owner_id,
		               CASE
		                 WHEN count(*) FILTER (WHERE f.status='PROCESSING' AND n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR')) > 0 THEN '办理中'
		                 WHEN count(*) FILTER (WHERE n.status = 'COMPLETED') > 0 THEN '已归档'
		                 ELSE NULL
		               END AS contract_state
		          FROM onboarding_flow f
		          JOIN onboarding_node n ON n.flow_id = f.id AND n.node_key = 'CONTRACT' AND n.enabled
		         WHERE f.kind = 'CUSTOMER'
		         GROUP BY f.owner_id
		       ) cf ON cf.owner_id = cp.id
		 WHERE `+cond+`
		 ORDER BY cp.created_at DESC, cp.id DESC
		 LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]CustomerWorkspaceRow, 0, size)
	for rows.Next() {
		var row CustomerWorkspaceRow
		var hasPendingTasks bool
		if err := rows.Scan(&row.ID, &row.Name, &row.InternalRemark, &row.LevelCode, &row.OwnerName, &row.OwnerSalesOperator,
			&row.Status, &row.CreditLimit, &row.CreditUsed,
			&row.Region, &row.RegistrationCountry, &row.TaxRate, &row.ContractStatus,
			&row.ActiveQuotes, &row.PendingQuotes, &row.OpenedModelCount, &row.Established, &hasPendingTasks); err != nil {
			return nil, 0, err
		}
		// 币种别名 + 主体属性展示回退（只影响展示，不改库）。
		row.RegistrationCountry = supply.NormalizeRegistrationCountry(row.RegistrationCountry)
		attribute, currency, rate := registrationDefaults(row.RegistrationCountry)
		row.SubjectAttribute, row.SettleCurrency, row.SettlementCurrency = attribute, currency, currency
		if row.TaxRate == "" {
			row.TaxRate = registrationTaxText(rate)
		}
		row.Source = ""
		// 需求 11（本需求核心）：**合作阶段看 established 这个事实，不再看报价**。
		//
		// 老口径是「有生效报价 或 有开通绑定 → 合作；有未完成报价 → 也合作」，
		// 结果"只是在报价、还没开通"的客户也显示合作——阶段成了推测。
		// 现在：首次正式开通时把 established 置真（customer_onboarding_store.CompleteConfig），
		// 停用不回退（没有任何路径把它改回 false），列表只读它。
		//
		// 服务状态（ServiceStatus）**保持原逻辑**，两个维度解耦：
		//   合作阶段 = 是否曾经正式开通（事实）
		//   服务状态 = 现在在服务/接入中/还没开始（当下状态）
		// 「合作 + 服务中」「合作 + 潜在客户（全部停用）」「商机 + 接入中（在报价没开通）」
		// 都是合法组合，不要为了"看起来一致"再把两个 case 合回一个。
		if row.Established {
			row.CooperationStage = "合作"
		} else {
			row.CooperationStage = "商机"
		}
		row.OpenedPlatforms = []string{}
		switch {
		case row.ActiveQuotes > 0 || row.OpenedModelCount > 0:
			row.ServiceStatus = "服务中"
		case row.PendingQuotes > 0:
			row.ServiceStatus = "接入中"
		default:
			row.ServiceStatus = "潜在客户"
		}
		if hasPendingTasks {
			row.HandlingStatus = "有未完成事项"
		} else {
			row.HandlingStatus = "无未完成事项"
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	ids := make([]int64, 0, len(list))
	byID := make(map[int64]*CustomerWorkspaceRow, len(list))
	for i := range list {
		ids = append(ids, list[i].ID)
		byID[list[i].ID] = &list[i]
	}
	if len(ids) > 0 {
		pRows, pErr := rt.raw.QueryContext(ctx, `
			SELECT customer_profile_id, COALESCE(actual_platform, '') AS plat
			  FROM public.customer_resource_link
			 WHERE customer_profile_id = ANY($1::bigint[])
			   AND archived = FALSE
			   AND state = 'ACTIVE'
			 GROUP BY customer_profile_id, COALESCE(actual_platform, '')
			 ORDER BY customer_profile_id,
			   CASE COALESCE(actual_platform, '')
			     WHEN 'TOKENHUB_CN' THEN 1
			     WHEN 'TOKENHUB_OVERSEAS' THEN 2
			     WHEN 'TOKENMALL' THEN 3
			     WHEN 'SUPERTOKEN' THEN 4
			     ELSE 9
			   END`, ids)
		if pErr != nil {
			return nil, 0, pErr
		}
		for pRows.Next() {
			var cid int64
			var plat string
			if scanErr := pRows.Scan(&cid, &plat); scanErr != nil {
				_ = pRows.Close()
				return nil, 0, scanErr
			}
			target := byID[cid]
			if target == nil {
				continue
			}
			if plat == "" {
				target.HasUnrecordedPlatform = true
			} else {
				target.OpenedPlatforms = append(target.OpenedPlatforms, plat)
			}
		}
		if err := pRows.Err(); err != nil {
			_ = pRows.Close()
			return nil, 0, err
		}
		_ = pRows.Close()
	}
	summaries, err := supplypg.ListF12CreditSummaries(ctx, rt.raw, "CUSTOMER", ids)
	if err != nil {
		return nil, 0, err
	}
	for i := range list {
		list[i].workspaceCredits = workspaceCreditsFrom(summaries[list[i].ID])
	}
	return list, total, nil
}

// ListQuotes 客户报价列表（可按客户/状态过滤）。
func (rt *CustomerWorkspaceRuntime) ListQuotes(ctx context.Context, op *middleware.Operator, customerID int64, status, keyword string, page, size int) ([]CustomerQuoteRow, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 20
	}
	where := []string{"1=1"}
	args := []any{}
	if customerID > 0 {
		args = append(args, customerID)
		where = append(where, "cq.customer_id = $"+strconv.Itoa(len(args)))
	}
	where = append(where, "(cq.status <> 'DRAFT' OR cq.snapshot->>'exported_as' IS NULL)")
	if status = strings.TrimSpace(status); status != "" {
		args = append(args, status)
		where = append(where, "cq.status = $"+strconv.Itoa(len(args)))
	}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		args = append(args, "%"+keyword+"%")
		n := strconv.Itoa(len(args))
		where = append(where, "(ls.legal_name ILIKE $"+n+" OR COALESCE(cp.internal_remark, '') ILIKE $"+n+")")
	}
	cond := strings.Join(where, " AND ")
	from := ` FROM customer_quote cq
		  JOIN customer_profile cp ON cp.id = cq.customer_id
		  JOIN legal_subject ls ON ls.id = cp.subject_id
		  JOIN internal_staff st ON st.id = cq.owner_sales_operator_id
		  LEFT JOIN internal_staff eb ON eb.id = cq.exported_by
		  LEFT JOIN internal_staff author ON author.id = cq.created_by
		 WHERE ` + cond

	var total int
	if err := rt.raw.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []CustomerQuoteRow{}, 0, nil
	}

	args = append(args, size, (page-1)*size)
	rows, err := rt.raw.QueryContext(ctx, `
		SELECT cq.id, cq.customer_id, COALESCE(NULLIF(cq.exported_snapshot->>'customer_name',''),ls.legal_name), cq.version_no, cq.quote_type, cq.status,
		       cq.price_book_version, cq.valid_until, st.name,
		       -- 报价记录列表这一列是「模型数」，不是价项行数：
		       -- 一个模型有 8 个计费项，按 COUNT(*) 会显示 16（2026-12-04 反馈）。
		       (SELECT COUNT(DISTINCT r.standard_model_id)
		          FROM customer_quote_item i
		          JOIN resource r ON r.id = i.resource_id
		         WHERE i.customer_quote_id = cq.id),
		       cq.our_company, cq.exported_at, cq.created_at,
		       COALESCE(cq.quote_no, ''),
		       COALESCE(eb.name, ''), COALESCE(author.name, '')`+from+`
		 -- 需求 07：按单号平铺（不再有"版本"层）。正式单按导出时间倒序在前，
		 -- 草稿没有单号，排在后面等编辑。
		 ORDER BY (cq.quote_no IS NULL), cq.exported_at DESC NULLS LAST, cq.created_at DESC, cq.id DESC
		 LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)),
		args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]CustomerQuoteRow, 0, size)
	for rows.Next() {
		var row CustomerQuoteRow
		var validUntil, exported, created sql.NullTime
		if err := rows.Scan(&row.ID, &row.CustomerID, &row.CustomerName, &row.VersionNo, &row.QuoteType,
			&row.Status, &row.PriceBookVersion, &validUntil, &row.OwnerName, &row.ItemCount, &row.OurCompany, &exported, &created,
			&row.QuoteNo, &row.ExportedByName, &row.CreatedByName); err != nil {
			return nil, 0, err
		}
		row.ValidUntil = timeText(validUntil)
		row.ExportedAt = timeText(exported)
		row.CreatedAt = timeText(created)
		list = append(list, row)
	}
	return list, total, rows.Err()
}

// ListApprovals 特价审批记录（change_request.change_type = SPECIAL_PRICE）。
func (rt *CustomerWorkspaceRuntime) ListApprovals(ctx context.Context, op *middleware.Operator, quoteID int64) ([]CustomerApprovalRow, error) {
	where := []string{"cr.change_type = 'SPECIAL_PRICE'"}
	args := []any{}
	if quoteID > 0 {
		args = append(args, quoteID)
		where = append(where, "(cr.payload->>'customer_quote_id')::bigint = $"+strconv.Itoa(len(args)))
	}
	rows, err := rt.raw.QueryContext(ctx, `
		SELECT cr.id,
		       COALESCE((cr.payload->>'customer_quote_id')::bigint, 0),
		       COALESCE(ls.legal_name, ''),
		       cr.status,
		       COALESCE(cr.payload->>'reason', ''),
		       COALESCE(cr.created_by, ''),
		       cr.created_at
		  FROM change_request cr
		  LEFT JOIN customer_quote cq ON cq.id = (cr.payload->>'customer_quote_id')::bigint
		  LEFT JOIN customer_profile cp ON cp.id = cq.customer_id
		  LEFT JOIN legal_subject ls ON ls.id = cp.subject_id
		 WHERE `+strings.Join(where, " AND ")+`
		 ORDER BY cr.created_at DESC, cr.id DESC
		 LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]CustomerApprovalRow, 0, 16)
	for rows.Next() {
		var row CustomerApprovalRow
		var created sql.NullTime
		if err := rows.Scan(&row.ID, &row.QuoteID, &row.CustomerName, &row.Status, &row.Reason, &row.CreatedBy, &created); err != nil {
			return nil, err
		}
		row.CreatedAt = timeText(created)
		list = append(list, row)
	}
	return list, rows.Err()
}

// ---- handlers ----

type CustomerWorkspaceHandler struct{ rt *CustomerWorkspaceRuntime }

func NewCustomerWorkspaceHandler(rt *CustomerWorkspaceRuntime) *CustomerWorkspaceHandler {
	return &CustomerWorkspaceHandler{rt: rt}
}

func (h *CustomerWorkspaceHandler) ListCustomers(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	list, total, err := h.rt.ListCustomers(c.Request.Context(), op, c.Query("keyword"), page, size)
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, gin.H{"list": list, "total": total, "page": page, "size": size})
}

func (h *CustomerWorkspaceHandler) ListQuotes(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	customerID, _ := strconv.ParseInt(c.Query("customer_id"), 10, 64)
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	list, total, err := h.rt.ListQuotes(c.Request.Context(), op, customerID, c.Query("status"), c.Query("keyword"), page, size)
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, gin.H{"list": list, "total": total, "page": page, "size": size})
}

func (h *CustomerWorkspaceHandler) ListApprovals(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	quoteID, _ := strconv.ParseInt(c.Query("quote_id"), 10, 64)
	list, err := h.rt.ListApprovals(c.Request.Context(), op, quoteID)
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, gin.H{"list": list})
}
