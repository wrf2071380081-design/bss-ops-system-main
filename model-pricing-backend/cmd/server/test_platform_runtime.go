package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"model_bss/internal/api"
	"model_bss/internal/domain/supply"
	"model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/internal/infra/supplypg"
	tpinfra "model_bss/internal/infra/testplatform"
)

// perfReportFetcher 把测试平台的报告错误翻译成供应域语义。
//
// 不翻译的话，平台 404（该任务没有压测报告）会一路落到兜底 500，
// 前端再统一显示「服务暂时不可用」——用户既看不到原因也不知道下一步做什么。
type perfReportFetcher struct{ gw *tpinfra.Gateway }

func (f perfReportFetcher) EmbedTicket(ctx context.Context, jobID string) (string, time.Time, error) {
	src, expires, err := f.gw.EmbedTicket(ctx, jobID)
	if err != nil {
		var remote *tpinfra.APIError
		if errors.As(err, &remote) && remote.Code == 40404 {
			return "", time.Time{}, supply.ErrNotFound
		}
		return "", time.Time{}, supply.ErrDependencyUnavailable
	}
	return src, expires, nil
}

func (f perfReportFetcher) FetchPerformanceReport(ctx context.Context, jobID string) ([]byte, error) {
	raw, err := f.gw.FetchPerformanceReport(ctx, jobID)
	if err != nil {
		if errors.Is(err, tpinfra.ErrReportMissing) {
			// 业务事实：这条任务没有压测报告（例如连通性测试）。
			return nil, fmt.Errorf("%w: %v", supply.ErrNotFound, err)
		}
		// 环境问题：平台不可达或返回异常。
		return nil, fmt.Errorf("%w: %v", supply.ErrDependencyUnavailable, err)
	}
	return raw, nil
}

// testPlatformRuntime 汇总 B 线测试对接所需的运行期对象。
//
// 拆成独立文件（而不是写进 A 的 supply_runtime.go）是为了减少与 A/C 两侧的
// 共享文件冲突：这里只新增、不改别人已有的装配代码。
type testPlatformRuntime struct {
	// Service 为空表示"出站未启用"（未配置地址/token），此时仍可读历史报告。
	Service *testplatform.Service
	// Reader 是 A 侧模型广场报告面板的数据源，注入后不再返回 503。
	Reader *supplypg.TestReportReader
	// Receiver 处理平台终态回调；未配置 webhook secret 时为空（只靠轮询）。
	Receiver *tpinfra.Receiver
	// Store 供内部复测读取资源测试目标（T-10）。
	Store *supplypg.TestPlatformStore
	// Protocols 是接口协议目录（000087，任务 23）：运行时拉取 + 10 分钟缓存，
	// 平台不可达时降级成内置 12 项。永远非 nil —— 路由据此注册。
	Protocols                       *tpinfra.ProtocolCatalog
	InternalBaseURL, InternalAPIKey string
	// InternalModel 覆盖内部补测传给平台的模型名（平台要求 vendor/model）；空则用 official_id。
	InternalModel string
	// PerformanceReports 取平台「压测报告」原件；未接出站时为 nil（路由不注册）。
	PerformanceReports *supplypg.PerformanceReportService
	ReportEmbedder     api.ReportEmbedder
}

// resourceTestTargets 把存储层的资源测试目标适配成 api 侧端口。
type resourceTestTargets struct {
	store           *supplypg.TestPlatformStore
	baseURL, apiKey string
	model           string
}

