package api

import (
	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/perm"
)

// registerTradeRoutes 注册 C（客户 / 报价 / 留痕）的路由。
//
// 归属 C 的路径（新增一律写在本文件，不要改 router.go）：
//   - /api/internal/customers*         客户创建 / 详情 / 销售归属
//   - /api/internal/customer-links*    客户开通 / 状态 / 配置历史
//   - /api/internal/quotes*            报价 / 毛利 / 版本 / 导出
//   - /api/internal/operation-logs*    操作记录（按 entityType/entityId）
//   - /api/internal/assignments*       绑定变更（销售/采购/办理人）
//
// 说明：旧的 /customers、/customer-quotes 仍留在 router.go（遗留路由），迁移时再搬过来。
func registerTradeRoutes(g *gin.RouterGroup, protected *gin.RouterGroup, portal string, deps Deps) {
	if portal != "internal" {
		return
	}
	registerOpsAlertRoutes(protected, deps.OpsAlerts, deps.IdemStore)

	// F0 工作台：统一收件箱 + 人员选择 + 操作记录 + 公告已读。
	if deps.WorkbenchInboxSvc != nil {
		wh := NewWorkbenchInboxHandler(deps.WorkbenchInboxSvc)
		protected.GET("/workbench/inbox", wh.Inbox)
		protected.GET("/workbench/people", wh.People)
		protected.GET("/workbench/operations", wh.Operations)
		protected.GET("/workbench/operations/options", wh.OperationOptions)
		protected.POST("/workbench/notices/:id/read",
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			wh.MarkNoticeRead,
		)
	}

	// 客户「接入模型」绑定（G4 地基，迁移 000049）：
	//   - 读投影给客户详情「接入模型」Tab；
	//   - 建绑定在开通完成时被内部调用，同时也开放手工登记（排障/补录）；
	//   - 状态动作（禁用/恢复/确认停用）必须带 expected_revision。
	// 权限沿用客户域口径：读 M8:V、写 M8:E，不新造权限码。
	if deps.CustomerResourceLinkSvc != nil {
		rlh := NewCustomerResourceLinkHandler(deps.CustomerResourceLinkSvc)
		protected.GET("/customers/:id/resource-links",
			middleware.RequirePerm(perm.M8View),
			rlh.ListCustomerResourceLinks,
		)
		// 需求 08：手工补录收紧到 **M8:A（领导/技术）**。
		// 它不校验开通流程与办理人，任何持 M8:E 的人都能直接建一条 ACTIVE 绑定、
		// 绕过"技术办理 → 配置完成 → 确认开通"这条链（设计 §10.2）。
		// 建出来的绑定会打 manual_entry 标记，列表上显示「手工补录」。
		protected.POST("/resource-links",
			middleware.RequirePerm(perm.M8Approve),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			rlh.CreateResourceLink,
		)
		// 需求 09：重新报价上下文（只读）。挂 M8:V，数据域按「改按责任」判（越域 403）。
		protected.GET("/resource-links/:linkId/reprice-context",
			middleware.RequirePerm(perm.M8View),
			rlh.RepriceContext,
		)
		protected.POST("/resource-links/:id/actions",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			rlh.ActResourceLink,
		)
	}

	// 客户创建与基础档案（G4-B1）：此前 customer_profile / legal_subject 只有读路径，
	// 「完整开通」没有对象可挂。写接口必须幂等；读接口走数据域过滤。
	if deps.CustomerRegistrySvc != nil {
		crh := NewCustomerRegistryHandler(deps.CustomerRegistrySvc)
		protected.POST("/customers",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			crh.CreateCustomer,
		)
		protected.GET("/customers/:id",
			middleware.RequirePerm(perm.M8View),
			crh.GetCustomerProfile,
		)
		// 主体资料维护（联系人 / 税率 / 网关用户名 / 备注）。
		protected.PUT("/customers/:id/profile",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			crh.UpdateCustomerProfile,
		)
		// 0.4.5 PRD 3.8：仅超级管理员可在客户档案指定或更换责任人（不转移已有待办）。
		protected.PUT("/customers/:id/owner",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			crh.ChangeCustomerOwner,
		)
	}
	// 0.4.5 需求 3.2：客户四平台多账号关联（TokenHub 国内/国外、TokenMall、SuperToken）。
	if deps.SupplyRoutes != nil && deps.SupplyRoutes.SubjectPlatformAccounts != nil {
		cpah := &subjectPlatformAccountHandler{svc: deps.SupplyRoutes.SubjectPlatformAccounts, subjectType: supplypg.PlatformAccountSubjectCustomer}
		protected.GET("/customers/:id/platform-accounts",
			middleware.RequirePerm(perm.M8View),
			cpah.list,
		)
		protected.PUT("/customers/:id/platform-accounts",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			cpah.save,
		)
	}

	// 客户开通流程（G4-B2）：发起开通 / 读进度 / 完成节点。
	// 客户侧独立实现（路线 B）：只共用 onboarding_flow / onboarding_node 表结构与审计写法，
	// 供应商流程代码一行不动。
	if deps.CustomerOnboardingSvc != nil {
		coh := NewCustomerOnboardingHandler(deps.CustomerOnboardingSvc)
		protected.POST("/customers/:id/onboarding",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.StartOnboarding,
		)
		protected.POST("/customers/:id/onboarding/models",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.AddOnboardingModels,
		)
		// 取消办理（15-ux §79）：只撤本次开通里还没开通的模型，并留原因。
		// 独立入口而不是靠「确认开通时少勾选」——那条要等下一次提交才能生效。
		protected.POST("/customers/:id/onboarding/models/:modelId/cancel",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.CancelOnboardingModel,
		)
		// 兜底：审批已派活但历史客户没有流程时，按待办责任人补建（000063 之前的单）。
		protected.POST("/customers/:id/onboarding/ensure",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.EnsureOnboardingFlow,
		)
		protected.GET("/customers/:id/onboarding",
			middleware.RequirePerm(perm.M8View),
			coh.GetOnboarding,
		)
		// 需求 08：单模型确认与按明细取消。
		// 路径参数是 **customer_onboarding_model.id**（明细 id），不是标准模型 id——
		// 同一流程里同一模型可以有多条明细（不同供货来源），按模型定位会误伤。
		protected.POST("/customer-onboarding/models/:onboardingModelId/confirm",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.ConfirmOnboardingModel,
		)
		// 取消必须带 production_confirmed=true（已确认生产平台停用或已清理）+ 原因。
		protected.POST("/customer-onboarding/models/:onboardingModelId/cancel",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.CancelOnboardingModelByDetail,
		)
		// 批量确认：不能写成 /models/batch-confirm——gin 同一路径段不能既注册静态段
		// 又注册参数段（会 panic），所以单开一个前缀。
		protected.POST("/customer-onboarding/batch-confirm",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.BatchConfirmOnboardingModels,
		)
		protected.POST("/customer-nodes/:id/complete",
			middleware.RequirePerm(perm.M8Edit),
			middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
			coh.CompleteCustomerNode,
		)
	}

	// 客户操作记录（B3a）：operation_log 的双实体时间线（customer_profile + onboarding_flow）。
	// 需要两个依赖：RegistryService 做 404/403 判定（与客户档案同口径），
	// CustomerWorkspaceRuntime 做只读查询。任一为 nil 就不挂载。
	if deps.CustomerRegistrySvc != nil && deps.CustomerWorkspace != nil {
		olh := NewCustomerOperationLogHandler(deps.CustomerRegistrySvc, deps.CustomerWorkspace)
		protected.GET("/customers/:id/operation-logs",
			middleware.RequirePerm(perm.M8View),
			olh.ListCustomerOperationLogs,
		)
	}

	// 新路由加在这里。
}
