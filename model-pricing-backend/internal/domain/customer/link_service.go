package customer

import (
	"context"
	"errors"
	"strings"
	"time"
)

// 客户「接入模型」绑定的应用服务（G4 地基）。
//
// 分层：
//   - 本文件负责：口径校验（资源是否已准入、模型是否一致）、状态机调用（NextState）、
//     乐观锁前置判断、留痕文案。所有「能不能做」的判断都在这里，仓储只做 SQL。
//   - 仓储（internal/infra/supplypg/customer_resource_link_store.go）负责：唯一索引
//     冲突映射（23505 → ErrLinkDuplicateResource / ErrLinkModelAlreadyActive）、
//     事务内归档 + 新建（重新配置来源）、投影聚合查询。
//
// 与下一轮开通流程的边界：本轮只提供 Create（开通完成时被内部调用）与动作接口，
// 不创建 onboarding_flow kind='CUSTOMER'，也不消费 flow 状态。

// ResourceLinkStore 是绑定持久化端口（domain 只认接口，便于单测打桩）。
type ResourceLinkStore interface {
	// CreateLink 插入一条绑定；撞唯一索引时返回领域冲突错误。
	CreateLink(ctx context.Context, in CreateLinkRecord) (*ResourceLink, error)
	// GetLink 按主键取一条（含已归档行，由调用方判断 archived）。
	GetLink(ctx context.Context, id int64) (*ResourceLink, error)
	// ApplyTransition 带 revision 乐观锁的状态迁移。
	ApplyTransition(ctx context.Context, in TransitionRecord) (*ResourceLink, error)
	// RebindLink 在同一事务内归档旧绑定并插入新绑定（重新配置来源）。
	RebindLink(ctx context.Context, in RebindRecord) (*ResourceLink, error)
	// LoadResourceFacts 取资源事实（模型、部署节点、准入状态）。
	LoadResourceFacts(ctx context.Context, resourceID int64) (*ResourceFacts, error)
	// ListCustomerModelServices 按客户聚合出「接入模型」投影原始行。
	ListCustomerModelServices(ctx context.Context, customerProfileID int64) ([]CustomerModelServiceRow, error)
	// ListCustomerLinkDetails 按客户列出**未归档**的绑定明细（「接入模型」展开区用）。
	// 只依赖绑定表本身：不要求该绑定由开通流程产生（历史登记/补录的绑定也要能展开）。
	ListCustomerLinkDetails(ctx context.Context, customerProfileID int64) ([]CustomerLinkDetail, error)
	// LoadRepriceFacts 读「重新报价」上下文所需的原始事实（需求 09）。
	// operatorID 只用于算「当前人是不是该客户进行中流程的办理人」这个布尔，不做鉴权。
	LoadRepriceFacts(ctx context.Context, linkID, operatorID int64) (*RepriceFacts, error)
	// PendingRepriceModelIDs 返回该客户**有进行中改价审批**的标准模型 id（需求 09）。
	// 口径：customer_quote_approval.status='PENDING' 的审批行上的模型。
	PendingRepriceModelIDs(ctx context.Context, customerProfileID int64) ([]int64, error)
	// ListLinksByResource 按资源列出未归档的绑定（供应域下架/上架事件驱动联动用）。
	// 返回带 revision 的快照：联动逐条迁移时要用它做乐观锁，冲突就跳过这一条。
	ListLinksByResource(ctx context.Context, resourceID int64) ([]ResourceLink, error)
}

// ResourceLinkService 客户接入模型绑定服务。
type ResourceLinkService struct {
	store ResourceLinkStore
}

// NewResourceLinkService 构造。store 为 nil 时所有方法返回 ErrLinkStoreUnavailable
// （与仓库既有纪律一致：没接仓储就不静默成功）。
func NewResourceLinkService(store ResourceLinkStore) *ResourceLinkService {
	return &ResourceLinkService{store: store}
}

func (s *ResourceLinkService) available() error {
	if s == nil || s.store == nil {
		return ErrLinkStoreUnavailable
	}
	return nil
}

