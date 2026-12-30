// Package customer 的 onboarding_model_confirm.go：需求 08「单模型确认开通」。
//
// 为什么不能复用 POST /resource-links（设计 §4.2 已论证）：
// 那个接口只校验「资源存在 / 已准入 / 模型匹配」，然后直接插一条 ACTIVE 绑定，
// 既不校验开通流程，也不改明细状态——任何持 M8:E 的人都能绕过
// 「技术办理 → 配置完成 → 确认开通」这条链。本文件实现的是**办理登记**语义：
// 校验办理人、流程、明细、资源自洽，然后同一事务里写绑定 + 改明细状态 + 审计。
//
// 与「完成节点」的分工：节点完成是流程视角的整批操作（/customer-nodes/:id/complete），
// 这里只作用一行，**不动节点状态**——否则确认一个模型就把整批算作办完，
// 又变回整批语义了。
package customer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 需求 08 的领域错误。
var (
	// ErrOnboardingModelNotFound 明细不存在（或不属于该客户）。
	ErrOnboardingModelNotFound = errors.New("开通明细不存在")
	// ErrOnboardingModelAlreadyOpened 已开通的明细不能再确认/取消。
	ErrOnboardingModelAlreadyOpened = errors.New("该模型已开通")
	// ErrOnboardingModelCanceled 已取消的明细不能再确认。
	ErrOnboardingModelCanceled = errors.New("该模型已取消办理")
	// ErrOnboardingModelNotReady 生产配置未登记（资源未准入 / 缺访问配置）。
	ErrOnboardingModelNotReady = errors.New("生产配置未登记")
	// ErrOnboardingModelMismatch 明细里的模型与资源不一致（数据异常）。
	ErrOnboardingModelMismatch = errors.New("明细的模型与资源不匹配，请核对数据")
	// 客户区域与资源区域冲突复用 onboarding.go 的 ErrOnboardingRegionMismatch（同一语义，不重复定义）。
	// ErrOnboardingModelActive 该客户该模型已有生效来源（需先归档旧绑定）。
	ErrOnboardingModelActive = errors.New("该模型已有生效来源")
	// ErrOnboardingOperatorRequired 没有操作人身份（未认证）。
	ErrOnboardingOperatorRequired = errors.New("缺少操作人身份")
	// ErrOnboardingProductionNotConfirmed 取消办理必须人工确认生产平台已停用或清理。
	ErrOnboardingProductionNotConfirmed = errors.New("请先确认生产平台已停用或清理该资源")
)

// ModelDetailContext 是确认/取消前要读的那一行上下文。
type ModelDetailContext struct {
	ID              int64
	FlowID          int64
	CustomerID      int64
	StandardModelID int64
	ResourceID      int64
	Status          string
	FlowStatus      string
	CustomerRegion  string
	ResourceRegion  string
	ResourceModelID int64
	ResourceState   string
	ConfigAssignee  int64
}

// RepriceExecution 只记录业务人员确认的实际操作，系统登记人及时间由审计日志提供。
type RepriceExecution struct {
	ActualAt time.Time `json:"actual_at"`
	ActualBy string    `json:"actual_by"`
	Adjusted bool      `json:"adjusted"`
	Notified bool      `json:"notified"`
}

var ErrRepriceExecution = errors.New("请核对实际执行时间、人员、生产改价、客户通知及变更原因")

// ConfirmModelRecord 是落库参数（校验在仓储事务里做，锁住行之后再判，避免 TOCTOU）。
type ConfirmModelRecord struct {
	Execution         *RepriceExecution
	OnboardingModelID int64
	OperatorID        int64
	RequestID         string
	Note              string
	At                time.Time
}

// CancelModelDetailRecord 是按明细取消的落库参数。
type CancelModelDetailRecord struct {
	OnboardingModelID int64
	OperatorID        int64
	RequestID         string
	Reason            string
	// ProductionConfirmed 必须为 true：TOP 没有生产平台状态数据，系统校验不了，
	// 所以只能由人明确勾选「已确认生产平台停用或已清理」，不勾不许提交。
	ProductionConfirmed bool
}

// ModelConfirmResult 是单行确认的结果。
type ModelConfirmResult struct {
	OnboardingModelID int64 `json:"onboarding_model_id,string"`
	LinkID            int64 `json:"link_id,string,omitempty"`
}

// ModelConfirmSkip 是批量确认里被跳过的一行（reason 是给人看的短句）。
type ModelConfirmSkip struct {
	OnboardingModelID int64  `json:"onboarding_model_id,string"`
	Reason            string `json:"reason"`
}

// BatchConfirmResult 是批量确认的响应：部分成功允许，不整体回滚。
type BatchConfirmResult struct {
	Succeeded []ModelConfirmResult `json:"succeeded"`
	Skipped   []ModelConfirmSkip   `json:"skipped"`
}

