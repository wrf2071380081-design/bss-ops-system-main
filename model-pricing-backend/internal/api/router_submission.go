package api

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

// TestJobStarter 是测试平台发起端口（domain/testplatform.Service 实现）。
type TestJobStarter interface {
	Start(context.Context, tpdomain.CreateCommand) (*tpdomain.StartResult, error)
}

// ResourceTestTarget is an authorized server-side platform target for retests.
// SealedAPIKey is a server-side credential and is never returned to the browser.
type ResourceTestTarget struct {
	Model, BaseURL, SealedAPIKey, SupplierID, SupplierName string
	TargetFingerprint                                      string
	OriginRowID                                            int64
	// TargetSource 标明目标取自哪一档（ROW_SNAPSHOT / CONFIG_GROUP / OPERATOR_FALLBACK）。
	// 只有前两档与申报行指纹同源，成对证据才判得成 valid（任务 21 §2.1）。
	TargetSource string
	// Protocols 是该资源所挂配置组选中的接口协议（000087）。
	// 空 = 不传 probes，沿用平台默认 —— 与供应商侧**同一条口径**，
	// 否则内部补测会按平台默认探 3 条，而供应商只勾了 2 条，两边证据对不上。
	Protocols []tpdomain.Protocol
}

// ResourceTestTargetLoader verifies the authenticated current handler, then
// loads the platform target without accepting a client-side identity or Key.
type ResourceTestTargetLoader interface {
	TestTarget(ctx context.Context, actorID, resourceID string) (*ResourceTestTarget, error)
	AttachConnectivity(ctx context.Context, resourceID string, rowID int64, jobID string) error
}

// TestCallbackReceiver 是测试平台回调接收端口（infra/testplatform.Receiver 实现）。
// body 必须是原始字节：签名按原文计算。
type TestCallbackReceiver interface {
	Receive(ctx context.Context, body []byte, signature string) (duplicate bool, err error)
}

// registerOpenCallbacks 注册开放接口的扩展回调（B：测试平台对接）。
// 注意：这里是 /api/open 组，**不经过 AuthN**；回调必须自行验签（X-Signature + event_id 幂等）。
// 归属 B 的路径：
//   - /api/open/test-callback       测试平台终态回调
func registerOpenCallbacks(g *gin.RouterGroup, deps Deps) {
	// 回调是"轮询为主、回调为辅"里的加速件（Q11）：未配置 webhook secret 时不注册，
	// 轮询仍能把结果收回，接口保持不可见而不是返回 500。
	if deps.TestCallbacks != nil {
		g.POST("/test-callback", (&testCallbackHandler{receiver: deps.TestCallbacks}).receive)
	}
}

// testCallbackHandler 接收平台终态回调。
// 这是 /api/open 组，**没有 AuthN**，唯一凭据就是 X-Signature 签名。
type testCallbackHandler struct{ receiver TestCallbackReceiver }

func (h *testCallbackHandler) receive(c *gin.Context) {
	// 上限 1MiB：与平台请求体上限一致，避免内存被撑爆。
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil || len(body) == 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体不可读", 400))
		return
	}
	duplicate, err := h.receiver.Receive(c.Request.Context(), body, c.GetHeader("X-Signature"))
	switch {
	case err == nil:
		// 平台只要求 2xx；重复投递也回 2xx（at-least-once 语义）。
		response.Success(c, gin.H{"duplicate": duplicate})
	case errors.Is(err, tpdomain.ErrSignature):
		response.Error(c, apperr.New(apperr.ErrUnauthorized.Code, "回调验签未通过", 401))
	case errors.Is(err, tpdomain.ErrInvalidCommand):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "回调内容不合法", 400))
	case errors.Is(err, tpdomain.ErrNotFound):
		response.Error(c, apperr.New(apperr.ErrNotFound.Code, "回调对应任务不存在", 404))
	default:
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "回调处理失败", 500))
	}
}

