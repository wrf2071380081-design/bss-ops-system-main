// Package testplatform 负责"发起测试 → 收结果 → 落报告"的编排。
//
// 它不关心 HTTP 细节（那是 infra/testplatform），也不关心 SQL（那是 infra/supplypg），
// 只定义端口与判定口径。口径来源：文档资料/测试平台接入-功能盘点与决策清单-20261023.md
//
//	Q1  提交申报看「完成+数据完整」，登记接入看「通过」 —— 这里只产出事实，不决定门禁
//	Q3  连通性判定用 baseline（L1），耗时取 L1 minimal_chat
//	Q9  一期只做 baseline + stress
package testplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrNotConfigured 表示测试平台未配置，调用方应跳过而不是报错。
var ErrNotConfigured = errors.New("test platform is not configured")

// ErrUnreachable 表示发起前探测到平台不可达（没连内网、网关拦截、地址写错等）。
// 与 ErrNotConfigured 的区别：配置是好的，重试之前要先把网络修好。
// 单独成一个错误，是为了让调用方能告诉用户「去连内网」，而不是笼统的「系统错误」。
var ErrUnreachable = errors.New("test platform: unreachable")

// ErrInvalidCommand 表示发起参数不合法（缺凭据、模型为空等）。
var ErrInvalidCommand = errors.New("test platform: invalid command")

// ErrSignature 表示回调验签未通过（缺失、错误或超出时间窗）。
var ErrSignature = errors.New("test platform: callback signature rejected")

// ErrNotFound 表示任务或报告不存在。
var ErrNotFound = errors.New("test platform: not found")

// Category 是测试门类。
//
// 2026-11-18 对齐测试平台开放接口（v1）：
//
//	· comprehensive 是**唯一可创建的准入门类**，勾 L1 即为"连通性/可用性"检查；
//	· baseline 已被平台下线（创建返回 40001「门类已下线，请改用综合测试」），仅保留用于读历史；
//	· videoquality 是视频模型的唯一门类（画质 + 连通一起测），且**没有压测**。
type Category string

const (
	CategoryBaseline      Category = "baseline"      // 已下线，仅历史
	CategoryComprehensive Category = "comprehensive" // 连通性/协议（L1）
	CategoryStress        Category = "stress"        // 压测
	CategoryVideoQuality  Category = "videoquality"  // 视频：画质 + 连通
	// CategoryProtocolProbe 是平台 2026-11 上线的专属连通性门类：
	// 逐协议发一次最小请求，按响应报文体判 PASS/FAIL（比综合测试 L1 更准）。
	CategoryProtocolProbe Category = "protocolprobe"
)

// Valid 判断门类是否可创建。
func (c Category) Valid() bool {
	switch c {
	case CategoryComprehensive, CategoryStress, CategoryVideoQuality, CategoryProtocolProbe:
		return true
	}
	return false
}

// Target 是被测目标（供应商提供的测试接口）。
type Target struct {
	Model    string
	BaseURL  string
	Protocol string
	APIKey   string
}

// CreateCommand 是一次发起测试的输入。
const SourceAccessLineDraft = "ACCESS_LINE_DRAFT"

type CreateCommand struct {
	AccessLineID               int64
	ExpectedAccessLineRevision string
	Source                     string
	ResourceID                 string
	ActorID                    string
	Category                   Category
	Owner                      string
	Target                     Target
	Params                     map[string]any
	IdempotencyKey             string
	ReviewOf                   string
	BatchLabel                 string
	// TargetFingerprint 是发单时的目标指纹，落库后用于判断报告是否失效（Q6）。
	TargetFingerprint string
}

// Accepted 是平台接受任务后的回执。
type Accepted struct {
	JobID  string
	Status string
}