// Create 建一条绑定：开通完成的那一刻调用（新绑定一律从 ACTIVE 开始）。
//
// 校验顺序刻意从便宜到贵：先看参数，再看资源事实，最后才写库。
func (s *ResourceLinkService) Create(ctx context.Context, in CreateLinkInput, operatorID int64, requestID string) (*ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if in.CustomerProfileID <= 0 {
		return nil, ErrLinkCustomerRequired
	}
	if in.StandardModelID <= 0 {
		return nil, ErrLinkModelRequired
	}
	if in.ResourceID <= 0 {
		return nil, ErrLinkResourceRequired
	}
	if in.QuoteID != nil && *in.QuoteID <= 0 {
		return nil, ErrLinkQuoteInvalid
	}
	facts, err := s.resourceFacts(ctx, in.ResourceID, in.StandardModelID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "开通完成，建立客户来源绑定"
	}
	created, err := s.store.CreateLink(ctx, CreateLinkRecord{
		CustomerProfileID: in.CustomerProfileID,
		StandardModelID:   facts.StandardModelID,
		ResourceID:        facts.ID,
		QuoteID:           in.QuoteID,
		State:             LinkStateActive,
		ActivationNote:    note,
		ActivatedAt:       &now,
		CreatedBy:         operatorID,
		RequestID:         requestID,
		// 需求 08：这条路径就是**人工补录**——它不校验开通流程与办理人，
		// 直接建一条 ACTIVE 绑定。必须打标，列表上要与"走流程办的"区分开。
		ManualEntry: true,
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Act 执行客户/内部可提交的状态动作（禁用、恢复、确认停用）。
//
// 判断顺序很关键：archived → **revision** → 状态机。
// 反过来的话，同一请求重复提交（携带已过期的 revision）会读到别人改过之后的新状态，
// 先撞状态机、返回「禁用待确认 不允许执行『请求禁用』」(400)，让前端以为按钮点错了，
// 而真实原因是并发/重复提交——这类必须返回 409 让前端提示「刷新后重试」。
func (s *ResourceLinkService) Act(ctx context.Context, in LinkActionInput, operatorID int64, requestID string) (*ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if in.ID <= 0 {
		return nil, ErrLinkNotFound
	}
	if !IsLinkActionAllowed(in.Action) {
		return nil, ErrLinkActionUnsupported
	}
	if in.ExpectedRevision <= 0 {
		return nil, ErrLinkRevisionRequired
	}
	// 停用/恢复/确认停用会直接改变客户能不能用这个模型，原因必须留痕
	// （服务端兜底，前端那层只是提前提示）。
	if strings.TrimSpace(in.Reason) == "" {
		return nil, ErrLinkReasonRequired
	}
	current, err := s.store.GetLink(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if current.Archived {
		return nil, ErrLinkArchived
	}
	if current.Revision != in.ExpectedRevision {
		return nil, ErrLinkRevisionConflict
	}
	to, err := NextState(current.State, in.Action, current.StateBeforeOffline)
	if err != nil {
		return nil, err
	}
	note := actionNote(in.Action, strings.TrimSpace(in.Reason))
	actor := operatorID
	record := TransitionRecord{
		ID:               in.ID,
		ExpectedRevision: in.ExpectedRevision,
		To:               to,
		Archived:         ArchivedAfter(in.Action),
		Note:             note,
		RequestID:        requestID,
		Action:           in.Action,
		FromState:        current.State,
		ActorID:          &actor,
	}
	// 确认停用后绑定归档，state_before_offline 已无意义，清空以免误导后续读取。
	if record.Archived {
		record.StateBeforeOffline = ""
	}
	return s.store.ApplyTransition(ctx, record)
}

// MarkSupplyOffline 供应资源下架（系统触发，无 HTTP 入口）。
//
// 只打「来源待处理」标记并保留 state_before_offline：
// 客户仍然可用（用户要求避免误伤），人工确认后才真正停用。
func (s *ResourceLinkService) MarkSupplyOffline(ctx context.Context, id int64, expectedRevision int, reason, requestID string) (*ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, ErrLinkNotFound
	}
	current, err := s.store.GetLink(ctx, id)
	if err != nil {
		return nil, err
	}
	if current.Archived {
		return nil, ErrLinkArchived
	}
	// 与 Act 同一顺序纪律：先判 revision 再跑状态机，避免并发/重复事件被误报成「非法迁移」。
	if current.Revision != expectedRevision {
		return nil, ErrLinkRevisionConflict
	}
	to, err := NextState(current.State, LinkActionSupplyOffline, current.StateBeforeOffline)
	if err != nil {
		return nil, err
	}
	trace := "供应资源下架，标记为来源待处理（客户暂仍可用，待人工确认停用）"
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		trace += "：" + trimmed
	}
	return s.store.ApplyTransition(ctx, TransitionRecord{
		ID:                 id,
		ExpectedRevision:   expectedRevision,
		To:                 to,
		StateBeforeOffline: current.State,
		Note:               trace,
		RequestID:          requestID,
		Action:             LinkActionSupplyOffline,
		FromState:          current.State,
		// 系统事件触发：没有内部员工操作者，审计里 operator_id 留 NULL。
		ActorID: nil,
	})
}

// MarkSupplyRestored 供应资源重新上架（系统触发，无 HTTP 入口）：回到下架前的状态。
//
// 回原状态而不是直接 ACTIVE：客户可能在下架前就已经禁用了这个来源。
func (s *ResourceLinkService) MarkSupplyRestored(ctx context.Context, id int64, expectedRevision int, requestID string) (*ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, ErrLinkNotFound
	}
	current, err := s.store.GetLink(ctx, id)
	if err != nil {
		return nil, err
	}
	if current.Archived {
		return nil, ErrLinkArchived
	}
	if current.Revision != expectedRevision {
		return nil, ErrLinkRevisionConflict
	}
	to, err := NextState(current.State, LinkActionSupplyRestored, current.StateBeforeOffline)
	if err != nil {
		return nil, err
	}
	return s.store.ApplyTransition(ctx, TransitionRecord{
		ID:                 id,
		ExpectedRevision:   expectedRevision,
		To:                 to,
		StateBeforeOffline: "", // 离开待处理态后清空留痕列
		Note:               "供应资源重新上架，恢复到原状态（" + StateLabel(to) + "）",
		RequestID:          requestID,
		Action:             LinkActionSupplyRestored,
		FromState:          current.State,
		ActorID:            nil, // 系统事件触发
	})
}

// ListLinksByResource 列出某条资源上未归档的客户绑定。
//
// 供应域「资源下架/上架」事件驱动联动用：一条资源可能被 N 个客户绑定，
// 联动按返回的 revision 逐条做乐观锁迁移（冲突就跳过该条）。
func (s *ResourceLinkService) ListLinksByResource(ctx context.Context, resourceID int64) ([]ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if resourceID <= 0 {
		return nil, ErrLinkNotFound
	}
	return s.store.ListLinksByResource(ctx, resourceID)
}

// Rebind 重新配置来源：归档旧绑定 + 在同一事务内新建一条 ACTIVE。
//
// 必须先归档旧的：uk_crl_customer_model 只允许一条未归档 ACTIVE，
// 不归档就插入会直接撞唯一索引（而且那正是我们希望数据库兜住的事）。
func (s *ResourceLinkService) Rebind(ctx context.Context, in RebindInput, operatorID int64, requestID string) (*ResourceLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if in.ID <= 0 {
		return nil, ErrLinkNotFound
	}
	if in.ResourceID <= 0 {
		return nil, ErrLinkResourceRequired
	}
	if in.ExpectedRevision <= 0 {
		return nil, ErrLinkRevisionRequired
	}
	current, err := s.store.GetLink(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if current.Archived {
		return nil, ErrLinkArchived
	}
	if current.Revision != in.ExpectedRevision {
		return nil, ErrLinkRevisionConflict
	}
	if current.State != LinkStateActive {
		return nil, ErrLinkRebindOnlyActive
	}
	if current.ResourceID == in.ResourceID {
		return nil, ErrLinkDuplicateResource
	}
	facts, err := s.resourceFacts(ctx, in.ResourceID, current.StandardModelID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = "重新配置来源，旧来源已归档"
	}
	return s.store.RebindLink(ctx, RebindRecord{
		ArchiveID:        in.ID,
		ExpectedRevision: in.ExpectedRevision,
		Note:             "重新配置来源，归档旧的来源绑定",
		RequestID:        requestID,
		Next: CreateLinkRecord{
			CustomerProfileID: current.CustomerProfileID,
			StandardModelID:   facts.StandardModelID,
			ResourceID:        facts.ID,
			QuoteID:           in.QuoteID,
			State:             LinkStateActive,
			ActivationNote:    note,
			ActivatedAt:       &now,
			CreatedBy:         operatorID,
			RequestID:         requestID,
		},
	})
}

// ListCustomerModels 客户详情「接入模型」投影。
//
// available_count 口径：同 standard_model_id + **同 region** + resource.state='ADMITTED'。
// 不跨部署节点统计：国内与海外是两个独立的供货盘子，把它们相加会让「无可用来源」
// 被另一地库存掩盖。region 取客户自己绑定的那条资源（ACTIVE 优先）。
// ListCustomerModels 读客户「接入模型」列表。
//
// operatorID 只用来算 can_*（按钮能不能点）——**权限判定在服务端**，
// 前端只按 can_* 显示/禁用，不自己按状态硬判（两处逻辑必然漂移）。
func (s *ResourceLinkService) ListCustomerModels(ctx context.Context, customerProfileID, operatorID int64) ([]CustomerModelService, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if customerProfileID <= 0 {
		return nil, ErrLinkCustomerIDOutOfRange
	}
	rows, err := s.store.ListCustomerModelServices(ctx, customerProfileID)
	if err != nil {
		return nil, err
	}
	details, err := s.store.ListCustomerLinkDetails(ctx, customerProfileID)
	if err != nil {
		return nil, err
	}
	// 需求 09：一次查出「有进行中改价」的模型集合，避免逐行查（N+1）。
	pendingIDs, err := s.store.PendingRepriceModelIDs(ctx, customerProfileID)
	if err != nil {
		return nil, err
	}
	pendingRepriceModels := make(map[int64]bool, len(pendingIDs))
	for _, id := range pendingIDs {
		pendingRepriceModels[id] = true
	}
	// 按模型分组，避免逐行查库（N+1）。绑定表规模天然很小（一个客户几十条）。
	byModel := make(map[int64][]CustomerLinkDetail, len(details))
	for _, d := range details {
		d.StateLabel = StateLabel(d.State)
		d.AvailableActions = AllowedActions(d.State)
		byModel[d.StandardModelID] = append(byModel[d.StandardModelID], d)
	}
	out := make([]CustomerModelService, 0, len(rows))
	for _, row := range rows {
		item := row.Project()
		// 需求 08：单模型确认/取消的准入判定（服务端算，前端只读）。
		//
		// 「待开通」这一行必须同时满足：有明细 id（能按明细定位）、明细状态 PENDING、
		// 生产配置已登记、且**当前操作人就是该流程 CONFIG 节点的办理人**。
		// 少了最后一条，任何人只要看得到列表就能替别人开通——这正是提示词里
		// 「非指定办理人看不到可点按钮」要挡的。
		pendingRow := item.OnboardingStatus == OnboardingModelPending && item.OnboardingModelID > 0
		isAssignee := operatorID > 0 && row.ConfigAssigneeID == operatorID
		item.CanConfirm = pendingRow && !item.TechnicalConfirmed && item.ConfigReady && isAssignee
		// 取消不要求配置已登记：配错了/配不下去了同样要能取消。
		item.CanCancel = pendingRow && isAssignee
		// 需求 09：重新报价入口（放开 08 留的桩）。
		//
		// 条件：该行有「已接入 / 已停用」的未归档绑定，且该客户该模型没有进行中的改价审批。
		// 为什么按 link 状态判而不是按 onboarding_status：重新报价的对象是**已接入的服务**，
		// 取消/待开通的模型谈不上改价（那要走开通申请）。
		repriceableState := false
		for _, link := range byModel[item.StandardModelID] {
			if link.State == LinkStateActive || link.State == LinkStateDisabled {
				repriceableState = true
				break
			}
		}
		pendingReprice := pendingRepriceModels[item.StandardModelID]
		item.HasPendingReprice = pendingReprice
		item.CanReprice = !pendingRow && repriceableState && !pendingReprice
		if links, ok := byModel[item.StandardModelID]; ok {
			item.Links = links
		} else {
			item.Links = make([]CustomerLinkDetail, 0)
		}
		out = append(out, item)
	}
	return out, nil
}

// resourceFacts 取资源事实并校验「存在 / 模型一致 / 已准入」。
func (s *ResourceLinkService) resourceFacts(ctx context.Context, resourceID, standardModelID int64) (*ResourceFacts, error) {
	facts, err := s.store.LoadResourceFacts(ctx, resourceID)
	if err != nil {
		return nil, err
	}
	if facts == nil {
		return nil, ErrLinkResourceNotFound
	}
	if facts.StandardModelID != standardModelID {
		return nil, ErrLinkModelMismatch
	}
	if facts.State != resourceStateAdmitted {
		return nil, ErrLinkResourceNotAdmitted
	}
	return facts, nil
}

// actionNote 生成动作留痕文案（人工原因追加在后面，不覆盖系统语义）。
func actionNote(action, reason string) string {
	base := map[string]string{
		LinkActionDisableRequest: "客户请求禁用该来源",
		LinkActionDisableConfirm: "人工确认禁用，客户不能再使用该来源",
		LinkActionRestoreRequest: "客户请求恢复该来源",
		LinkActionRestoreConfirm: "人工确认恢复，来源重新可用",
		LinkActionOfflineConfirm: "来源已下架，人工确认停用并归档",
	}[action]
	if base == "" {
		base = ActionLabel(action)
	}
	if reason != "" {
		return base + "：" + reason
	}
	return base
}

// ------------------------------------------------------------------
// 需求 09：重新报价入口
// ------------------------------------------------------------------

// 重新报价相关的领域错误（码值与设计 §4.3 对齐：40901/40902/40903）。
var (
	// ErrRepriceStateNotAllowed 该行状态不允许重新报价（不是已接入/已停用，或已归档）。
	ErrRepriceStateNotAllowed = errors.New("该模型当前状态不支持重新报价")
	// ErrRepricePending 同客户同模型已有进行中的改价（产品规则：禁止重复进行中的改价）。
	ErrRepricePending = errors.New("该模型已有进行中的改价审批")
	// ErrRepriceNoQuote 该行没有历史报价单，无法带入旧价（前端降级成普通新建）。
	ErrRepriceNoQuote = errors.New("该模型没有历史报价单，无法带入旧价")
)

// RepriceContext 读「重新报价」上下文（需求 09）。
//
// 三条硬约束，缺一不可：
//  1. **只读**：不写任何表——打开重新报价不能创建报价/审批/任务，也不能改现价；
//  2. 行必须可报价：未归档且状态属于 {ACTIVE, DISABLED}（已接入 / 已停用）；
//  3. 同客户同模型不能已有进行中的改价审批（否则返回 409）。
//
// 权限用「改」的口径（CanWriteOwner + 当前办理人）：这个入口最终会写报价单，
// 不是只读查看，所以不能按"看全开"放行。
func (s *ResourceLinkService) RepriceContext(ctx context.Context, linkID int64, scope OwnerScope) (*RepriceContext, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if linkID <= 0 {
		return nil, ErrLinkNotFound
	}
	facts, err := s.store.LoadRepriceFacts(ctx, linkID, scope.StaffID)
	if err != nil {
		return nil, err
	}
	if facts == nil {
		return nil, ErrLinkNotFound
	}
	if !scope.CanWriteOwner(facts.OwnerSalesID) && !facts.OnboardingHandler {
		return nil, ErrCustomerOutOfScope
	}
	if facts.Archived || (facts.State != LinkStateActive && facts.State != LinkStateDisabled) {
		return nil, ErrRepriceStateNotAllowed
	}
	if facts.QuoteID <= 0 {
		return nil, ErrRepriceNoQuote
	}
	pending, err := s.store.PendingRepriceModelIDs(ctx, facts.CustomerID)
	if err != nil {
		return nil, err
	}
	for _, modelID := range pending {
		if modelID == facts.StandardModelID {
			return nil, ErrRepricePending
		}
	}
	// 币种由平台派生（设计 §4.1：不让用户选）；不认识区域就留空，由前端只读展示「未记录」。
	currency := ""
	switch facts.Region {
	case "CN":
		currency = "CNY"
	case "OVERSEAS":
		currency = "USD"
	}
	coefficient := facts.QuoteCoefficient
	if coefficient == "" {
		// 老单据没有记录系数：退回资源的采购系数只能作参照，
		// 明确标出来源不同（前端提示"当前生效系数仅供参考"）。
		coefficient = facts.ResourceCoefficient
	}
	return &RepriceContext{
		CustomerID:            facts.CustomerID,
		CustomerName:          facts.CustomerName,
		StandardModelID:       facts.StandardModelID,
		ModelName:             facts.ModelName,
		Platform:              facts.Region,
		Currency:              currency,
		CurrentCoefficient:    coefficient,
		CurrentQuoteID:        facts.QuoteID,
		CurrentQuoteNo:        facts.QuoteNo,
		SuggestedResourceID:   facts.ResourceID,
		SuggestedSupplierName: facts.SupplierName,
		HasPendingReprice:     false, // 已经拦在上面的 409 了；到这里必然没有进行中改价
	}, nil
}
