package workbench

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// InboxQuery 统一收件箱查询。
// AssigneeID 可由人员选择器指定（只读查看他人）；为空时由 handler 填当前登录人。
type InboxQuery struct {
	State      string // TODO / READ / DONE / READ_DONE
	BizType    string // TODO_TASK / ONBOARDING_NODE / PLAN / NOTICE
	Region     string // CN / OVERSEAS
	Keyword    string
	AssigneeID int64
	Page       int
	Size       int
}

// InboxItem 收件箱单行。
type InboxItem struct {
	BizType        string    `json:"biz_type"`
	BizID          int64     `json:"biz_id"`
	ItemType       string    `json:"item_type"` // TODO / READ
	State          string    `json:"state"`     // TODO / DONE / READ / READ_DONE
	Title          string    `json:"title"`
	BizObject      string    `json:"biz_object"`
	Region         string    `json:"region,omitempty"`
	Priority       string    `json:"priority"`
	OccurredAt     time.Time `json:"occurred_at"`
	TransferNodeID int64     `json:"transfer_node_id,omitempty"`
	PlanID         int64     `json:"plan_id,omitempty"`
	// 责任人：原型工作台的「责任人」列（姓名 + 关系副标题）。
	AssigneeID   int64  `json:"assignee_id"`
	AssigneeName string `json:"assignee_name"`
	// AssigneeRole 是**责任角色码**（如 LEADER），只有审批类待办才有：
	// 产品口径里审批的责任是角色、不是具体人。前端经 labels.ts 译成中文。
	AssigneeRole string `json:"assignee_role"`
	// AssigneeIdentity 是「这个人在这一行里是什么身份」的中文副标题
	// （审批人 / 办理人 / 处理人 / 发起人 / 阅读接收人），纯展示，由 biz_type 推出。
	// 与 AssigneeRole 分两个字段：混用会互相覆盖（原先领域层把 Role 覆盖成中文，
	// 仓储填的角色码走不到接口）。
	AssigneeIdentity string `json:"assignee_identity"`
	Deeplink         string `json:"deeplink,omitempty"`
	Readable         bool   `json:"readable"` // 只有本人、且是待阅，才可标记已读
	// FlowKind / FlowOwnerID 只在 ONBOARDING_NODE 行上填充，**仅用于拼 deeplink**：
	// v_work_item 只给 biz_id（= onboarding_flow.id），没有 kind/owner_id，
	// 而客户节点的跳转目标需要 owner_id（customer_profile.id）。
	// 标 json:"-" 刻意不外泄：它是内部路由解析用的，不属于前端契约。
	FlowKind    string `json:"-"`
	FlowOwnerID int64  `json:"-"`
	// CustomerProfileID 只在 CUSTOMER_QUOTE_APPROVAL 行上填充，**仅用于拼 deeplink**：
	// 那类待办的 biz_id 是「开通申请（审批单）」id，跳转目标要的却是客户 id。
	// 标 json:"-" 刻意不外泄：它是内部路由解析用的，不属于前端契约。
	CustomerFlowID    int64 `json:"-"` // 技术与商务待办指向派单时的办理批次。
	CustomerProfileID int64 `json:"-"`
}

// FlowOwner 是「流程 → 主体」的最小投影，用于拼收件箱 deeplink。
type FlowOwner struct {
	Kind    string // SUPPLIER / CUSTOMER
	OwnerID int64  // SUPPLIER→supplier.id；CUSTOMER→customer_profile.id
}

// InboxResult 收件箱分页结果。
type InboxResult struct {
	List  []InboxItem `json:"list"`
	Total int64       `json:"total"`
	Page  int         `json:"page"`
	Size  int         `json:"size"`
}

// Person 人员选择器的一行。
type Person struct {
	CustomerHandler bool   `json:"customer_handler"`
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	Inactive        bool   `json:"inactive,omitempty"`
}