// JobState 是平台侧任务状态（只取本系统需要的字段）。
type JobState struct {
	JobID      string
	Status     string
	Verdict    string
	Summary    json.RawMessage
	Error      json.RawMessage
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// Terminal 判断是否已结束。
func (j JobState) Terminal() bool {
	switch j.Status {
	case "succeeded", "failed", "aborted", "canceled":
		return true
	}
	return false
}

// Outcome 是从平台结果里提取出的、可直接落库的事实。
type Outcome struct {
	Verdict            string
	ConnectivityPassed bool
	PressurePassed     bool
	ConnectionMS       *string
	RPS                *string
	TPS                *string
	CacheHitTokens     *int64
	CacheInputTokens   *int64
	// CacheRatioPercent 是平台直接上报的命中率（0-100）；CacheRatioProvided 区分
	// 「上报了 0%」与「根本没上报」——页面三态靠它（Q4）。
	CacheRatioPercent  *string
	CacheRatioProvided bool
	Scene              string
	// Availability 是压测「有效成功率」（0..1，四位小数），来自平台报告的
	// ok/errors/requests 三列（或平台直接给的百分数除以 100）。
	//
	// 为什么必须落库：界面要显示"9.0% 低于要求 99.5%"这种结论，
	// 而回调 summary 里只有 5 个字段、没有成功率（2026-12-09 实测）。
	Availability *string
	// TargetRPS 是压测模板要求的目标 RPS（平台报告里可能叫 target_rps / target_qps）。
	// 只用于展示"6.72 / 目标 10.00（未达标）"，**不参与判定**。
	TargetRPS *string
	// SteadyRPS 是平台报告的稳态 RPS（steady_qps），同样只做展示。
	SteadyRPS *string
	// SampleCount 是本轮总请求数（成功 + 失败），对应 test_report.sample_count。
	SampleCount *int64
	// FailureCount 是失败请求数，落库成 error_rate = failures / sample。
	FailureCount *int64
	// DataComplete 表示"该有的数据都有"，供 Q1 的提交门禁使用。
	DataComplete bool
}

// Gateway 是测试平台端口（infra/testplatform 实现）。
type Gateway interface {
	CreateJob(context.Context, CreateCommand) (Accepted, error)
	GetJob(context.Context, string) (JobState, error)
	DownloadReport(context.Context, string, string) ([]byte, error)
}

// Prober 是可选能力：发起前先确认平台可达。
//
// 之所以做成可选接口而不是塞进 Gateway：探测属于「体验优化 + 防脏数据」，
// 不给所有现有实现和测试替身增加负担。实现方为空实现时退化为「不探测」，
// 行为与改动前一致。
type Prober interface {
	// Healthy 返回 nil 表示平台此刻可以接受任务。
	Healthy(context.Context) error
}

// NewJobRecord 是新建任务时要落库的字段。
type NewJobRecord struct {
	AccessLineID               int64
	ExpectedAccessLineRevision string
	Source                     string
	ResourceID                 string
	Category                   Category
	IdempotencyKey             string
	RequestPayload             []byte
	ReviewOf                   string
	ActorID                    string
	ExternalJobID              string
	Status                     string
	TargetFingerprint          string
}

// PendingJob 是等待收口的一项任务。
type PendingJob struct {
	ID            string
	ResourceID    string
	ExternalJobID string
	Category      Category
	Status        string
	CreatedAt     time.Time
}

// Completion 是任务收口时要写回的完整结果。
type Completion struct {
	JobID           string
	ResourceID      string
	ExternalJobID   string
	Category        Category
	FinalStatus     string
	Verdict         string
	Outcome         Outcome
	ResponseSummary []byte
	ReportJSON      []byte
	ReportMD        []byte
	TestedBy        string
	FinishedAt      time.Time
}

// Store 是持久化端口（infra/supplypg 实现）。
type Store interface {
	// CreateJob 建本地任务行。created=false 表示「同一资源+类别+受测目标已经有一个
	// 排队/运行中的任务」，返回的是那条已有任务的 ID，调用方**不得**再去调平台。
	// 这个判定必须原子（库里靠唯一索引），否则并发请求会各自发一单。
	CreateJob(context.Context, NewJobRecord) (id string, created bool, err error)
	// FailJob 把任务收成 FAILED（平台没受理 / 发起过程中失败）；不留 QUEUED 僵尸占着去重槽位。
	FailJob(ctx context.Context, localID, reason string) error
	AttachExternalJob(ctx context.Context, localID, externalID, status string) error
	PendingJobs(context.Context, int) ([]PendingJob, error)
	CompleteJob(context.Context, Completion) (string, error)
	// ClaimEvent 登记回调事件；返回 false 表示该 event_id 已处理过（幂等命中）。
	ClaimEvent(ctx context.Context, eventID, externalJobID string, payload []byte) (bool, error)
	// JobByExternalID 按平台任务号找本地任务。
	JobByExternalID(ctx context.Context, externalJobID string) (*PendingJob, error)
}

// Service 编排发起与收口。
type Service struct {
	gateway Gateway
	store   Store
	clock   func() time.Time
}

// NewService 构造编排服务；gateway 或 store 为空时返回 ErrNotConfigured。
func NewService(gateway Gateway, store Store, clock func() time.Time) (*Service, error) {
	if gateway == nil || store == nil {
		return nil, ErrNotConfigured
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{gateway: gateway, store: store, clock: clock}, nil
}

// StartResult 是发起测试的返回。
type StartResult struct {
	LocalJobID string
	ExternalID string
	Status     string
	// Deduplicated 为 true 表示**没有**真的调平台：同一受测目标已经有排队/运行中的
	// 任务，直接把那一条复用回来。调用方据此把动作标成「跳过」而不是「已发起」。
	Deduplicated bool
}

// orphanGrace 是「本地任务已建、平台任务号一直没回填」的容忍时长。
const orphanGrace = 10 * time.Minute

// startTimeout 是「探测 → 建本地任务 → 调平台 → 回填任务号」整段的时间上限。
//
// 这段时间必须与 HTTP 请求解耦。前端 axios 15 秒就超时，用户关页面 / 刷新也会
// 取消请求；如果整段都挂在请求 ctx 上，会有三处连锁失效：平台调用被中途打断、
// 平台任务号回填失败、失败收口（FailJob）也写不进去。结果是任务永远停在 QUEUED，
// 一边占着「同资源+同门类+同指纹只能有一个活跃任务」的唯一索引槽位，让后续重试
// 全被去重挡掉，一边又因为 external_job_id 为空被轮询永远跳过。
// 2026-11-11 供应商 6 的申报测试就是这么卡住的（test_job 122/123）。
const startTimeout = 60 * time.Second

// failGrace 是失败收口用的独立时间窗。
//
// 收口要从 startTimeout 之外重新计时：走到这里往往已经超时了，
// 继续用外层 ctx 只会再失败一次，僵尸照样留下。
const failGrace = 5 * time.Second

// orphanCleaner 是可选能力：收掉发起时中途失败的僵尸任务。
// 单独成一个可选接口，避免为了清理去改 Store 的所有实现与测试替身。
type orphanCleaner interface {
	FailOrphans(ctx context.Context, olderThan time.Duration) (int64, error)
}

// Start 发起一次测试。
//
// 顺序很关键：先抢本地任务行（由库上的唯一索引保证「同一资源+类别+受测目标」只有
// 一条排队/运行中的任务），抢到了才调平台；没抢到说明已经有一单在跑，直接复用，
// **绝不重复发单**。并发连点、多标签页、客户端重试都靠这一步兜住。
func (s *Service) Start(ctx context.Context, cmd CreateCommand) (*StartResult, error) {
	if !cmd.Category.Valid() {
		return nil, ErrInvalidCommand
	}
	if strings.TrimSpace(cmd.ResourceID) == "" || strings.TrimSpace(cmd.ActorID) == "" {
		return nil, ErrInvalidCommand
	}
	if strings.TrimSpace(cmd.Target.Model) == "" || strings.TrimSpace(cmd.Target.BaseURL) == "" {
		return nil, ErrInvalidCommand
	}
	// 从这一行往后都脱离请求生命周期（理由见 startTimeout 常量注释）。
	// context.WithoutCancel 保留 ctx 上的值（追踪 id 之类），只摘掉取消与截止时间。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()

	// 先探测再建单：连不上平台时一条本地任务都不该留下。
	// 不探测的话，没连内网会走「建单 → 平台超时 → 收口」的老路，用户白等一轮
	// 还可能因为收口失败留下僵尸槽位。
	if prober, ok := s.gateway.(Prober); ok {
		if err := prober.Healthy(ctx); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
		}
	}

	payload, err := json.Marshal(map[string]any{
		"category": cmd.Category, "resource_id": cmd.ResourceID,
		"source": cmd.Source,
		"model":  cmd.Target.Model, "base_url": cmd.Target.BaseURL,
	})
	if err != nil {
		return nil, err
	}
	localID, created, err := s.store.CreateJob(ctx, NewJobRecord{
		Source:     cmd.Source,
		ResourceID: cmd.ResourceID, Category: cmd.Category,
		IdempotencyKey: cmd.IdempotencyKey, RequestPayload: payload,
		ReviewOf: cmd.ReviewOf, ActorID: cmd.ActorID, Status: "QUEUED",
		TargetFingerprint:          cmd.TargetFingerprint,
		AccessLineID:               cmd.AccessLineID,
		ExpectedAccessLineRevision: cmd.ExpectedAccessLineRevision,
	})
	if err != nil {
		return nil, err
	}
	if !created {
		// 同一受测目标已经有一单在跑/排队：不重复向平台发起。
		return &StartResult{LocalJobID: localID, Status: "QUEUED", Deduplicated: true}, nil
	}
	accepted, err := s.gateway.CreateJob(ctx, cmd)
	if err != nil {
		// 平台没受理就必须立刻收口：否则这条任务永远 QUEUED，
		// 一边占着「同一目标只能有一个活跃任务」的槽位（该目标再也发不出去），
		// 一边又因为 external_job_id 为空被轮询永远跳过。
		// 收口失败不能再默默吞掉——那等于把僵尸任务变成静默事故。
		if failErr := s.markFailed(ctx, localID, err.Error()); failErr != nil {
			return nil, errors.Join(err, fmt.Errorf("test platform: mark local job %s failed: %w", localID, failErr))
		}
		return nil, err
	}
	if err := s.store.AttachExternalJob(ctx, localID, accepted.JobID, mapStatus(accepted.Status)); err != nil {
		return &StartResult{LocalJobID: localID, ExternalID: accepted.JobID}, err
	}
	return &StartResult{LocalJobID: localID, ExternalID: accepted.JobID, Status: accepted.Status}, nil
}

// markFailed 把发起失败的任务收成 FAILED。
//
// 用「去掉外层取消 + 重新计时」的上下文：走到这里多半已经因为 startTimeout
// 或者用户关页面而超时，沿用外层 ctx 只会再失败一次，僵尸任务照样留下。
func (s *Service) markFailed(ctx context.Context, localID, reason string) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failGrace)
	defer cancel()
	return s.store.FailJob(cctx, localID, reason)
}

