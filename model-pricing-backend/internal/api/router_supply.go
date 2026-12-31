package api

import (
	"context"
	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
	"net/http"
	"slices"
	"time"
)

type SupplyModelWriter interface {
	Create(context.Context, supply.WriteMeta, supply.ModelData) (*supply.StandardModel, error)
	Update(context.Context, supply.WriteMeta, string, uint64, supply.ModelData) (*supply.StandardModel, error)
	Verify(context.Context, supply.WriteMeta, string, uint64, string) (*supply.StandardModel, error)
}
type SupplyManualModelWriter interface {
	SaveManual(context.Context, supply.WriteMeta, string, uint64, supply.ModelData) (*supply.StandardModel, error)
}

// SupplyModelClueWriter 记录运营提交的「补充资料线索」。
// 线索只落可回查记录，不改模型有效事实（采集/核验环节再消费）。
type SupplyModelClueWriter interface {
	Append(ctx context.Context, modelID, actorID, scope string, links []string, note, requestID string) error
}
type SupplyNoticeWriter interface {
	MarkRead(context.Context, supply.WriteMeta, string) (*supply.NoticeReadReceipt, error)
}
type SupplyPlanExecutor interface {
	Execute(context.Context, supply.WriteMeta, string, uint64, bool, string) (*supply.PlanExecutionResult, error)
}
type SupplyResourceAdmitter interface {
	Admit(context.Context, supply.WriteMeta, supply.ResourceAdmissionCommand) (*supply.Resource, error)
}
type SupplyResourceConfigBinder interface {
	BindFormalConfig(context.Context, supply.WriteMeta, supply.ResourceConfigBindingCommand) (*supply.ResourceConfigBindingChange, error)
}
type SupplyResourceReportReader interface {
	List(context.Context, string, string, int, int) (*supply.ResourceReportPage, error)
	Get(context.Context, string, string, string) (*supply.ResourceReportDetail, error)
	OpenFile(context.Context, string, string, string, string) (*supply.ResourceReportFileContent, error)
}
type SupplyFormalConfigWriter interface {
	Create(context.Context, supply.WriteMeta, string, supply.FormalConfigInput) (*supply.FormalConfigView, error)
	Update(context.Context, supply.WriteMeta, string, string, uint64, supply.FormalConfigInput) (*supply.FormalConfigView, error)
	Disable(context.Context, supply.WriteMeta, string, string, uint64) (*supply.FormalConfigView, error)
}
type SupplyFormalConfigReader interface {
	List(context.Context, string) ([]*supply.FormalConfigView, error)
}
type SupplyF12Reader interface {
	ListContracts(context.Context, supply.F12ContractQuery) (*supply.F12ContractPage, error)
	ListCredits(context.Context, supply.F12CreditQuery) (*supply.F12CreditPage, error)
}
type SupplyF12ReadinessReader interface {
	Get(context.Context, supply.F12ReadinessRequest) (*supply.F12ReadinessSnapshot, error)
}
type SupplyF12Writer interface {
	CreateContract(context.Context, supply.WriteMeta, supply.F12ContractWriteCommand) (*supply.F12ContractVersion, error)
	ReviseContract(context.Context, supply.WriteMeta, string, uint64, supply.F12ContractWriteCommand) (*supply.F12ContractVersion, error)
	ArchiveContract(context.Context, supply.WriteMeta, string, uint64, supply.F12ContractArchiveCommand) (*supply.F12ContractVersion, error)
	AddCreditVersion(context.Context, supply.WriteMeta, uint64, supply.F12CreditWriteCommand) (*supply.F12CreditVersion, error)
	// ArchiveCreditVersion 作废当前最新版授信（需求 10）：只改状态，不追加版本。
	ArchiveCreditVersion(context.Context, supply.WriteMeta, string, uint64, supply.F12CreditArchiveCommand) (*supply.F12CreditVersion, error)
}
type SupplyF12AttachmentService interface {
	Upload(context.Context, supply.WriteMeta, supply.F12AttachmentUploadCommand) (*supply.F12AttachmentMetadata, error)
	Download(context.Context, string, string, string, string, string) (*supply.F12AttachmentContent, error)
}
type SupplySupplierMergePreviewReader interface {
	Preview(context.Context, string, string) (*supply.SupplierMergePreview, error)
}
type SupplySupplierWriter interface {
	Create(context.Context, supply.WriteMeta, supply.SupplierData) (*supply.Supplier, error)
	Update(context.Context, supply.WriteMeta, string, uint64, supply.SupplierData) (*supply.Supplier, error)
	UpdateProfile(context.Context, supply.WriteMeta, string, uint64, supply.SupplierData, *string) (*supply.Supplier, error)
	// ChangeBuyer 变更归属采购人：只追加 assignment_log 流水，不覆盖历史。
	ChangeBuyer(context.Context, supply.WriteMeta, string, string) (*supply.Supplier, error)
}
type SupplyDeps struct {
	BSSAgent             config.BSSAgent
	PlanWriter           SupplyPlanWriter
	PricePlanWriter      SupplyPricePlanWriter
	PlanExecutor         SupplyPlanExecutor
	ResourceAdmitter     SupplyResourceAdmitter
	ResourceConfirmation *supplypg.ResourceConfirmation
	ResourceStages       SupplyResourceStages
	ResourceConfigBinder SupplyResourceConfigBinder
	ApprovedPriceWriter  SupplyApprovedPriceWriter
	ResourceWorkflow     SupplyResourceWorkflowReader
	ResourceEvidence     SupplyResourceEvidenceWriter
	ResourceReports      SupplyResourceReportReader
	// PerformanceReports 取平台出具的「压测报告」原件（xlsx）。
	// 与 ResourceReports 分开：前者返回我们自己的摘要，后者是平台原件。
	PerformanceReports PerformanceReportReader
	ReportEmbedder     ReportEmbedder
	// TestPlatformBaseURL 是 llm-inspector 的对外地址，用于拼「查看平台任务」链接。
	TestPlatformBaseURL        string
	FormalConfigs              SupplyFormalConfigWriter
	FormalConfigReader         SupplyFormalConfigReader
	F12Reader                  SupplyF12Reader
	F12Readiness               SupplyF12ReadinessReader
	F12Writer                  SupplyF12Writer
	F12Attachments             SupplyF12AttachmentService
	SupplierWriter             SupplySupplierWriter
	SupplierReader             *supply.SupplierReader
	SupplierTestConfigs        *supply.SupplierTestConfigService
	SupplierPlatformServices   *SupplierPlatformService
	SubjectPlatformAccounts    *SubjectPlatformAccountService
	SupplierQualificationFiles *supply.SupplierQualificationService
	SupplierMergePreviewReader SupplySupplierMergePreviewReader
	// AccessConfig 读取「供应商申报配置」（只读视图）。
	AccessConfig SupplyAccessConfigReader
	Reader       *supply.ModelReader
	Writer       SupplyModelWriter
	// ModelClues 记录「补充资料线索」（详情页运营补充官方链接/说明）。
	ModelClues       SupplyModelClueWriter
	IdemStore        middleware.IdempotencyStore
	Resources        *supply.ResourceReader
	Notices          *supply.NoticeReader
	NoticeWriter     SupplyNoticeWriter
	Plans            *supply.PlanReader
	SourceOperations *supply.SourceOperationReader
	// 0.4.5 需求 2.1 / 2.3：内部「新增供应商」一并开户与企业证明查阅依赖。
	AuthService     *auth.Service
	OTP             *auth.OTPService
	SupplierAccount *SupplierAccountService
	UploadDir       string
	Objects         *supplyfiles.COSObjectStore
}
type SupplyPlanWriter interface {
	Create(context.Context, supply.WriteMeta, string, uint64, string, time.Time) (*supply.ResourcePlan, error)
	Revise(context.Context, supply.WriteMeta, string, uint64, time.Time) (*supply.ResourcePlan, error)
	Cancel(context.Context, supply.WriteMeta, string, uint64) (*supply.ResourcePlan, error)
}
type SupplyPricePlanWriter interface {
	CreatePriceChange(context.Context, supply.WriteMeta, string, uint64, string, string, string, time.Time) (*supply.ResourcePlan, error)
	RevisePriceChange(context.Context, supply.WriteMeta, string, uint64, string, string, string, time.Time) (*supply.ResourcePlan, error)
}

