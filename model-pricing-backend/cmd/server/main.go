// Package main 是应用入口：加载配置 -> 初始化日志/数据库/鉴权依赖 -> 启动 HTTP 服务
// -> 监听 SIGTERM/SIGINT 进入优雅关闭。
// 每个启动阶段失败都会立刻退出（zap 记录后 os.Exit）。
package main

// @title 模型管理与定价中心 API
// @version 0.1
// @description 大模型中转平台：模型数据中心 + 进货/出货两条定价线。统一响应包 {code,message,data,requestId}；金额一律字符串传输；时间 ISO 8601 带时区。
// @description 错误码：400 参数校验、401 未认证、403 无权限、409 幂等/状态冲突、423 主体冻结、429 限流。
// @description 写操作（产生业务新版本/影响资金合同）必须携带 Idempotency-Key 头。
// @description 分页：?page=1&size=20 或 ?cursor=&size=，统一返回 {list,total,page,size}。
// @contact.name 后端
// @BasePath /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Bearer <token>，登录后获得

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"model_bss/internal/api"
	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/cost"
	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/finance"
	"model_bss/internal/domain/model"
	"model_bss/internal/domain/openapi"
	"model_bss/internal/domain/orgperm"
	"model_bss/internal/domain/price"
	"model_bss/internal/domain/pricing"
	"model_bss/internal/domain/supplier"
	"model_bss/internal/domain/workbench"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/db"
	infra_logger "model_bss/internal/infra/logger"
	"model_bss/internal/infra/supplypg"
	"model_bss/internal/infra/supplysecurity"
	"model_bss/internal/repo"
	"model_bss/internal/worker"
	"model_bss/pkg/cache"
	"model_bss/pkg/perm"
)