// PollResult 汇总一次轮询。
type PollResult struct {
	Scanned   int
	Completed int
	Failed    int
	Skipped   int
}

// Poll 拉取未终态任务并收口。
func (s *Service) Poll(ctx context.Context, limit int) (PollResult, error) {
	if limit <= 0 {
		limit = 50
	}
	// 顺手收掉「本地建了单、平台任务号一直没回填」的僵尸任务：
	// 它们永远进不了 PendingJobs，不收掉就会一直占着唯一索引里的那个槽位，
	// 让同一受测目标再也发不出去。清理失败不影响本轮收口。
	if cleaner, ok := s.store.(orphanCleaner); ok {
		_, _ = cleaner.FailOrphans(ctx, orphanGrace)
	}
	jobs, err := s.store.PendingJobs(ctx, limit)
	if err != nil {
		return PollResult{}, err
	}
	result := PollResult{Scanned: len(jobs)}
	var firstErr error
	for _, job := range jobs {
		if job.ExternalJobID == "" {
			result.Skipped++ // 尚未拿到平台任务号，等下一轮
			continue
		}
		done, err := s.collect(ctx, job)
		switch {
		case err != nil:
			result.Failed++
			if firstErr == nil {
				firstErr = err
			}
		case done:
			result.Completed++
		default:
			result.Skipped++ // 还在跑
		}
	}
	return result, firstErr
}