// ConfirmModel 确认开通**一个**明细（单模型确认）。
//
// 校验（缺一不可，全部在仓储事务内持锁完成）：
//  1. 明细存在，所属流程 kind=CUSTOMER、status=PROCESSING；
//  2. 当前操作人 = 该流程 CONFIG 节点办理人；
//  3. 明细 status=PENDING（OPENED → 已开通；CANCELED → 已取消）；
//  4. 资源与明细自洽（resource.standard_model_id 与明细一致）且已准入；
//  5. 客户区域与资源区域一致（不一致是数据异常，不静默修正）；
//  6. 该客户该模型当前没有 ACTIVE 绑定。
func (s *OnboardingService) ConfirmModel(ctx context.Context, onboardingModelID int64, note string, operatorID int64, requestID string, execution *RepriceExecution) (*ModelConfirmResult, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if onboardingModelID <= 0 {
		return nil, ErrOnboardingModelNotFound
	}
	if operatorID <= 0 {
		return nil, ErrOnboardingOperatorRequired
	}
	if execution != nil {
		execution.ActualBy = strings.TrimSpace(execution.ActualBy)
		if execution.ActualAt.IsZero() || execution.ActualAt.After(time.Now()) || execution.ActualBy == "" ||
			!execution.Adjusted || !execution.Notified || strings.TrimSpace(note) == "" {
			return nil, ErrRepriceExecution
		}
	}
	linkID, err := s.store.ConfirmOnboardingModel(ctx, ConfirmModelRecord{
		Execution:         execution,
		OnboardingModelID: onboardingModelID,
		OperatorID:        operatorID,
		RequestID:         requestID,
		Note:              strings.TrimSpace(note),
		At:                time.Now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	return &ModelConfirmResult{OnboardingModelID: onboardingModelID, LinkID: linkID}, nil
}

// CancelModelByDetail 按**明细**取消办理（不是按模型）。
//
// 为什么不能沿用 (flow_id, standard_model_id)：customer_onboarding_model 的唯一键是
// (flow_id, resource_id)，同一流程里同一模型可以有多条明细（选了不同来源），
// 按模型更新会一次取消多行——把别人的行也一起撤了。
func (s *OnboardingService) CancelModelByDetail(ctx context.Context, onboardingModelID int64, reason string, productionConfirmed bool, operatorID int64, requestID string) error {
	if err := s.available(); err != nil {
		return err
	}
	if onboardingModelID <= 0 {
		return ErrOnboardingModelNotFound
	}
	if operatorID <= 0 {
		return ErrOnboardingOperatorRequired
	}
	// 产品文档：「已实际配置但尚未接入的资源，取消办理前须确认生产平台相应停用或清理」。
	// TOP 没有生产平台状态数据 → 系统校验不了，只能把"须确认"做成硬门槛。
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrOnboardingReasonRequired
	}
	return s.store.CancelOnboardingModelDetail(ctx, CancelModelDetailRecord{
		OnboardingModelID:   onboardingModelID,
		OperatorID:          operatorID,
		RequestID:           requestID,
		Reason:              reason,
		ProductionConfirmed: productionConfirmed,
	})
}

// BatchConfirm 批量确认开通。
//
// 语义按设计 §4.4：
//   - 只处理明确传入的明细 id，不做"全选当前页"；
//   - 逐行调用 **同一个单模型确认实现**（不另写一套、也不调节点完成接口）；
//   - 每行独立事务，部分成功允许；重复 id 按首次出现去重，其余计入 skipped。
func (s *OnboardingService) BatchConfirm(ctx context.Context, onboardingModelIDs []int64, note string, operatorID int64, requestID string) (*BatchConfirmResult, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if operatorID <= 0 {
		return nil, ErrOnboardingOperatorRequired
	}
	result := &BatchConfirmResult{
		Succeeded: make([]ModelConfirmResult, 0, len(onboardingModelIDs)),
		Skipped:   make([]ModelConfirmSkip, 0),
	}
	if len(onboardingModelIDs) == 0 {
		return result, ErrOnboardingModelsRequired
	}
	seen := make(map[int64]bool, len(onboardingModelIDs))
	for _, id := range onboardingModelIDs {
		if id <= 0 {
			continue
		}
		if seen[id] {
			result.Skipped = append(result.Skipped, ModelConfirmSkip{OnboardingModelID: id, Reason: "重复提交"})
			continue
		}
		seen[id] = true
		confirmed, err := s.ConfirmModel(ctx, id, note, operatorID, requestID, nil)
		if err != nil {
			// 一行失败不影响其它行：把领域错误的原文当作 skipped 原因给前端直接展示。
			result.Skipped = append(result.Skipped, ModelConfirmSkip{OnboardingModelID: id, Reason: confirmSkipReason(err)})
			continue
		}
		result.Succeeded = append(result.Succeeded, *confirmed)
	}
	return result, nil
}

// confirmSkipReason 把领域错误翻成一句能直接给运营看的话。
//
// 不做 Exxx 前缀、不拼接技术细节：这个文案会原样出现在批量结果里。
func confirmSkipReason(err error) string {
	switch {
	case errors.Is(err, ErrOnboardingModelNotReady):
		return "生产配置未登记"
	case errors.Is(err, ErrOnboardingModelActive):
		return "该模型已有生效来源"
	case errors.Is(err, ErrOnboardingModelAlreadyOpened):
		return "该模型已开通"
	case errors.Is(err, ErrOnboardingModelCanceled):
		return "该模型已取消办理"
	case errors.Is(err, ErrOnboardingModelNotFound):
		return "开通明细不存在"
	case errors.Is(err, ErrOnboardingModelMismatch):
		return "明细的模型与资源不匹配"
	case errors.Is(err, ErrCustomerRegionMissing):
		return "客户未设置注册地区，请先在「维护主体资料」补填"
	case errors.Is(err, ErrOnboardingResourceRegionMissing):
		return "供应资源缺少部署地区"
	case errors.Is(err, ErrOnboardingRegionMismatch):
		return "客户区域与资源区域不一致"
	case errors.Is(err, ErrNotAssignee):
		return "当前用户不是该流程的办理人"
	default:
		return fmt.Sprintf("确认失败：%v", err)
	}
}