// 构建戳：由部署脚本用 -ldflags 注入，用于核对"线上跑的到底是哪一版"。
var (
	buildSHA = "dev"
	buildAt  = "unknown"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	if len(os.Args) == 2 && os.Args[1] == "--check-capture" {
		if err := api.CheckCaptureConnection(context.Background(), cfg.BSSAgent); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Agent capture capabilities verified.")
		return
	}

	log, err := infra_logger.New(cfg.Log)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		_ = log.Sync()
	}()

	// 模块开关：false 的模块其路由统一返回 404（middleware.FeatureGate）。
	// 配置文件缺 features 段时 viper 不报错，9 个开关全部取零值，46 条路由会静默 404，
	// 所以这里把生效清单打出来，全关时额外告警（2026-10-30 验收踩过一次）。
	enabledFeatures := cfg.Features.EnabledNames()
	log.Info("module features", zap.Strings("enabled", enabledFeatures))
	if !cfg.Features.AnyEnabled() {
		log.Warn("features 全部关闭：审批/成本/价格同步/定价策略/涨价传导/供应商报价审批/特价/财务/客户门户共 46 条路由会返回 404；请检查配置文件是否有 features 段")
	}
	// 任务 19 §2.3：商务前置不是路由拦截（不产生 404），单独打一条，避免"开了没开"靠猜。
	log.Info("technical admission business precondition",
		zap.Bool("enabled", cfg.Features.TechnicalAdmissionBusinessPrecondition),
		zap.String("note", "true 时完成技术办理要求 ACTIVE 合同或有效授信（规则 14）；false 为演示默认"))

	dbClient, err := db.New(cfg.Database)
	if err != nil {
		log.Fatal("connect database", zap.Error(err))
	}
	defer func() {
		if cerr := dbClient.Close(); cerr != nil {
			log.Error("close database", zap.Error(cerr))
		}
	}()

	authRepo := repo.NewAuthRepo(dbClient.DB)

	// 启动校验：代码中的 60 个权限点常量必须与 permission_point 表完全一致。
	// 拼错权限点会导致中间件静默放行，因此在启动阶段直接 fail fast。
	if err := perm.ValidateInDB(authRepo); err != nil {
		log.Fatal("validate permission points", zap.Error(err))
	}
	log.Info("permission points validated", zap.Int("count", len(perm.All())))

	authService := auth.NewService(authRepo, newCacheLimiter(cache.New()), auth.Config{})
	// 短信验证码：平台只发送、不校验；凭据缺失时 OTP 仍会构造（fixed 模式可用，
	// real 模式发码返回「短信服务暂不可用」），不影响服务启动。
	otpService := newOTPService(cfg, log)
	if otpService != nil {
		authService = authService.WithOTP(otpService)
	}

	quoteRepo := repo.NewQuoteRepo(dbClient.DB)
	quoteSvc := supplier.NewQuoteService(quoteRepo)
	approveSvc := supplier.NewApproveService(repo.NewApproveRepo(dbClient.DB))
	lifecycleSvc := supplier.NewLifecycleService(repo.NewLifecycleRepo(dbClient.DB), approveSvc)

	// 6b-3 成本引擎消费者：业务写（基线版本切换）与任务状态推进严格分离（两个事务）。
	// 6b-4 读路径共用同一个 CostBaselineRepo（读写同一连接池，Store 接口分离）。
	costRepo := repo.NewCostBaselineRepo(dbClient.DB)
	costSvc := cost.NewService(costRepo, repo.NewCostTaskRepo(dbClient.DB), log)
	costReadSvc := cost.NewReadService(costRepo)
	costParamRepo := repo.NewCostParamRepo(dbClient.DB)
	costParamSvc := cost.NewParamService(costParamRepo, nil)
	costLockSvc := cost.NewLockService(costSvc, repo.NewCostLockRepo(dbClient.DB), nil)
	costCompareSvc := cost.NewCompareService(costSvc, costRepo)
	costJobs := worker.NewCostJobRepo(dbClient.DB)
	eventJobs := repo.NewEventJobRepo(dbClient.DB)

	// 阶段 7a：官方价采集批次 + 暂存区（07-supplier-and-price-change.md §5/§6）。
	priceSyncSvc := price.NewSyncService(repo.NewPriceSyncRepo(dbClient.DB), nil)

	// 阶段 7b：确认入正式版本 + 审批回调（§7/§8/§9）。
	// ModelSvc 的 ApprovedHook 按 change_type 分发：PRICE_UP/PRICE_DOWN 注入生效连锁
	// （price_version 新版本 + 报价静默跟随 + COST_RECALC + official_price.changed + cache_version+1）；
	// 退役（DEPRECATE）走 store 内建分支不经此 hook。
	priceConfirmRepo := repo.NewPriceConfirmRepo(repo.NewSupplierRepo(dbClient.DB))
	priceConfirmSvc := price.NewConfirmService(priceConfirmRepo, nil)

	// 阶段 8a：定价策略 + 生成价目表草稿（08-pricing.md §1/§2）。
	pricingSvc := pricing.NewPricingService(repo.NewPricingRepo(dbClient.DB), nil)

	// 阶段 8b-1：价目表发布 + 回滚（08-pricing.md §3/§4）。
	pricingPublishRepo := repo.NewPricingPublishRepo(dbClient.DB)
	pricingPublishSvc := pricing.NewPublishService(pricingPublishRepo, nil)

	// 阶段 8b-2：涨价传导决策队列（08-pricing.md §5）。
	pricingUpconductionRepo := repo.NewPricingUpconductionRepo(dbClient.DB)
	pricingUpconductionSvc := pricing.NewUpconductionService(pricingUpconductionRepo, nil)

	// 阶段 9a：客户域（09-customer-quote.md §1/§2）。
	customerRepo := repo.NewCustomerRepo(dbClient.DB)
	customerSvc := customer.NewService(customerRepo, nil)

	// 阶段 9b：特价审批 + 刷新 + 导出（09-customer-quote.md §3/§4/§5）。
	customerSpecialRepo := repo.NewCustomerSpecialRepo(dbClient.DB)
	customerSpecialSvc := customer.NewSpecialPriceService(customerSpecialRepo)
	customerRefreshSvc := customer.NewRefreshService(customerSpecialRepo, nil)
	customerExportSvc := customer.NewExportService(customerSpecialRepo, nil, nil)
	// 2026-11-05：报价单审批（原型「提交审批 → 超管逐模型批准」）。
	// 复用 customerSpecialRepo：它已实现 CheckQuoteOwnerScope 与事务/审计能力。
	customerQuoteApprovalSvc := customer.NewQuoteApprovalService(customerSpecialRepo)

	// 阶段 9c：客户门户（09-customer-quote.md §6）。
	customerPortalRepo := repo.NewCustomerPortalRepo(dbClient.DB)
	customerPortalSvc := customer.NewPortalService(customerPortalRepo, nil)
	// 阶段 10a：工作台（10-workbench-audit.md §2 待办 + §3 指标卡）。
	workbenchRepo := repo.NewWorkbenchRepo(dbClient.DB)
	workbenchSvc := workbench.NewService(workbenchRepo, nil)
	// 2026-10-20：工作台统一收件箱（F0，读 v_work_item 视图）。
	workbenchInboxRepo := repo.NewWorkbenchInboxRepo(dbClient.DB)
	workbenchInboxSvc := workbench.NewInboxService(workbenchInboxRepo)
	// 阶段 10b：告警处理 + 审计日志（10-workbench-audit.md §4/§5）。
	alertRepo := repo.NewAlertRepo(dbClient.DB)
	alertSvc := workbench.NewAlertService(alertRepo, nil)
	auditRepo := repo.NewWorkbenchAuditRepo(dbClient.DB)
	auditSvc := workbench.NewAuditService(auditRepo)

	// 阶段 12：组织与权限 M11 只读视图（批次 5）+ 账号管理写侧（2026-10-13）。
	orgPermSvc := orgperm.NewService(repo.NewOrgPermRepo(dbClient.DB), repo.NewStaffRepo(dbClient.DB))

	// 阶段 11a：开放接口（11-open-api.md §1/§2）。
	openApiRepo := repo.NewOpenApiRepo(dbClient.DB)
	openApiSvc := openapi.NewService(openApiRepo, adaptCalcFunc(costSvc))

	// 批次 4/6：财务中心只读三接口（12-finance.md §1/§2/§3）+ 汇率锁定（§4/§5）。
	financeRepo := repo.NewFinanceRepo(dbClient.DB)
	financeReadSvc := finance.NewReadService(financeRepo, nil)
	financeLockSvc := finance.NewLockService(financeRepo, nil)

	modelRepo := repo.NewModelRepo(dbClient.DB)
	modelSvc := model.NewService(modelRepo)
	modelSvc.ApprovedHook = func(changeType string) func(context.Context, int64, int64, string) error {
		if changeType == price.ChangePriceUp || changeType == price.ChangePriceDown {
			return func(ctx context.Context, changeRequestID int64, operatorID int64, requestID string) error {
				payload, err := modelRepo.LoadChangePayload(ctx, changeRequestID)
				if err != nil {
					return err
				}
				return priceConfirmRepo.ApplyOfficialPriceChange(ctx, repo.ApplyOfficialPriceChangeParams{
					ChangeRequestID: changeRequestID, Payload: payload,
					OperatorID: operatorID, OperatorRole: "INTERNAL", RequestID: requestID,
				})
			}
		}
		// 8b-1：价目表发布/回滚的生效连锁。
		if changeType == pricing.ChangePriceBookPublish || changeType == pricing.ChangePriceBookRollback {
			return func(ctx context.Context, changeRequestID int64, operatorID int64, requestID string) error {
				payload, err := modelRepo.LoadChangePayload(ctx, changeRequestID)
				if err != nil {
					return err
				}
				return pricingPublishRepo.ApplyPriceBookPublish(ctx, pricing.ApplyPublishParams{
					ChangeRequestID: changeRequestID, Payload: payload,
					OperatorID: operatorID, OperatorRole: "INTERNAL", RequestID: requestID,
				})
			}
		}
		// 9b：特价审批的批准生效连锁。
		if changeType == customer.ChangeSpecialPrice {
			return func(ctx context.Context, changeRequestID int64, operatorID int64, requestID string) error {
				return customerSpecialRepo.ApplySpecialPriceApproved(ctx, changeRequestID, operatorID, requestID)
			}
		}
		return nil
	}

	idemStore := repo.NewIdempotencyRepo(dbClient.DB)
	rawDB, err := dbClient.DB.DB()
	if err != nil {
		log.Fatal("get sql db", zap.Error(err))
	}
	customerWorkspace := api.NewCustomerWorkspaceRuntime(rawDB)
	// 商业基准（01 §54–56）：独立表 + 独立事务，与标准模型快照互不影响。
	commercialBasis := api.NewCommercialBasisRuntime(rawDB)
	// D8-b：演示域名白名单（只跳过「公网可解析」一项）。演示环境由配置显式打开，
	// **生产必须把 formal_config.demo_allowed_hosts 清空**。
	supplysecurity.SetDemoAllowedHosts(cfg.FormalConfig.DemoAllowedHosts)
	// 任务 19 §2.3：商务前置是 feature gate，默认关（演示环境 0 条 ACTIVE 合同）。
	setAdmissionBusinessGate(cfg.Features.TechnicalAdmissionBusinessPrecondition)
	supplyRoutes, err := newSupplyRuntimeDeps(dbClient.DB, idemStore)
	if err != nil {
		log.Fatal("initialize A supply routes", zap.Error(err))
	}
	supplyRoutes.BSSAgent = cfg.BSSAgent
	supplyChain := api.NewSupplyChainRuntime(rawDB, nil, supplyRoutes.F12Readiness).
		WithResourceConfirmation(supplyRoutes.ResourceConfirmation)
	// 客户报价的资源口径端口：候选与成本口径来自供应域资源事实（依赖在 supplyRoutes 之后注入）。
	customerSvc.WithResourceQuoteStore(api.NewSupplyResourceQuoteAdapter(supplyRoutes.Resources))
	planReminderStore, err := newSupplyPlanReminderStore(dbClient.DB)
	if err != nil {
		log.Fatal("initialize A plan reminders", zap.Error(err))
	}
	// B 线：测试平台对接。旁路能力，构造失败只告警，不阻断主链路启动。
	testPlatform, err := newTestPlatformRuntime(cfg, dbClient.DB, log)
	if err != nil {
		log.Warn("initialize test platform runtime", zap.Error(err))
		testPlatform = nil
	}
	if testPlatform != nil && testPlatform.Reader != nil {
		// 注入后模型广场的报告面板不再返回 503。
		supplyRoutes.ResourceReports = testPlatform.Reader
		log.Info("supply report reader enabled")
	}
	// 压测报告原件：只有出站可用（平台地址+token 齐全）时才注册路由。
	if testPlatform != nil && testPlatform.PerformanceReports != nil {
		supplyRoutes.PerformanceReports = testPlatform.PerformanceReports
		supplyRoutes.ReportEmbedder = testPlatform.ReportEmbedder
		supplyRoutes.TestPlatformBaseURL = cfg.TestPlatform.BaseURL
		log.Info("performance report download enabled")
	}
	// 申报的「发起测试」需要测试平台端口（T-03）。
	submissionSvc, err := newSupplierSubmissionService(dbClient.DB, cfg, testJobStarter(testPlatform))
	if err != nil {
		log.Warn("initialize supplier submission service", zap.Error(err))
		submissionSvc = nil
	}
	// 供应商门户「账户设置」（M2）：读 supplier 表，明文读写。
	accountSvc, err := newSupplierAccountService(dbClient.DB)
	if err != nil {
		log.Warn("initialize supplier account service", zap.Error(err))
		accountSvc = nil
	}
	// 供应商门户模型管理列表（2026-10-28）。
	supplierModelSvc, err := newSupplierModelService(dbClient.DB)
	if err != nil {
		log.Warn("initialize supplier model service", zap.Error(err))
		supplierModelSvc = nil
	}
	// 供应商主体级测试凭据（000046）：已被 000052 的多配置组取代，仅为兼容旧路由保留。
	credentialSvc, err := newSupplierCredentialService(dbClient.DB)
	if err != nil {
		log.Warn("initialize supplier credential service", zap.Error(err))
		credentialSvc = nil
	}
	// G4 地基（000049）：客户「接入模型」绑定（状态机 + 投影 + 动作接口）。
	customerResourceLinkSvc, err := newCustomerResourceLinkService(dbClient.DB)
	if err != nil {
		log.Warn("initialize customer resource link service", zap.Error(err))
		customerResourceLinkSvc = nil
	}
	// G4-B1：客户创建与基础档案。
	customerRegistrySvc, err := newCustomerRegistryService(dbClient.DB)
	if err != nil {
		log.Warn("initialize customer registry service", zap.Error(err))
		customerRegistrySvc = nil
	}
	// G4-B2：客户开通流程（不接 F12 就绪：该快照只覆盖供应商）。
	customerOnboardingSvc, err := newCustomerOnboardingService(dbClient.DB)
	if err != nil {
		log.Warn("initialize customer onboarding service", zap.Error(err))
		customerOnboardingSvc = nil
	}
	// 供应商生产平台服务商关联（000069）：主体与平台/部署解耦。
	platformServiceSvc, err := newSupplierPlatformService(dbClient.DB)
	if err != nil {
		log.Warn("initialize supplier platform service", zap.Error(err))
		platformServiceSvc = nil
	}
	supplyRoutes.SupplierPlatformServices = platformServiceSvc
	// 0.4.5 需求 3.2：企业（供应商/客户）四平台多账号关联。
	platformAccountSvc, err := newSubjectPlatformAccountService(dbClient.DB)
	if err != nil {
		log.Warn("initialize subject platform account service", zap.Error(err))
		platformAccountSvc = nil
	}
	supplyRoutes.SubjectPlatformAccounts = platformAccountSvc
	api.SetBuildInfo(buildSHA, buildAt)
	loadStressTemplate(cfg, log)
	accessLines, err := api.NewResourceAccessLineHandler(supplypg.NewResourceAccessLineStore(rawDB),
		testJobStarter(testPlatform), protocolCatalog(testPlatform), cfg.ResourceAccessKey)
	if err != nil {
		log.Fatal("configure resource access lines", zap.Error(err))
	}
	router := api.New(api.Deps{
		OpsAlerts:           &api.OpsAlertStore{DB: dbClient.DB},
		CatalogBusiness:     api.NewCatalogBusinessStore(rawDB),
		Config:              cfg,
		Log:                 log,
		Health:              dbClient,
		AuthService:         authService,
		OTP:                 otpService,
		Captcha:             newCaptchaService(),
		Objects:             newObjectStore(log),
		SessionReader:       authRepo,
		IdemStore:           idemStore,
		TestJobs:            testJobStarter(testPlatform),
		ResourceAccessLines: accessLines,
		ManualTests:         api.NewManualTestStore(rawDB),
		TestCallbacks:       testCallbackReceiver(testPlatform),
		ResourceTestTargets: testTargets(testPlatform),
		ProtocolCatalog:     protocolCatalog(testPlatform),
		SupplyRoutes:        &supplyRoutes,
		SupplierSubmissions: submissionSvc,
		SupplierCredentials: credentialSvc,
		SupplierModels:      supplierModelSvc,
		SupplierAccount:     accountSvc,
		UploadDir:           cfg.Uploads.Dir,
		SupplyChain:         supplyChain,
		CustomerWorkspace:   customerWorkspace,
		CommercialBasis:     commercialBasis,
		ModelSvc:            modelSvc,
		SupplierSvc:         supplier.NewService(repo.NewSupplierRepo(dbClient.DB)),
		SupplierProfileSvc:  supplier.NewProfileService(repo.NewSupplierRepo(dbClient.DB)),
		// 批次 7a：供应商门户主体档案（只读 GET）。
		SupplierPortalProfileSvc: supplier.NewPortalProfileService(repo.NewSupplierRepo(dbClient.DB)),
		SupplierQuoteSvc:         quoteSvc,
		SupplierImportSvc:        supplier.NewImportService(quoteSvc, repo.NewImportRepo(dbClient.DB)),
		QuoteApproveSvc:          approveSvc,
		QuoteLifecycleSvc:        lifecycleSvc,
		CostReadSvc:              costReadSvc,
		CostParamSvc:             costParamSvc,
		CostLockSvc:              costLockSvc,
		CostCompareSvc:           costCompareSvc,
		PriceSyncSvc:             priceSyncSvc,
		PriceConfirmSvc:          priceConfirmSvc,
		PricingSvc:               pricingSvc,
		PricingPublishSvc:        pricingPublishSvc,
		PricingUpconductionSvc:   pricingUpconductionSvc,
		CustomerSvc:              customerSvc,
		CustomerResourceLinkSvc:  customerResourceLinkSvc,
		CustomerRegistrySvc:      customerRegistrySvc,
		CustomerOnboardingSvc:    customerOnboardingSvc,
		CustomerSpecialSvc:       customerSpecialSvc,
		CustomerRefreshSvc:       customerRefreshSvc,
		CustomerExportSvc:        customerExportSvc,
		CustomerQuoteApprovalSvc: customerQuoteApprovalSvc,
		CustomerPortalSvc:        customerPortalSvc,
		WorkbenchSvc:             workbenchSvc,
		WorkbenchInboxSvc:        workbenchInboxSvc,
		AlertSvc:                 alertSvc,
		AuditSvc:                 auditSvc,
		OpenApiSvc:               openApiSvc,
		OpenTokenStore:           openApiRepo,
		FinanceReadSvc:           financeReadSvc,
		FinanceLockSvc:           financeLockSvc,
		OrgPermSvc:               orgPermSvc,
		StaffStore:               repo.NewStaffRepo(dbClient.DB),
	})

	// worker 骨架（阶段 6a）：先注册任务，服务启动后 Start，优雅退出时
	// 先 httpServer.Shutdown()（等在途请求入队完）再 worker.Stop()（6a 裁决②）。
	// 每日时间按 db.timezone（Asia/Shanghai）解析。
	loc, err := time.LoadLocation(cfg.Database.TimeZone)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600) // Asia/Shanghai 兜底
	}
	sched := worker.NewScheduler(worker.NewCronLocker(dbClient.DB), log, loc)
	nJobs := worker.RegisterJobs(sched, cfg.Worker, approveSvc, lifecycleSvc, costSvc, costJobs, eventJobs, customerResourceLinkSvc)
	nJobs += worker.RegisterPlanReminderJob(sched, cfg.Worker, planReminderStore, log)
	if testPlatform != nil && testPlatform.Service != nil {
		nJobs += worker.RegisterTestPlatformPollJob(sched, cfg.Worker, cfg.TestPlatform, testPlatform.Service, log)
	}
	if cfg.Worker.Enable && nJobs > 0 {
		sched.Start(context.Background())
		log.Info("worker started", zap.Int("jobs", nJobs))
	}

	addr := net.JoinHostPort(cfg.Server.Host, fmt.Sprint(cfg.Server.Port))
	httpServer := &http.Server{
		Addr:         addr,
		Handler:      router,
		ReadTimeout:  cfg.Server.Timeout,
		WriteTimeout: cfg.Server.Timeout,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server starting", zap.String("addr", addr))
		errCh <- httpServer.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	stopCapture := api.StartCaptureDispatcher(ctx, rawDB, &supplyRoutes, log)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("http server listen", zap.Error(err))
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 优雅退出顺序（6a 裁决②）：先 httpServer.Shutdown() 等在途请求入队完，
	// 再 worker.Stop() 等当前批次跑完——在途请求入队的任务能被 worker 顺手处理，遗留 PENDING 更少。
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error("http server shutdown", zap.Error(err))
	}
	stopCapture()
	sched.Stop()
	log.Info("server stopped")
}