func (r resourceTestTargets) TestTarget(ctx context.Context, actorID, resourceID string) (*api.ResourceTestTarget, error) {
	target, err := r.store.InternalRetestResource(ctx, actorID, resourceID)
	if err != nil {
		return nil, err
	}
	modelID, _ := strconv.ParseInt(target.StandardModelID, 10, 64)
	// 以资源自己的模型名为准；internal_model 只作兜底（历史配置）。
	// 之前无条件覆盖，导致"在 A 资源上点压测，平台跑的是 B 模型"。
	modelName := strings.TrimSpace(target.Model)
	if modelName == "" {
		modelName = strings.TrimSpace(r.model)
	}
	// 目标凭据按三档取（任务 21 §2.1）：申报行快照 → 配置组当前值 → 平台自有账号。
	// 前两档由存储层解析（需要读库），这里只做「取到了就用」；
	// **internal_* 只作第三档兜底**：它是规则 11 第三阶段的「运营测试」账号，
	// 用它算出的指纹与申报行不同源，成对证据会被判 invalid（这是任务 19 第 6 步卡住的真根因）。
	baseURL := strings.TrimSpace(target.BaseURL)
	apiKey := strings.TrimSpace(target.SealedAPIKey)
	source := target.TargetSource
	if baseURL == "" || apiKey == "" {
		baseURL, apiKey, source = strings.TrimSpace(r.baseURL), r.apiKey, supplypg.TargetSourceOperatorFallback
	}
	fingerprintModel := strings.TrimSpace(target.Model)
	if fingerprintModel == "" {
		fingerprintModel = modelName
	}
	signature := testplatform.ProtocolSignature(target.Protocols)
	fingerprint := testplatform.TargetFingerprint(modelID, fingerprintModel, baseURL, apiKey, signature)
	if source == supplypg.TargetSourceRowSnapshot && target.Region != "" && target.RowFingerprint != fingerprint {
		fingerprint = testplatform.TargetFingerprint(modelID, fingerprintModel, baseURL, apiKey, signature+":"+target.Region)
	}
	return &api.ResourceTestTarget{
		Model: modelName, BaseURL: baseURL, SealedAPIKey: apiKey,
		// 指纹入参与供应商侧（supplier_submission.go 的 startRowTest）逐字一致：
		// (standard_model_id, 供应商接口模型名, base_url, api_key, 协议签名)。
		// 差一个字符——包括协议签名少了一项——pair() 就判 invalid（任务 21 踩过一次）。
		TargetFingerprint: fingerprint,
		SupplierID:        target.SupplierID, SupplierName: target.SupplierName,
		TargetSource: source,
		OriginRowID:  target.OriginRowID,
		Protocols:    target.Protocols,
	}, nil
}

func (r resourceTestTargets) AttachConnectivity(ctx context.Context, resourceID string, rowID int64, jobID string) error {
	return r.store.AttachInternalConnectivity(ctx, resourceID, rowID, jobID)
}

func (r resourceTestTargets) SyncCompletedTestEvidence(ctx context.Context, resourceID, jobID string) {
	r.store.SyncCompletedTestEvidence(ctx, resourceID, jobID)
}

// Targets 返回内部复测用的目标加载器；未构造存储时返回 nil。
func (r *testPlatformRuntime) Targets() api.ResourceTestTargetLoader {
	if r == nil || r.Store == nil {
		return nil
	}
	return resourceTestTargets{store: r.Store, baseURL: r.InternalBaseURL, apiKey: r.InternalAPIKey, model: r.InternalModel}
}

// testCallbackReceiver 把可能为空的接收器转成接口值（避免"非空接口、空实现"）。
func testCallbackReceiver(runtime *testPlatformRuntime) api.TestCallbackReceiver {
	if runtime == nil || runtime.Receiver == nil {
		return nil
	}
	return runtime.Receiver
}

// testJobStarter 把可能为空的运行期对象转成接口值。
// 直接传 (*Service)(nil) 会得到"非空接口"，路由就会注册出来然后 500，因此显式判空。
func testJobStarter(runtime *testPlatformRuntime) api.TestJobStarter {
	if runtime == nil || runtime.Service == nil {
		return nil
	}
	return runtime.Service
}