// registerSubmissionRoutes 注册 B（申报 / 办理 / 测试）的路由。
//
// 归属 B 的路径（新增一律写在本文件，不要改 router.go）：
//   - /api/supplier/submissions*       申报（多行/草稿/提交/撤回/版本/参与测试）
//   - /api/supplier/test-jobs*         测试触发 / 进度
//   - /api/internal/submissions*       办理台账 / 详情 / 登记接入
//   - /api/internal/flows*             办理流程与节点（办理人）
//
// 说明：旧的供应商报价 /quotes* 仍留在 router.go（遗留路由），迁移时再搬过来。
func registerSubmissionRoutes(g *gin.RouterGroup, protected *gin.RouterGroup, portal string, deps Deps) {
	if portal != "internal" && portal != "supplier" {
		return
	}
	// 供应商门户：申报正式接口（B-1）。写接口一律挂幂等（红线）。
	// 注意：原 supply_chain.go 里的简化版 POST /submissions 已删除，
	// 同路径重复注册会让 gin 启动 panic。
	if portal == "supplier" && deps.SupplierSubmissions != nil && deps.IdemStore != nil {
		registerSupplierSubmissionRoutes(protected, deps, middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey))
	}
	// 接口协议目录（000087，任务 23）：供应商侧要它渲染配置组的勾选项，
	// 内部侧要它核对「供应商到底能选什么」。同一份数据、同一条降级口径。
	// 不依赖 SupplierTestConfigGroups：目录是只读元数据，即使配置组服务没装配，
	// 也应当能读出来（否则页面连"能不能选协议"都判断不了）。
	if deps.ProtocolCatalog != nil {
		protocols := NewTestPlatformProtocolHandler(deps.ProtocolCatalog)
		switch portal {
		case "supplier":
			protected.GET("/test-config-groups/protocols", protocols.listSupplier)
		case "internal":
			// 只读元数据，挂「模型管理·查看」：它不泄露供应商凭据、也不改任何状态。
			protected.GET("/test-platform/protocols", middleware.RequirePerm(perm.M1View), protocols.listInternal)
		}
	}
	// 供应商门户：主体级测试凭据（000046）。已被上面的多组取代，仅为兼容保留：
	// 老页面/老调用方仍可读写，但**新代码不应再按 supplier_id 取凭据**。
	if portal == "supplier" && deps.SupplierCredentials != nil && deps.IdemStore != nil {
		registerSupplierCredentialRoutes(protected, deps, middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey))
	}
	// 供应商门户：模型管理列表（2026-10-28）。
	// 走 supplypg 的窄查询（resource + 最近报告），不碰 A 线 ReadStore
	// 那套「buyer_id 非空 + facts 对齐」的严格契约。
	if portal == "supplier" && deps.SupplierModels != nil {
		registerSupplierModelRoutes(protected, deps.SupplierModels)
	}
	// 供应商门户：采购计费明细（系数 + 价格表）。只读，隔离靠登录态 supplier_id。
	// 依赖缺一就不挂载（同既有纪律：没接能力就不暴露）。
	if portal == "supplier" && deps.CommercialBasis != nil {
		protected.GET("/models/:id/procurement-basis", deps.CommercialBasis.SupplierProcurementBasisHandler)
	}
	// 一期只开放内部触发：供应商侧自助发起要等申报多行（M3）。
	if portal == "internal" {
		if deps.ResourceAccessLines != nil && deps.IdemStore != nil {
			lines := protected.Group("/resources/:id/access-lines", requireSupplyInternalStaff)
			lines.GET("", deps.ResourceAccessLines.list)
			lines.GET("/tests/:jobId", deps.ResourceAccessLines.testStatus)
			lines.POST("/tests", middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey), deps.ResourceAccessLines.startTest)
			lines.POST("", middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey), deps.ResourceAccessLines.save)
			lines.PATCH("/:lineId", middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey), deps.ResourceAccessLines.update)
			lines.PUT("/:lineId/supply", middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey), deps.ResourceAccessLines.setSupply)
			lines.POST("/:lineId/delete", middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey), deps.ResourceAccessLines.remove)
			lines.POST("/:lineId/tests", middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey), deps.ResourceAccessLines.retest)
			lines.POST("/:lineId/copy", deps.ResourceAccessLines.copyField)
		}
		if deps.SupplierSubmissions != nil {
			reports := newSubmissionReportsHandler(&supplierSubmissionHandler{svc: deps.SupplierSubmissions}, deps)
			protected.GET("/submissions/:id/performance-attachments", requireSupplyInternalStaff, reports.read(false, false))
			protected.GET("/submissions/:id/performance-attachments/:attachmentId", requireSupplyInternalStaff, reports.read(false, false))
			protected.GET("/submissions/:id/rows/:rowId/performance-attachments", requireSupplyInternalStaff, reports.read(false, false))
			protected.GET("/submissions/:id/rows/:rowId/performance-attachments/:attachmentId", requireSupplyInternalStaff, reports.read(false, false))
			protected.GET("/resources/:id/supplier-performance-attachments", requireSupplyInternalStaff, reports.read(false, true))
			protected.GET("/resources/:id/supplier-performance-attachments/:attachmentId", requireSupplyInternalStaff, reports.read(false, true))
		}
		// 供应商「申请下架 / 申请上架」的办理登记：审批指定的办理人在这里把申请落成
		// plan 并当场执行（复用计划域的写入/执行端口），随后收口申报行与流程。
		// 依赖缺一就不挂载（同既有纪律：没接能力就不暴露）。
		if deps.SupplierSubmissions != nil && deps.SupplyRoutes != nil &&
			deps.SupplyRoutes.PlanWriter != nil && deps.SupplyRoutes.PlanExecutor != nil && deps.IdemStore != nil {
			sch := &submissionStateChangeHandler{
				svc:      deps.SupplierSubmissions,
				plans:    deps.SupplyRoutes.PlanWriter,
				executor: deps.SupplyRoutes.PlanExecutor,
			}
			protected.POST("/submissions/:id/state-change",
				requireInternalTaskHandler,
				middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
				sch.execute,
			)
		}
		handler := &submissionTestHandler{starter: deps.TestJobs, targets: deps.ResourceTestTargets}
		protected.GET("/resources/:id/tests/options", handler.options)
		// 测试平台未接入前的临时通道：内部登记一次测试结果，报告标记 MANUAL_SIMULATED。
		if deps.ManualTests != nil {
			recorder := &submissionTestRecorder{store: deps.ManualTests}
			protected.POST("/submission-rows/:rowId/manual-test-report",
				middleware.Idempotency(deps.IdemStore, middleware.DefaultBizKey),
				recorder.record,
			)
		}
		// 发起/补测是「每次点击都是一次新命令」：body 固定只有 category，
		// 用 DefaultBizKey（body + operator + path）会在第一次 DONE 之后把每次点击都回放成旧响应，
		// 页面表现为「再点一次测试没反应」，而库里根本不会产生新任务（任务 19 实测：
		// 同一资源第二次点连通性，返回的仍是几十分钟前那条 external_job_id）。
		// 改用 ClientKeyBizKey：同键重试仍重放，换键即视为新命令。
		protected.POST("/resources/:id/tests",
			handler.syncLinkedTestAfterCommit,
			middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey),
			handler.start,
		)
	}
}