// collect 处理单个任务：查状态、终态时下报告并落库。done 表示本轮已收口。
func (s *Service) collect(ctx context.Context, job PendingJob) (bool, error) {
	state, err := s.gateway.GetJob(ctx, job.ExternalJobID)
	if err != nil {
		return false, err
	}
	if !state.Terminal() {
		return false, nil
	}
	var reportJSON, reportMD []byte
	if state.Status == "succeeded" {
		reportJSON, err = s.gateway.DownloadReport(ctx, job.ExternalJobID, "json")
		if err != nil {
			return false, err
		}
		reportMD, _ = s.gateway.DownloadReport(ctx, job.ExternalJobID, "md")
	}
	outcome := Interpret(job.Category, state, reportJSON)
	summary, err := json.Marshal(map[string]any{
		"verdict": state.Verdict, "status": state.Status,
		"connectivity_passed": outcome.ConnectivityPassed,
		"pressure_passed":     outcome.PressurePassed,
		"data_complete":       outcome.DataComplete,
		"report_diagnostics":  ExtractReportDiagnostics(state, reportJSON),
		// 目标/稳态 RPS 只做展示（无对应列，借 response_summary 这个 jsonb 存）。
		"target_rps": nullableString(outcome.TargetRPS),
		"steady_rps": nullableString(outcome.SteadyRPS),
	})
	if err != nil {
		return false, err
	}
	finished := s.clock().UTC()
	if state.FinishedAt != nil {
		finished = state.FinishedAt.UTC()
	}
	_, err = s.store.CompleteJob(ctx, Completion{
		JobID: job.ID, ResourceID: job.ResourceID, ExternalJobID: job.ExternalJobID,
		Category: job.Category, FinalStatus: mapStatus(state.Status), Verdict: state.Verdict,
		Outcome: outcome, ResponseSummary: summary, ReportJSON: reportJSON, ReportMD: reportMD,
		TestedBy: "", FinishedAt: finished,
	})
	return err == nil, err
}