// RegisterSupplyRoutes is A's integration entry point. The public assembler passes an
// /api/internal group with AuthN and RequestID; this function also enforces internal staff identity.
// It deliberately does not attach legacy role permissions or owner read scopes.
func RegisterSupplyRoutes(internal *gin.RouterGroup, deps SupplyDeps) {
	mountSupplyRoutes(internal, deps, nil)
}

func mountSupplyRoutes(internal *gin.RouterGroup, deps SupplyDeps, accessLines *resourceAccessLineHandler) {
	group := internal.Group("/standard-models")
	group.Use(requireSupplyInternalStaff)
	manualWriter, _ := deps.Writer.(SupplyManualModelWriter)
	h := &supplyModelHandler{reader: deps.Reader, writer: deps.Writer, manualWriter: manualWriter, operations: deps.SourceOperations, clues: deps.ModelClues}
	group.GET("", h.list)
	group.GET("/filter-options", h.options)
	group.GET("/operations", h.modelOperations)
	group.GET("/:id/operations", h.modelOperations)
	group.GET("/:id/operations/:operationId", h.modelOperation)
	group.GET("/:id/versions", h.versions)
	group.GET("/:id/resource-operations", h.sourceOperations)
	group.GET("/:id/resource-operations/options", h.sourceOperationOptions)
	group.GET("/:id", h.get)
	var idem gin.HandlerFunc
	// idemCommand 给新增接口用：biz_key 里带上客户端幂等键，**不做**跨请求的"同 body 语义去重"。
	//
	// 2026-11-24 产品口径：新增不再按请求体内容判重（那条规则会静默回放上一次的响应，
	// 表现为"提示保存成功、库里没新行、操作记录也没有"）。重复只由「厂商 + 官方 Model ID」
	// 的唯一约束 + 入口预检负责。Idempotency-Key 只保留"同一次点击的重试不重复执行"。
	var idemCommand gin.HandlerFunc
	if deps.IdemStore == nil {
		idem = func(c *gin.Context) { supplyHTTPError(c, supply.ErrDependencyUnavailable); c.Abort() }
		idemCommand = idem
	} else {
		idem = middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey)
		idemCommand = middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey)
	}
	group.POST("", idemCommand, h.create)
	group.PUT("/:id", idem, h.update)
	group.POST("/manual-completion", idemCommand, h.manualCreate)
	group.PUT("/:id/manual-completion", idem, h.manualUpdate)
	// 补充资料线索：只落可回查记录，不改模型有效事实。
	if deps.ModelClues != nil {
		group.POST("/:id/clues", idem, h.createClue)
	}
	group.POST("/:id/verify", idem, h.verify)
	resources := internal.Group("/resources")
	resources.Use(requireSupplyInternalStaff)
	rh := &supplyResourceHandler{reader: deps.Resources}
	resources.GET("", rh.list)
	resources.GET("/filter-options", rh.options)
	resources.GET("/:id", rh.get)
	resources.GET("/:id/config-group", rh.configGroup)
	// 供方准入来源（只读）：两段式接口配置弹窗的上段数据。
	if deps.AccessConfig != nil {
		resources.GET("/:id/access-config", (&supplyAccessConfigHandler{reader: deps.AccessConfig}).get)
		// 准入 Key 明文复制：仅技术办理人，专用接口，不进普通响应。
		resources.GET("/:id/access-key", (&supplyAccessConfigHandler{reader: deps.AccessConfig}).accessKey)
	}
	rph := &supplyResourceReportHandler{reader: deps.ResourceReports}
	resources.GET("/:id/test-reports", rph.list)
	resources.GET("/:id/uploaded-reports", rph.uploaded)
	resources.POST("/:id/test-reports", idem, rph.upload)
	resources.GET("/:id/test-reports/:reportId", rph.get)
	embed := &reportEmbedHandler{linker: deps.PerformanceReports, embedder: deps.ReportEmbedder}
	resources.POST("/:id/test-jobs/:testJobId/embed-ticket", embed.create)
	internal.POST("/submissions/:id/rows/:rowId/test-jobs/:testJobId/embed-ticket", requireSupplyInternalStaff, embed.create)
	resources.GET("/:id/test-reports/:reportId/files/:fileId", rph.file)
	// 压测报告原件（平台 performance-report.xlsx）：实时向平台取，不落我方库。
	prh := &performanceReportHandler{reader: deps.PerformanceReports}
	if deps.PerformanceReports != nil {
		resources.GET("/:id/test-reports/:reportId/performance-report", prh.download)
		resources.GET("/:id/test-reports/:reportId/platform-link",
			(&performanceReportLinkHandler{linker: deps.PerformanceReports, platformBaseURL: deps.TestPlatformBaseURL}).link)
	}
	rwh := &supplyResourceOperationHandler{admitter: deps.ResourceAdmitter, confirmation: deps.ResourceConfirmation, binder: deps.ResourceConfigBinder}
	resources.POST("/:id/admit", requireInternalTaskHandler, idem, rwh.admit)
	resources.PUT("/:id/formal-config", idem, rwh.bindFormalConfig)
	resources.GET("/:id/workflow-actions", resourceWorkflowHandler(deps.ResourceWorkflow))
	resources.POST("/:id/apply-approved-price", requireInternalTaskHandler, idem, (&supplyApprovedPriceHandler{writer: deps.ApprovedPriceWriter}).apply)
	resources.POST("/:id/refresh-test-evidence", idem, refreshResourceEvidenceHandler(deps.ResourceEvidence))
	suppliers := internal.Group("/suppliers")
	suppliers.Use(requireSupplyInternalStaff)
	suppliers.GET("/:id/operations", h.supplierOperations)
	fch := &supplyFormalConfigHandler{writer: deps.FormalConfigs, reader: deps.FormalConfigReader, binder: deps.ResourceConfigBinder, accessLines: accessLines, admission: rwh}
	suppliers.GET("/:id/formal-configs", fch.list)
	suppliers.POST("/:id/formal-configs", idem, fch.create)
	suppliers.PUT("/:id/formal-configs/:configId", idem, fch.update)
	suppliers.DELETE("/:id/formal-configs/:configId", idem, fch.disable)
	if deps.SupplierPlatformServices != nil {
		psh := &platformServiceHandler{svc: deps.SupplierPlatformServices}
		suppliers.GET("/:id/platform-services", psh.list)
		suppliers.POST("/:id/platform-services", idem, psh.create)
		suppliers.POST("/:id/platform-services/:serviceId/confirm", idem, psh.confirm)
		suppliers.DELETE("/:id/platform-services/:serviceId", idem, psh.remove)
	}
	if deps.SubjectPlatformAccounts != nil {
		pah := &subjectPlatformAccountHandler{svc: deps.SubjectPlatformAccounts, subjectType: supplypg.PlatformAccountSubjectSupplier}
		suppliers.GET("/:id/platform-accounts", pah.list)
		suppliers.PUT("/:id/platform-accounts", idem, pah.save)
	}
	supplierEntities := internal.Group("/supplier-entities")
	supplierEntities.Use(requireSupplyInternalStaff)
	seh := &supplySupplierHandler{writer: deps.SupplierWriter, reader: deps.SupplierReader, qualificationFiles: deps.SupplierQualificationFiles}
	testConfigHandler := &supplySupplierTestConfigHandler{service: deps.SupplierTestConfigs}
	supplierEntities.GET("", seh.list)
	supplierEntities.GET("/:id", seh.get)
	supplierEntities.POST("/:id/resource-actions", idem, resourceBatchHandler(deps.ResourceStages))
	supplierEntities.GET("/:id/test-config", testConfigHandler.get)
	supplierEntities.PUT("/:id/test-config", idem, testConfigHandler.save)
	supplierEntities.GET("/:id/qualifications", seh.qualifications)
	supplierEntities.POST("/:id/qualifications", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, supplierQualificationRequestMaxBytes)
		c.Next()
	}, idem, seh.uploadQualification)
	supplierEntities.PUT("/:id/qualifications/:qualificationId", idem, seh.updateQualification)
	supplierEntities.GET("/:id/qualifications/:qualificationId/file", seh.qualificationFile)
	// 0.4.5 需求 2.3：内部人员只读查看/下载供应商全部企业证明（与门户同源，按上传时间倒序）。
	if deps.SupplierAccount != nil {
		supplierEntities.GET("/:id/licenses", InternalListSupplierLicensesHandler(deps.SupplierAccount))
		supplierEntities.GET("/:id/licenses/:licenseId/file", InternalDownloadSupplierLicenseHandler(deps.SupplierAccount, deps.UploadDir, deps.Objects))
	}
	mergePreview := &supplySupplierMergePreviewHandler{reader: deps.SupplierMergePreviewReader}
	supplierEntities.POST("/:id/merge-preview", mergePreview.preview)
	// 0.4.5 需求 2.1：内部新增供应商取消「只建档不开户」，改为经授权一并开户 + 发码。
	if deps.OTP != nil {
		supplierEntities.POST("/otp/send", InternalSupplierOnboardOTPHandler(deps.OTP))
	}
	if deps.AuthService != nil {
		supplierEntities.POST("", idem, InternalSupplierOnboardHandler(deps.AuthService, deps.UploadDir, deps.Objects))
	} else {
		supplierEntities.POST("", idem, seh.create)
	}
	supplierEntities.PUT("/:id", idem, seh.update)
	// 归属采购人变更（v2 任务 06）：写接口，必须有幂等键；权限在 handler 里收敛到 LEADER。
	supplierEntities.POST("/:id/buyer", idem, seh.changeBuyer)
	contracts := internal.Group("/contracts")
	contracts.Use(requireSupplyInternalStaff)
	f12h := &supplyF12ReadHandler{reader: deps.F12Reader}
	f12w := &supplyF12WriteHandler{writer: deps.F12Writer}
	contracts.GET("", f12h.contracts)
	contracts.POST("", idem, f12w.createContract)
	contracts.POST("/:contractKey/versions", idem, f12w.reviseContract)
	contracts.POST("/:contractKey/archive", idem, f12w.archiveContract)
	credits := internal.Group("/credits")
	credits.Use(requireSupplyInternalStaff)
	credits.GET("", f12h.credits)
	credits.POST("", idem, f12w.addCreditVersion)
	// 需求 10：作废当前最新版授信。注册在同组，复用现有 F12Writer 依赖，不新增接线。
	credits.POST("/:id/archive", idem, f12w.archiveCredit)
	f12 := internal.Group("/f12")
	f12.Use(requireSupplyInternalStaff)
	f12.GET("/readiness", (&supplyF12ReadinessHandler{reader: deps.F12Readiness}).get)
	f12Attachments := internal.Group("/f12/attachments")
	f12Attachments.Use(requireSupplyInternalStaff)
	f12ah := &supplyF12AttachmentHandler{service: deps.F12Attachments}
	// 同一文件可分别用于不同平台的资料。仅重放同一次上传，避免新记录引用其他资料的附件。
	f12Attachments.POST("", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, f12AttachmentRequestMaxBytes)
		c.Next()
	}, idemCommand, f12ah.upload)
	// file_id 现在是 path 式 key（contracts/YYYY/MM/<hex>.<ext>），含斜杠；
	// :fileID 只能匹配单段，会 404 在路由层。用 *fileID 兜住整段，handler 里去掉前导 "/"。
	f12Attachments.GET("/*fileID", f12ah.download)
	notices := internal.Group("/notices")
	notices.Use(requireSupplyInternalStaff)
	nh := &supplyNoticeHandler{reader: deps.Notices, writer: deps.NoticeWriter}
	notices.GET("", nh.listCurrent)
	notices.GET("/read-states", nh.listPeople)
	notices.GET("/:id", nh.get)
	notices.POST("/:id/read", idem, nh.markRead)
	plans := internal.Group("/plans")
	plans.Use(requireSupplyInternalStaff)
	ph := &supplyPlanHandler{reader: deps.Plans}
	plans.GET("", ph.list)
	plans.GET("/:id", ph.get)
	pw := &supplyPlanWriteHandler{writer: deps.PlanWriter}
	plans.POST("", idem, pw.create)
	plans.PUT("/:id", idem, pw.revise)
	plans.POST("/:id/cancel", idem, pw.cancel)
	pricePlans := &supplyPricePlanWriteHandler{writer: deps.PricePlanWriter}
	plans.POST("/price-change", idem, pricePlans.create)
	plans.PUT("/:id/price-change", idem, pricePlans.revise)
	pe := &supplyPlanExecutionHandler{executor: deps.PlanExecutor}
	plans.POST("/:id/execute", idem, pe.execute)
}