// startTestRequest 是内部发起一次测试的入参。
//
// Only category is accepted. Platform identity, model, URL and quota credentials
// come from the authorized server provider; supplier self-test stays separate.
type startTestRequest struct {
	Category string `json:"category"`
}

type submissionTestHandler struct {
	starter TestJobStarter
	targets ResourceTestTargetLoader
}

const linkedConnectivityJobKey = "resource-linked-connectivity-job"

func (h *submissionTestHandler) syncLinkedTestAfterCommit(c *gin.Context) {
	c.Next()
	job := c.GetString(linkedConnectivityJobKey)
	syncer, ok := h.targets.(interface {
		SyncCompletedTestEvidence(context.Context, string, string)
	})
	if job != "" && ok {
		syncer.SyncCompletedTestEvidence(c.Request.Context(), c.Param("id"), job)
	}
}

func (h *submissionTestHandler) start(c *gin.Context) {
	operator := middleware.OperatorFrom(c)
	if operator == nil || operator.PortalType != "INTERNAL" || operator.OperatorType != "STAFF" || operator.StaffID <= 0 {
		supplyHTTPError(c, supply.ErrForbidden)
		return
	}
	resourceID := c.Param("id")
	if _, err := planPositiveID(resourceID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var body startTestRequest
	if err := decodeSupplyRequest(c, &body, []string{"category"}); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体格式不正确", 400))
		return
	}
	// 门类映射（2026-11-18 对齐平台 v1）：
	//   CONNECTIVITY（前端叫法）/ BASELINE（旧口径）/ COMPREHENSIVE → comprehensive + layers=[L1]
	//   STRESS → stress；VIDEO → videoquality。
	// baseline 已被平台下线，这里只做**兼容翻译**，不再原样透传。
	raw := strings.ToUpper(strings.TrimSpace(body.Category))
	// 2026-11-21 起连通性统一走平台专属门类 protocolprobe（逐协议最小请求判 PASS/FAIL）。
	// 之前把 CONNECTIVITY/BASELINE 翻成 comprehensive + layers=[L1]，
	// 所以补测出来的永远是 comprehensive（2026-11-23 实测确认）。
	category := tpdomain.CategoryProtocolProbe
	params := map[string]any{"engine": "reference-protocolprobe-v1", "concurrency": 2}
	switch raw {
	case "", "CONNECTIVITY", "BASELINE", "COMPREHENSIVE":
		category = tpdomain.CategoryProtocolProbe
	case "STRESS":
		category = tpdomain.CategoryStress
		// 压测参数一律取平台模板（bss压力测试02：60s/并发100/open+目标RPS），
		// 与供应商侧共用同一份，避免两条路径口径不一致（2026-11-25 踩过：
		// 内部补测不发 params，平台按默认 30s/并发1/closed 跑，GLM 直接测出 0）。
		if len(StressTemplateParams) == 0 {
			response.Error(c, apperr.New(apperr.ErrSystem.Code, "压测模板参数未加载，请重启服务后重试", 503))
			return
		}
		params = cloneStressParams()
	case "VIDEO", "VIDEOQUALITY":
		category = tpdomain.CategoryVideoQuality
		params = nil
	default:
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "category 只支持 connectivity / stress / video", 400))
		return
	}
	if h.targets == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	target, err := h.targets.TestTarget(c.Request.Context(), strconv.FormatInt(operator.StaffID, 10), resourceID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 协议选择按「该资源所挂配置组」发（000087，V7）。空选择不传 probes，
	// 由平台按默认 3 条探——与供应商侧走同一段逻辑，别在这里另起一套。
	if category == tpdomain.CategoryProtocolProbe {
		if probes := tpdomain.Probes(target.Protocols); len(probes) > 0 {
			params["probes"] = probes
		}
	}
	if !h.retestReady(target) {
		writeTestStartError(c, tpdomain.ErrNotConfigured)
		return
	}
	owner := target.SupplierName
	if owner == "" {
		owner = "resource-" + resourceID
	}
	// 内部补测的「连通性」原来发 baseline（平台把它当 comprehensive L1 跑），
	// 2026-11-21 平台上线专属门类后统一改走 protocolprobe，判定更准也更便宜。
	// 平台幂等键与 HTTP 幂等键同源：同一笔业务重试必须命中同一个平台任务。
	result, err := h.starter.Start(c.Request.Context(), tpdomain.CreateCommand{
		ResourceID:        resourceID,
		ActorID:           strconv.FormatInt(operator.StaffID, 10),
		Category:          category,
		Params:            params,
		Owner:             owner,
		Target:            tpdomain.Target{Model: target.Model, BaseURL: target.BaseURL, APIKey: target.SealedAPIKey},
		TargetFingerprint: target.TargetFingerprint,
		Source:            "INTERNAL",
		IdempotencyKey:    strings.TrimSpace(c.GetHeader("Idempotency-Key")),
	})
	if err != nil {
		writeTestStartError(c, err)
		return
	}
	if category == tpdomain.CategoryProtocolProbe && target.TargetSource == supplypg.TargetSourceRowSnapshot && target.OriginRowID > 0 {
		if err := h.targets.AttachConnectivity(c.Request.Context(), resourceID, target.OriginRowID, result.LocalJobID); err != nil {
			response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试已受理，但未能关联申报行，请到资源报告查看任务。", 500))
			return
		}
		c.Set(linkedConnectivityJobKey, result.LocalJobID)
	}
	response.Success(c, gin.H{
		"job_id":          result.LocalJobID,
		"external_job_id": result.ExternalID,
		"status":          result.Status,
		// 目标来源要能被看见：OPERATOR_FALLBACK 表示这次打的是我方平台账号，
		// 指纹与申报行不同源，结果不能用来挂成对证据（任务 21 §2.1 第三档）。
		"target_source": target.TargetSource,
	})
}