// ApplyCallback 处理平台终态回调。
//
// 幂等：event_id 是平台派生的确定性键（同一任务重复投递同 ID），先登记再处理；
// 已处理过的直接返回 duplicate=true，调用方照常回 2xx（平台 at-least-once）。
//
// 不信任回调内容：登记事件后仍以 GetJob 的平台真值为准再收口，
// 避免伪造/过期载荷直接写库。
func (s *Service) ApplyCallback(ctx context.Context, eventID, externalJobID string, payload []byte) (bool, error) {
	if strings.TrimSpace(eventID) == "" || strings.TrimSpace(externalJobID) == "" {
		return false, ErrInvalidCommand
	}
	fresh, err := s.store.ClaimEvent(ctx, eventID, externalJobID, payload)
	if err != nil {
		return false, err
	}
	if !fresh {
		return true, nil
	}
	job, err := s.store.JobByExternalID(ctx, externalJobID)
	if err != nil {
		return false, err
	}
	if _, err := s.collect(ctx, *job); err != nil {
		return false, err
	}
	return false, nil
}

// mapStatus 把平台状态映射为本地 test_job.status。
func mapStatus(status string) string {
	switch status {
	case "succeeded":
		return "SUCCEEDED"
	case "failed":
		return "FAILED"
	case "aborted":
		return "ABORTED"
	case "canceled":
		return "CANCELED"
	case "running":
		return "RUNNING"
	default:
		return "QUEUED"
	}
}

var decimalPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// FormatDecimal 把浮点转成契约要求的十进制字符串；负数与 NaN 视为缺失。
func FormatDecimal(v float64) *string {
	if v < 0 || v != v {
		return nil
	}
	formatted := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 4, 64), "0"), ".")
	if formatted == "" || !decimalPattern.MatchString(formatted) {
		return nil
	}
	return &formatted
}

// nullableString 让 jsonb 里存 null 而不是空串（下游按 "(response_summary->>'x')" 取时，
// NULL 与空串的处理不一样；空串会被当成"有值但为空"）。
func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