// newTestPlatformRuntime 构造测试平台运行期依赖。
//
// 失败策略：这是旁路能力，构造失败不应让服务起不来——
// 返回 (nil, err) 由调用方记录告警后继续启动。
func newTestPlatformRuntime(cfg *config.Config, db *gorm.DB, log *zap.Logger) (*testPlatformRuntime, error) {
	if db == nil {
		return nil, errors.New("test platform: nil database")
	}
	raw, err := db.DB()
	if err != nil {
		return nil, err
	}
	reader, err := supplypg.NewTestReportReader(raw, "public", cfg.TestPlatform.ReportDir)
	if err != nil {
		return nil, err
	}
	// 压测「有效成功率」阈值来自配置（唯一来源），只影响提示文案。
	reader = reader.WithStressMinSuccessRate(cfg.TestPlatform.StressMinSuccessRate)
	store, err := supplypg.NewTestPlatformStore(raw, "public", cfg.TestPlatform.ReportDir)
	if err != nil {
		return nil, err
	}
	// 压测通过阈值（只看有效成功率）：也要给 store 注入，状态推进用它判定。
	store = store.WithStressMinSuccessRate(cfg.TestPlatform.StressMinSuccessRate)
	// 2026-12-09：报告正文优先写 COS（bin/test-reports 在二进制同目录，换 bin 会丢）。
	// 读写两侧必须挂同一个 store，否则"写进桶里、内存里找本地文件"。
	if objects, objErr := supplyfiles.NewCOSObjectStoreFromEnv(); objErr == nil {
		reader = reader.WithObjects(objects)
		store = store.WithObjects(objects)
		log.Info("test reports -> COS", zap.String("bucket", os.Getenv("COS_BUCKET")))
	} else {
		log.Warn("test reports -> local dir（bin/test-reports）: COS 未配置", zap.Error(objErr))
	}
	// 任务 21：测试通过后资源要从 PENDING_TEST 进 PENDING_ACCESS，这个状态变更必须由
	// A 线控制快照承载（直接 UPDATE 列会让读侧判「资源与控制快照不一致」整条 409）。
	// 这里注入与 A 线同一个日志写入器，保证快照格式一致。
	if state, stateErr := supplypg.NewResourceStateStore("public", appendSupplyResourceLog); stateErr != nil {
		log.Warn("test platform: resource state store unavailable, state transitions disabled", zap.Error(stateErr))
	} else {
		store = store.WithResourceState(state)
	}
	runtime := &testPlatformRuntime{
		Reader: reader, Store: store,
		// 默认就是"平台不可用"的形态：一直返回内置 12 项 + stale=true（接口仍 200）。
		// 真的连上平台之后下面会换成一个带 client 的目录。
		Protocols:       tpinfra.NewProtocolCatalog(nil, tpinfra.DefaultProtocolCacheTTL),
		InternalBaseURL: strings.TrimSpace(cfg.TestPlatform.InternalBaseURL),
		InternalAPIKey:  cfg.TestPlatform.InternalAPIKey,
		InternalModel:   strings.TrimSpace(cfg.TestPlatform.InternalModel),
	}
	if !cfg.TestPlatform.Enable {
		log.Info("test platform disabled by config, report reader only")
		return runtime, nil
	}
	gateway, err := tpinfra.NewGateway(tpinfra.Config{
		BaseURL: cfg.TestPlatform.BaseURL,
		Token:   cfg.TestPlatform.Token,
		Timeout: cfg.TestPlatform.Timeout,
	})
	if err != nil {
		// 地址或 token 缺失：保留读取能力，出站关闭（不阻断启动）。
		log.Warn("test platform outbound disabled: base_url/token not configured")
		return runtime, nil
	}
	service, err := testplatform.NewService(gateway, store, time.Now)
	if err != nil {
		return nil, err
	}
	runtime.Service = service
	runtime.ReportEmbedder = perfReportFetcher{gw: gateway}
	// 压测报告原件：与出站共用同一个 gateway，平台关停时自然降级（路由不注册）。
	if reportSvc, reportErr := supplypg.NewPerformanceReportService(raw, "public", perfReportFetcher{gw: gateway}); reportErr != nil {
		log.Warn("test platform: performance report service unavailable", zap.Error(reportErr))
	} else {
		runtime.PerformanceReports = reportSvc
	}
	// 协议目录跟着出站一起启用：同一份 base_url/token，不额外配一套。
	if catalogClient, catalogErr := tpinfra.New(tpinfra.Config{
		BaseURL: cfg.TestPlatform.BaseURL,
		Token:   cfg.TestPlatform.Token,
		Timeout: cfg.TestPlatform.Timeout,
	}); catalogErr == nil {
		runtime.Protocols = tpinfra.NewProtocolCatalog(catalogClient, tpinfra.DefaultProtocolCacheTTL)
	}
	log.Info("test platform outbound enabled", zap.String("base_url", cfg.TestPlatform.BaseURL))
	receiver, err := tpinfra.NewReceiver(cfg.TestPlatform.WebhookSecret, service, time.Now)
	if err != nil {
		log.Warn("test platform callback disabled: webhook secret not configured")
		return runtime, nil
	}
	runtime.Receiver = receiver
	log.Info("test platform callback enabled")
	return runtime, nil
}

// protocolCatalog 把协议目录转成 api 侧端口（nil 安全）。
//
// 未装配测试平台时返回 nil，协议目录路由就不注册——与「没接能力就不暴露」一致。
func protocolCatalog(runtime *testPlatformRuntime) api.ProtocolCatalogPort {
	if runtime == nil || runtime.Protocols == nil {
		return nil
	}
	return runtime.Protocols
}

// testTargets 把运行期对象转成接口值（nil 安全）。
func testTargets(runtime *testPlatformRuntime) api.ResourceTestTargetLoader {
	if runtime == nil {
		return nil
	}
	return runtime.Targets()
}