func (h *submissionTestHandler) retestReady(target *ResourceTestTarget) bool {
	return h != nil && h.starter != nil && target != nil && strings.TrimSpace(target.Model) != "" && strings.TrimSpace(target.BaseURL) != "" && strings.TrimSpace(target.SealedAPIKey) != "" && strings.TrimSpace(target.TargetFingerprint) != ""
}
func (h *submissionTestHandler) options(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.PortalType != "INTERNAL" || op.OperatorType != "STAFF" || op.StaffID <= 0 {
		supplyHTTPError(c, supply.ErrForbidden)
		return
	}
	if _, err := planPositiveID(c.Param("id")); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if h.targets == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	target, err := h.targets.TestTarget(c.Request.Context(), strconv.FormatInt(op.StaffID, 10), c.Param("id"))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	ready := h.retestReady(target)
	reason := ""
	if !ready {
		reason = "平台内部测试接口或Inspector连接尚未配置，请联系部署人员。"
	}
	response.Success(c, gin.H{"can_start": ready, "reason": reason, "categories": []string{"baseline", "stress"}})
}

// writeTestStartError 把测试平台的失败翻译成对前端有意义的状态码。
func writeTestStartError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, supply.ErrRevisionConflict), errors.Is(err, supply.ErrTestInProgress), errors.Is(err, supply.ErrForbidden):
		supplyHTTPError(c, err)
	case errors.Is(err, tpdomain.ErrInvalidCommand):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "发起测试的参数不完整", 400))
	case errors.Is(err, tpdomain.ErrUnreachable):
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "连不上测试平台，请确认已连接公司内网后重试", 503))
	case errors.Is(err, tpdomain.ErrNotConfigured):
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试平台未配置", 503))
	default:
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试平台调用失败，请稍后重试", 502))
	}
}