// PeopleResult 人员选择器结果。
type PeopleResult struct {
	List []Person `json:"list"`
}

// OperationQuery 操作记录查询。
// 对应原型「操作记录」页的筛选条：操作人 / 操作类型 / 对象类型 / 操作时间区间 + 关键词。
// 操作类型与对象类型都是**多选**（原型是勾选下拉），所以按切片传。
type OperationQuery struct {
	OperatorIDs []int64
	Actions     []string
	EntityTypes []string
	EntityID    int64
	Keyword     string
	// DateFrom 含、DateTo 不含（handler 把日期选择器的右端 +1 天再传进来）。
	DateFrom *time.Time
	DateTo   *time.Time
	Page     int
	Size     int
}

// OperationItem 操作记录单行。
type OperationItem struct {
	ID           int64     `json:"id"`
	Action       string    `json:"action"`
	EntityType   string    `json:"entity_type"`
	EntityID     int64     `json:"entity_id"`
	ObjectName   string    `json:"object_name,omitempty"`
	OperatorName string    `json:"operator_name"`
	Reason       string    `json:"reason,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// OperationResult 操作记录分页结果。
type OperationResult struct {
	List  []OperationItem `json:"list"`
	Total int64           `json:"total"`
	Page  int             `json:"page"`
	Size  int             `json:"size"`
}

// OperationOptions 操作记录筛选条的可选项（原型页头的四个下拉）。
// 只返回库里真实出现过的值，避免下拉里出现选了就没数据的项。
type OperationOptions struct {
	Actions     []string `json:"actions"`
	EntityTypes []string `json:"entity_types"`
	Operators   []Person `json:"operators"`
}

// InboxStore 收件箱仓储。
type InboxStore interface {
	ListInbox(ctx context.Context, q InboxQuery) ([]InboxItem, int64, error)
	// FlowOwners 按 flow id 批量取「主体类型 + 主体 id」，供 ONBOARDING_NODE 拼 deeplink。
	// 必须是**批量**接口：收件箱一页可能有多条节点待办，逐行查会成为 N+1。
	FlowOwners(ctx context.Context, flowIDs []int64) (map[int64]FlowOwner, error)
	ListPeople(ctx context.Context) ([]Person, error)
	ListOperations(ctx context.Context, q OperationQuery) ([]OperationItem, int64, error)
	// ObjectNames 批量取「实体 id → 展示名」，按 entity_type 分别解析（resource/submission/…）。
	// 也是批量接口：一页操作记录里同类型可能有多行，逐行查会 N+1。
	ObjectNames(ctx context.Context, entityType string, ids []int64) (map[int64]string, error)
	// OperationFacets 返回操作记录筛选条的可选值（库里真实出现过的 action / entity_type）。
	OperationFacets(ctx context.Context) (actions []string, entityTypes []string, err error)
	// MarkNoticeRead 标记公告已读；返回 false 表示公告不存在。
	MarkNoticeRead(ctx context.Context, noticeID, staffID int64) (bool, error)
}

// InboxService 工作台收件箱服务。
type InboxService struct {
	store InboxStore
}

// NewInboxService 构造。
func NewInboxService(store InboxStore) *InboxService {
	return &InboxService{store: store}
}

// Inbox 查询收件箱。viewerID 是当前登录人；AssigneeID 可指定他人（只读）。
func (s *InboxService) Inbox(ctx context.Context, q InboxQuery, viewerID int64) (*InboxResult, error) {
	if q.State == "" {
		q.State = "TODO"
	}
	switch q.State {
	case "TODO", "READ", "DONE", "READ_DONE":
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidState, q.State)
	}
	if q.AssigneeID == 0 {
		q.AssigneeID = viewerID
	}
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.Size <= 0 {
		q.Size = 20
	}
	if q.Size > 100 {
		q.Size = 100
	}
	list, total, err := s.store.ListInbox(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list inbox: %w", err)
	}
	// 先补 ONBOARDING_NODE 的 kind/owner（每页最多 1 次批量查询），再逐行拼 deeplink。
	if err := s.attachFlowOwners(ctx, list); err != nil {
		return nil, fmt.Errorf("attach flow owners: %w", err)
	}
	for i := range list {
		// 身份副标题单独一列；角色码由仓储给出（审批类 = LEADER），这里不再覆盖。
		list[i].AssigneeIdentity = inboxAssigneeRole(list[i])
		list[i].Title = inboxTitle(list[i])
		list[i].Deeplink = inboxItemDeeplink(list[i])
		list[i].Readable = list[i].BizType == "NOTICE" && list[i].State == "READ" && q.AssigneeID == viewerID
	}
	return &InboxResult{List: list, Total: total, Page: q.Page, Size: q.Size}, nil
}

// inboxTitle 把办理节点的原始 node_key 翻成待办标题。
//
// 视图 `v_work_item` 里 title 直接取 onboarding_node.node_key（CONFIG / CONTRACT），
// 待办列表上就显示成「CONFIG」。原型 3.9c 的写法是「客户模型开通 / 客户名」。
// 改视图会牵动 `workbench_inbox.go` 里按 `title IN ('CONFIG','CONTRACT')` 写的排除
// SQL，所以只在**显示值**上翻译，不动视图与那条件。
//
// 客户流程节点不再有任何显示名映射：这类节点已在 `workbench_inbox.go` 的来源 SQL 里
// 整体排除出收件箱（客户侧要办的两件事由报价审批派发的 todo_task 承载，
// 即「客户模型开通」「合同与授信」）。此前给客户 CONTRACT 节点起的「客户商务办理」
// 是代码自造词，原型与前端都叫「合同与授信」，已随这次排除一并删除。
func inboxTitle(item InboxItem) string {
	if item.BizType != "ONBOARDING_NODE" {
		return item.Title
	}
	// 能走到这里的只有供应商节点：CONFIG / CONTRACT 两个主要节点另有专门分支
	// （SUBMISSION_HANDLING / SUBMISSION_CONTRACT）负责拼标题，这里是兜底。
	switch item.Title {
	case "CONFIG":
		return "供应资源接入"
	case "CONTRACT":
		return "合同与授信办理"
	}
	return item.Title
}

// attachFlowOwners 给 ONBOARDING_NODE 行补上流程主体类型与主体 id。
//
// 为什么不在 SQL 里 join：`workbenchInboxSource` 由 6 条分支（5 个 UNION ALL）组成，
// 每条都显式列同一套列；往里加列要同时改 6 条分支的列数与类型，一不小心就是运行期
// UNION 类型不匹配，而且会无谓牵动供应商那 5 条分支。这里改成"取到当页再批量补一次"：
// 查询次数固定为 1（页内无节点待办时为 0），与行数无关。
func (s *InboxService) attachFlowOwners(ctx context.Context, list []InboxItem) error {
	ids := make([]int64, 0, len(list))
	seen := make(map[int64]bool, len(list))
	for i := range list {
		if list[i].BizType != "ONBOARDING_NODE" || list[i].BizID <= 0 || seen[list[i].BizID] {
			continue
		}
		seen[list[i].BizID] = true
		ids = append(ids, list[i].BizID)
	}
	if len(ids) == 0 {
		return nil
	}
	owners, err := s.store.FlowOwners(ctx, ids)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].BizType != "ONBOARDING_NODE" {
			continue
		}
		if owner, ok := owners[list[i].BizID]; ok {
			list[i].FlowKind = owner.Kind
			list[i].FlowOwnerID = owner.OwnerID
		}
	}
	return nil
}

// inboxAssigneeRole 原型「责任人」列的副标题：这个人在这一行里是什么身份。
//
// 注意：它产出的是**中文身份**，不是角色码。角色码（LEADER）由仓储投影，
// 两者分别落在 AssigneeIdentity / AssigneeRole，别合并。
func inboxAssigneeRole(item InboxItem) string {
	switch item.BizType {
	case "NOTICE":
		return "阅读接收人"
	case "SUBMISSION_APPROVAL", "QUOTE_APPROVAL", "CUSTOMER_QUOTE_APPROVAL":
		return "审批人"
	case "SUBMISSION_HANDLING", "SUBMISSION_CONTRACT", "ONBOARDING_NODE":
		return "办理人"
	case "PLAN":
		return "发起人"
	default:
		return "处理人"
	}
}

func inboxItemDeeplink(item InboxItem) string {
	if item.BizType == "PLAN" && item.PlanID > 0 && (item.Region == "CN" || item.Region == "OVERSEAS") {
		return fmt.Sprintf("/internal/model-plaza/%d?region=%s&tab=plans&plan_id=%d", item.BizID, item.Region, item.PlanID)
	}
	return inboxDeeplink(item)
}

type inboxPeopleStore interface {
	ListInboxPeople(context.Context) ([]Person, error)
}

// People 人员选择器。超管可查找仍有任务的停用人员。
func (s *InboxService) People(ctx context.Context, includeInactive bool) (*PeopleResult, error) {
	if includeInactive {
		if store, ok := s.store.(inboxPeopleStore); ok {
			list, err := store.ListInboxPeople(ctx)
			return &PeopleResult{List: list}, err
		}
	}
	list, err := s.store.ListPeople(ctx)
	if err != nil {
		return nil, fmt.Errorf("list people: %w", err)
	}
	return &PeopleResult{List: list}, nil
}

// Operations 操作记录。
func (s *InboxService) Operations(ctx context.Context, q OperationQuery) (*OperationResult, error) {
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.Size <= 0 {
		q.Size = 20
	}
	if q.Size > 100 {
		q.Size = 100
	}
	list, total, err := s.store.ListOperations(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list operations: %w", err)
	}
	// 业务对象展示名（原型「对象」列：云桥算力 / DeepSeek-V3）。
	// 按类型分组批量取，取不到就留空——前端会退回「类型 #id」，不能因为补名字失败把整页打空。
	byType := make(map[string][]int64, 2)
	for _, item := range list {
		byType[item.EntityType] = append(byType[item.EntityType], item.EntityID)
	}
	for entityType, ids := range byType {
		names, nameErr := s.store.ObjectNames(ctx, entityType, ids)
		if nameErr != nil || len(names) == 0 {
			continue
		}
		for i := range list {
			if list[i].EntityType != entityType {
				continue
			}
			if name, ok := names[list[i].EntityID]; ok {
				list[i].ObjectName = name
			}
		}
	}
	return &OperationResult{List: list, Total: total, Page: q.Page, Size: q.Size}, nil
}

// OperationOptions 操作记录筛选条的可选项。
func (s *InboxService) OperationOptions(ctx context.Context) (*OperationOptions, error) {
	actions, entityTypes, err := s.store.OperationFacets(ctx)
	if err != nil {
		return nil, fmt.Errorf("operation facets: %w", err)
	}
	operators, err := s.store.ListPeople(ctx)
	if err != nil {
		return nil, fmt.Errorf("list people: %w", err)
	}
	if actions == nil {
		actions = []string{}
	}
	if entityTypes == nil {
		entityTypes = []string{}
	}
	if operators == nil {
		operators = []Person{}
	}
	return &OperationOptions{Actions: actions, EntityTypes: entityTypes, Operators: operators}, nil
}

// MarkNoticeRead 标记本人公告已读。
func (s *InboxService) MarkNoticeRead(ctx context.Context, noticeID, staffID int64) error {
	ok, err := s.store.MarkNoticeRead(ctx, noticeID, staffID)
	if err != nil {
		return fmt.Errorf("mark notice read: %w", err)
	}
	if !ok {
		return ErrNoticeNotFound
	}
	return nil
}

// ErrInvalidState 收件箱状态非法（handler 映射为 400）。
var ErrInvalidState = fmt.Errorf("invalid state")

// ErrNoticeNotFound 公告不存在（handler 映射为 404）。
var ErrNoticeNotFound = fmt.Errorf("notice not found")

// inboxDeeplink 收件箱跳转。目标页面尚未落地的先返回空，由前端提示"详情页建设中"。
func inboxDeeplink(item InboxItem) string {
	switch item.BizType {
	case "SUBMISSION_APPROVAL":
		return fmt.Sprintf("/internal/workbench?submission_id=%d", item.BizID)
	case "SUBMISSION_HANDLING", "SUBMISSION_CONTRACT":
		return fmt.Sprintf("/internal/workbench?node_id=%d", item.BizID)
	case "PLAN":
		return fmt.Sprintf("/internal/model-plaza/%d", item.BizID)
	case "ONBOARDING_NODE":
		// 客户开通待办：按走查手册 3.9c 落到客户详情「接入模型」Tab。
		// 原型把"技术批次 / 已接入 / 必要商务"这组办理摘要放在接入模型页顶部，
		// 从待办点进来的人要看的是"这个客户还差哪些模型没接上"，不是档案表单。
		// owner_id 是 customer_profile.id（迁移 000050 已把注释纠偏为这个语义）。
		if item.FlowKind == "CUSTOMER" && item.FlowOwnerID > 0 {
			return fmt.Sprintf("/internal/customers/%d?tab=models", item.FlowOwnerID)
		}
		// 供应商节点：落到该供应商的「接入模型」页。
		// 供应商现在有独立的接入页（接入 / 上架 / 下架 + 本批办理进度），
		// 从「供应资源接入」待办点进来就是要看"这批还差哪些模型没接上"，
		// 再回供应商列表按名字搜一次纯属多绕一步。
		if item.FlowKind == "SUPPLIER" && item.FlowOwnerID > 0 {
			// 商务节点（合同与授信）落到「档案与办理」的当前办理范围，
			// 而不是接入模型列表——办理合同和看模型清单是两件事（2026-11-18 反馈）。
			// contract_flow 传的是流程 id（v_work_item.biz_id 即 flow_id），
			// 前端据此切到档案页并滚到「当前办理范围」。
			if strings.Contains(item.Title, "合同") || strings.Contains(item.Title, "商务") {
				return fmt.Sprintf("/internal/suppliers/%d/models?tab=profile", item.FlowOwnerID)
			}
			return fmt.Sprintf("/internal/suppliers/%d/models", item.FlowOwnerID)
		}
		// 取不到 kind 的防御分支保持原有行为：落到供应商列表并按供应商名过滤。
		return "/internal/suppliers?keyword=" + url.QueryEscape(item.BizObject)
	case "QUOTE_APPROVAL":
		return fmt.Sprintf("/internal/supplier-quotes?quote_id=%d", item.BizID)
	case "CUSTOMER_QUOTE_APPROVAL":
		// 报价审批按申请定位，同一客户可以同时有多张审批单。
		if item.BizID > 0 && item.CustomerProfileID > 0 {
			return fmt.Sprintf("/internal/customers?tab=quote&view=approvals&approval=%d", item.BizID)
		}
		return ""
	case "CUSTOMER_MODELS", "CUSTOMER_CONTRACT":
		tab := "models"
		if item.BizType == "CUSTOMER_CONTRACT" {
			tab = "onboarding"
		}
		path := fmt.Sprintf("/internal/customers/%d?tab=%s", item.BizID, tab)
		if item.CustomerFlowID > 0 {
			path += fmt.Sprintf("&flow_id=%d", item.CustomerFlowID)
		}
		if item.BizType == "CUSTOMER_CONTRACT" {
			path += "&section=contract"
		}
		return path
	default:
		return ""
	}
}