// cacheLimiter 把 pkg/cache 适配为 auth.FailLimiter（登录失败计数，TTL 15 分钟）。
type cacheLimiter struct {
	c cache.Cache
}

func newCacheLimiter(c cache.Cache) *cacheLimiter { return &cacheLimiter{c: c} }

// Incr 对登录失败计数 +1，返回当前累计值。
func (l *cacheLimiter) Incr(key string, ttl time.Duration) int {
	return cache.IncrWithTTL(l.c, key, ttl)
}

// Get 读取当前计数（不自增）。
func (l *cacheLimiter) Get(key string) int {
	v, ok := l.c.Get(key)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(string(v))
	if err != nil {
		return 0
	}
	return n
}

// Reset 登录成功后清零计数。
func (l *cacheLimiter) Reset(key string) { l.c.Delete(key) }

// adaptCalcFunc 把 cost.Service.CalcSKU 适配为 openapi.CalcFunc。
// 开放接口的 CalcInput 与 cost.RecalcInput 同构，这里做字段级拷贝。
func adaptCalcFunc(svc *cost.Service) openapi.CalcFunc {
	return func(input *openapi.CalcInput, now time.Time) ([]openapi.SupplierScore, error) {
		costInput := &cost.RecalcInput{
			SKUID:    input.SKUID,
			SKUCode:  input.SKUCode,
			Currency: input.Currency,
		}
		// Quotes
		costInput.Quotes = make([]cost.QuoteInput, 0, len(input.Quotes))
		for _, q := range input.Quotes {
			comps := make([]cost.QuoteComponentInput, 0, len(q.Components))
			for _, c := range q.Components {
				comps = append(comps, cost.QuoteComponentInput{ComponentType: c.ComponentType, UnitPrice: c.UnitPrice})
			}
			costInput.Quotes = append(costInput.Quotes, cost.QuoteInput{
				SupplierID: q.SupplierID, QuoteSheetID: q.QuoteSheetID, QuoteVersion: q.QuoteVersion,
				ValidFrom: q.ValidFrom, Currency: q.Currency, Constraints: q.Constraints,
				Components: comps,
			})
		}
		// Params
		costInput.Params = make([]cost.Param, 0, len(input.Params))
		for _, p := range input.Params {
			costInput.Params = append(costInput.Params, cost.Param{
				ScopeType: p.ScopeType, ScopeID: p.ScopeID,
				LossRate: p.LossRate, ChannelRate: p.ChannelRate,
			})
		}
		// Statuses
		costInput.Statuses = make([]cost.SupplierStatus, 0, len(input.Statuses))
		for _, st := range input.Statuses {
			costInput.Statuses = append(costInput.Statuses, cost.SupplierStatus{
				SupplierID: st.SupplierID, QualStatus: st.QualStatus, SettleStatus: st.SettleStatus, Status: st.Status,
			})
		}
		res, err := svc.CalcSKU(costInput, now)
		if err != nil {
			return nil, err
		}
		// 从 SkuCalcResult.All 提取排序后的供应商得分
		scores := make([]openapi.SupplierScore, 0, len(res.All))
		for _, r := range res.All {
			scores = append(scores, openapi.SupplierScore{
				SupplierID: r.SupplierID, TotalScore: r.Scores.Total, RepresentCost: r.RepresentCost,
			})
		}
		return scores, nil
	}
}