func requireSupplyInternalStaff(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		c.Abort()
		return
	}
	if op.PortalType != "INTERNAL" || op.OperatorType != "STAFF" || op.StaffID <= 0 {
		response.Error(c, apperr.ErrForbidden)
		c.Abort()
		return
	}
	c.Next()
}

func internalSuperAdmin(op *middleware.Operator) bool {
	return op != nil && (slices.Contains(op.Roles, perm.RoleLeader) || slices.Contains(op.Roles, "PLATFORM_ADMIN"))
}

func requireInternalSuperAdmin(c *gin.Context) {
	if !internalSuperAdmin(middleware.OperatorFrom(c)) {
		response.Error(c, apperr.ErrForbidden)
		c.Abort()
		return
	}
	c.Next()
}

func requireInternalTaskHandler(c *gin.Context) {
	if internalSuperAdmin(middleware.OperatorFrom(c)) {
		response.Error(c, apperr.ErrForbidden)
		c.Abort()
		return
	}
	requireSupplyInternalStaff(c)
}

// registerSupplyRoutes is the entry called by the main branch public assembler.
// The A handlers above require concrete target-schema stores and shared services.
// Keep registration closed until those adapters are supplied through Deps;
// do not wire nil stores or silently fall back to the legacy schema.
func registerSupplyRoutes(g *gin.RouterGroup, protected *gin.RouterGroup, portal string, deps Deps) {
	if portal != "internal" || protected == nil || deps.SupplyRoutes == nil {
		return
	}
	supplyDeps := *deps.SupplyRoutes
	if supplyDeps.AuthService == nil {
		supplyDeps.AuthService = deps.AuthService
	}
	if supplyDeps.OTP == nil {
		supplyDeps.OTP = deps.OTP
	}
	if supplyDeps.SupplierAccount == nil {
		supplyDeps.SupplierAccount = deps.SupplierAccount
	}
	if supplyDeps.UploadDir == "" {
		supplyDeps.UploadDir = deps.UploadDir
	}
	if supplyDeps.Objects == nil {
		supplyDeps.Objects = deps.Objects
	}
	mountSupplyRoutes(protected, supplyDeps, deps.ResourceAccessLines)
}