// loadStressTemplate 启动时从测试平台拉取压测模板参数（默认 bss压力测试02）。
//
// 模板是压测参数的唯一来源（时长/并发档位/目标 RPS）。取不到时必须**显式报错日志**，
// 因为压测发单侧已经不再兜底——没有模板就直接拒绝发单（2026-11-25）。
func loadStressTemplate(cfg *config.Config, log *zap.Logger) {
	name := strings.TrimSpace(cfg.TestPlatform.StressTemplate)
	base := strings.TrimRight(strings.TrimSpace(cfg.TestPlatform.BaseURL), "/")
	token := strings.TrimSpace(cfg.TestPlatform.Token)
	if name == "" || base == "" || token == "" {
		log.Warn("stress template not configured; stress tests will be rejected",
			zap.String("template", name), zap.String("base_url", base))
		return
	}
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/templates/"+url.PathEscape(name), nil)
	if err != nil {
		log.Warn("stress template request build failed", zap.Error(err))
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		log.Warn("stress template fetch failed", zap.String("template", name), zap.Error(err))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	var payload struct {
		Data struct {
			Params map[string]any `json:"params"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		log.Warn("stress template decode failed", zap.Int("status", resp.StatusCode), zap.Error(err))
		return
	}
	params := payload.Data.Params
	api.SetStressTemplateParams(params)
	log.Info("stress template loaded",
		zap.String("template", name),
		zap.Int("params", len(params)),
		zap.Any("duration", params["duration"]),
		zap.Any("concurrency", params["concurrency"]),
		zap.Any("load_mode", params["load_mode"]))
}
