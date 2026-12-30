// Package config 负责应用配置的加载：configs/config.yaml 为默认值来源，
// 环境变量以 MODEL_BSS_ 为前缀覆盖同名键（详见 internal/infra/config/env.go）。
package config

import (
	"time"
)

// Config 是应用全部配置的聚合。当前阶段（骨架）只实际使用 Server / Database / Log，
// 其余字段为后续阶段预留，避免配置结构随模块推进反复迁移。
type Config struct {
	Server       Server       `mapstructure:"server"`
	Database     Database     `mapstructure:"db"`
	Redis        Redis        `mapstructure:"redis"`
	Auth         Auth         `mapstructure:"auth"`
	Log          Log          `mapstructure:"log"`
	Worker       Worker       `mapstructure:"worker"`
	Docs         Docs         `mapstructure:"docs"`
	Features     Features     `mapstructure:"features"`
	TestPlatform TestPlatform `mapstructure:"test_platform"`
	BSSAgent     BSSAgent     `mapstructure:"-" json:"-"`
	// SMS 是供应商注册/登录的短信验证码通道配置。
	SMS SMS `mapstructure:"sms"`
	// FormalConfig 正式接口配置的环境策略（演示域名白名单等）。
	FormalConfig FormalConfig `mapstructure:"formal_config"`
	// ResourceAccessKey is the base64-encoded 32-byte key for resource access line credentials.
	ResourceAccessKey string  `mapstructure:"resource_access_key" json:"-"`
	Uploads           Uploads `mapstructure:"uploads"`
}

// Uploads 是门户上传文件的落盘配置（2026-10-27，供应商账户设置用）。
// 目录不存在时由使用方自动创建；库里只存相对路径，换机器/换卷不用改数据。
type Uploads struct {
	Dir string `mapstructure:"dir"`
}

// TestPlatform 是外部测试平台（open-api v1）的连接配置。
//
// Enable 只是"允许出站"的开关：BaseURL 或 Token 为空时，运行装配会直接跳过，
// 不会因为没配平台而让服务起不来（测试是旁路能力，不该阻断主链路）。
// Token 属于密钥，只写在被 .gitignore 忽略的 configs/config.yaml 或环境变量里，
// config.example.yaml 只保留占位。
// FormalConfig 是正式接口配置（供应商生产平台）相关的环境策略。

// SMS 是短信验证码通道配置。
//
// 平台只负责发送，**不参与校验**：验证码由本服务生成、存缓存、自己比对。
// Mode=fixed 是演示救急用的固定码开关，生产必须 real。
type SMS struct {
	// Mode：real | fixed
	Mode string `mapstructure:"mode"`
	// Enable 允许出站；false 时发码返回「短信服务暂不可用」。
	Enable bool `mapstructure:"enable"`
	// Domain 不带 scheme，例如 api.sms.caih.com。
	Domain string `mapstructure:"domain"`
	// ResolveIP 非空时强制解析到该 IP（绕过内网 DNS 劫持），空则走系统 DNS。
	ResolveIP string `mapstructure:"resolve_ip"`
	// ClientID 是子账号（d 开头 6 位）。
	ClientID string `mapstructure:"client_id"`
	// Password 是密钥，只写 config.yaml 或 MODEL_BSS_SMS_PASSWORD。
	Password string `mapstructure:"password"`
	// Sign 是已报备的签名（不含【】），拼进正文开头。
	Sign string `mapstructure:"sign"`
	// Template 是已报备的正文模板，含 {code} 占位。
	Template string `mapstructure:"template"`
	// SignMode 见 sms.SignModeWithCommon / payload_only。
	SignMode string `mapstructure:"sign_mode"`
	// Timeout 单次请求超时。
	Timeout time.Duration `mapstructure:"timeout"`
	// OTPTTL 验证码有效期。
	OTPTTL time.Duration `mapstructure:"otp_ttl"`
	// ResendInterval 同号最短重发间隔。
	ResendInterval time.Duration `mapstructure:"resend_interval"`
	// MobileHourlyLimit 同号每小时上限。
	MobileHourlyLimit int `mapstructure:"mobile_hourly_limit"`
	// IPHourlyLimit 同 IP 每小时上限。
	IPHourlyLimit int `mapstructure:"ip_hourly_limit"`
	// FixedCode 是 fixed 模式下的固定验证码。
	FixedCode string `mapstructure:"fixed_code"`
	// DisableThrottle 关闭同号冷却与小时配额，仅本地联调使用；生产必须 false。
	DisableThrottle bool `mapstructure:"disable_throttle"`
}

type FormalConfig struct {
	// DemoAllowedHosts 是**演示域名白名单**（任务 13 / D8-b）：命中时只跳过
	// 「公网可解析」这一项，https、禁 query/fragment/内嵌凭据、禁私网 IP 一律照旧。
	// ⚠️ 演示用途：当前演示环境带 *.example.com；**生产必须清空**。
	DemoAllowedHosts []string `mapstructure:"demo_allowed_hosts"`
}

// BSSAgent contains only outbound capture credentials. Never forward a user session.
type BSSAgent struct {
	Enable         bool   `mapstructure:"enable"`
	BaseURL        string `mapstructure:"base_url"`
	ExecutionToken string `mapstructure:"execution_token" json:"-"`
}

type TestPlatform struct {
	// Internal retests use the platform pool/quota, separate from supplier credentials.
	InternalBaseURL string `mapstructure:"internal_base_url"`
	InternalAPIKey  string `mapstructure:"internal_api_key"`
	// InternalModel 是内部补测时传给平台的模型名。
	//
	// 平台要求 `vendor/model` 形式，而且 `base_url=demo` 只接受平台预置的
	// demo 模型（如 `demo/deepseek-v4`）。BSS 侧标准模型的 official_id
	// 通常是 `claude-sonnet-4` 这种没有厂商前缀的名字，直接传会被平台
	// 判 400「非 demo 模型不能使用 demo 地址」。留空表示沿用 official_id。
	InternalModel string `mapstructure:"internal_model"`
	// StressTemplate 是平台上的压测模板名（如 bss压力测试02）。
	// 启动时拉取一次模板参数，压测按模板发单，避免我们这边硬编码过期参数。
	StressTemplate string `mapstructure:"stress_template"`
	// Simulate 是「Demo 演示用」兜底开关，**默认必须关闭**（线上部署保持 false）：
	// 开启后，供应商门户在测试平台未接入时，对合法配置组产出一条 source=SIMULATED 的
	// PASS 证据（规则 12「Demo 在配置及必填字段合法时默认模拟通过」）。
	// 它只影响**提交前的本地连通模拟**；内部直连测试与运营测试仍必须真发请求（规则 11）。
	Simulate bool   `mapstructure:"simulate"`
	Enable   bool   `mapstructure:"enable"`
	BaseURL  string `mapstructure:"base_url"`
	Token    string `mapstructure:"token"`
	// WebhookSecret 用于校验回调 X-Signature；为空时回调路由不注册（只靠轮询）。
	WebhookSecret string        `mapstructure:"webhook_secret"`
	Timeout       time.Duration `mapstructure:"timeout"`
	PollInterval  time.Duration `mapstructure:"poll_interval"`
	PollLimit     int           `mapstructure:"poll_limit"`
	ReportDir     string        `mapstructure:"report_dir"`
	// StressMinSuccessRate 是压测「有效成功率」的要求值（0..1，默认 0.995 = 99.5%）。
	//
	// 只用于**生成提示文案**（"有效成功率 9.0%，低于要求 99.5%"）；
	// 压测是否通过一律以平台回传的 pressure_passed 为准，本地不重算判定。
	// 阈值集中在这一处，前端/后端不要再各写一份 99.5%。
	StressMinSuccessRate float64 `mapstructure:"stress_min_success_rate"`
}

// Features 是"模块开关"（重构收敛用）：true = 对外保留，false = 不暴露（路由返回 404）。
//
// 设计原则：
//   - 代码里默认 true（保持现有行为，不让配置缺失导致接口凭空消失）；
//   - configs/config.yaml 里把原型 v0.19 用不到的模块显式置 false；
//   - 只"隐藏入口"，不删代码、不删表——未来要回归时改回 true 即可。
//
// 开关按"业务模块"分组，不按单个接口；但拦截时精确到路由 pattern（c.FullPath()），
// 避免误伤同前缀下仍要保留的接口（例如 /model-applications 的提交保留、只关 decision）。
type Features struct {
	Approval              bool `mapstructure:"approval"`                // 审批/变更单/model-application 决策
	Cost                  bool `mapstructure:"cost"`                    // 成本四因子/成本基线/机会/对比/锁主供
	LegacyPriceSync       bool `mapstructure:"legacy_price_sync"`       // 旧官方价同步 job/staging
	PricingPolicy         bool `mapstructure:"pricing_policy"`          // 定价策略 M6
	PriceUpconduction     bool `mapstructure:"price_upconduction"`      // 涨价传导
	SupplierQuoteApproval bool `mapstructure:"supplier_quote_approval"` // 供应商报价的审批/异常/追溯动作
	SpecialPrice          bool `mapstructure:"special_price"`           // 客户特价审批/刷新
	FinanceLegacy         bool `mapstructure:"finance_legacy"`          // 汇率/账户/汇率锁
	CustomerPortal        bool `mapstructure:"customer_portal"`         // 客户自助门户（登录保留）

	// TechnicalAdmissionBusinessPrecondition 是「技术办理的商务前置」（规则 14）行为开关，
	// **不属于路由拦截**（不进 featureRules，也不会让任何接口 404）：
	//   false（默认）= 完成技术办理不校验合同/授信，与任务 13 之前的行为一致；
	//   true         = 要求该供应商存在 ACTIVE 合同或有当前有效版本的授信，否则 409。
	// 默认关闭的原因见 config.example.yaml：演示环境 0 条 ACTIVE 合同，默认打开会把
	// 「登记正式配置 → 绑定 → 完成技术办理」整条链路卡死在演示现场。
	TechnicalAdmissionBusinessPrecondition bool `mapstructure:"technical_admission_business_precondition"`
}

// IsEnabled 按模块名取开关；未知模块默认 true（宁可不误关）。
func (f Features) IsEnabled(name string) bool {
	switch name {
	case "approval":
		return f.Approval
	case "cost":
		return f.Cost
	case "legacy_price_sync":
		return f.LegacyPriceSync
	case "pricing_policy":
		return f.PricingPolicy
	case "price_upconduction":
		return f.PriceUpconduction
	case "supplier_quote_approval":
		return f.SupplierQuoteApproval
	case "special_price":
		return f.SpecialPrice
	case "finance_legacy":
		return f.FinanceLegacy
	case "customer_portal":
		return f.CustomerPortal
	case "technical_admission_business_precondition":
		return f.TechnicalAdmissionBusinessPrecondition
	default:
		return true
	}
}

// EnabledNames 返回已打开的模块名（按声明顺序）。
// 用途只有一个：启动日志把「到底开了哪些模块」打出来，避免线上配置缺段时无声无息。
func (f Features) EnabledNames() []string {
	items := []struct {
		name string
		on   bool
	}{
		{"approval", f.Approval},
		{"cost", f.Cost},
		{"legacy_price_sync", f.LegacyPriceSync},
		{"pricing_policy", f.PricingPolicy},
		{"price_upconduction", f.PriceUpconduction},
		{"supplier_quote_approval", f.SupplierQuoteApproval},
		{"special_price", f.SpecialPrice},
		{"finance_legacy", f.FinanceLegacy},
		{"customer_portal", f.CustomerPortal},
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		if item.on {
			names = append(names, item.name)
		}
	}
	return names
}

// AnyEnabled 是否至少打开一个模块。
// 全部关闭通常意味着配置文件里没有 features 段（缺段等价于全关，viper 不会报错），
// 这时 46 条模块路由会统一返回 404 —— 启动时要显式告警，别等到验收才排查。
func (f Features) AnyEnabled() bool { return len(f.EnabledNames()) > 0 }

// Docs 在线接口调试页（Swagger UI）配置。
// 默认开启（见 env.go 的 viper.SetDefault）：这是个内部 BSS 系统，联调期前后端都要用。
// 生产部署请显式置 false（docs.enable=false 或 MODEL_BSS_DOCS_ENABLE=false）。
type Docs struct {
	Enable bool `mapstructure:"enable"`
}

// Worker 后台任务调度配置（阶段 6a）。
// 单源纪律：worker 是进程级基础设施，开关/频率只在这里配，**不进 sys_config**
// （sys_config 只放业务参数：宽限期、异常阈值、补录上限等）。
type Worker struct {
	Enable bool       `mapstructure:"enable"`
	Jobs   WorkerJobs `mapstructure:"jobs"`
}

// WorkerJobs 是各任务的独立开关与频率。
// 每日任务的 daily 按 db.timezone（Asia/Shanghai）解析，不用 UTC。
type WorkerJobs struct {
	ActivateQuote    JobConfig `mapstructure:"activate_quote"`
	QuoteExpireScan  JobConfig `mapstructure:"quote_expire_scan"`
	QuoteExpireFinal JobConfig `mapstructure:"quote_expire_final"`
	QuoteAnomalyScan JobConfig `mapstructure:"quote_anomaly_scan"`
	CostRecalc       JobConfig `mapstructure:"cost_recalc"`
	EventDeliver     JobConfig `mapstructure:"event_deliver"`
	PlanReminder     JobConfig `mapstructure:"plan_reminder"`
}

// JobConfig 是单个任务的配置。
// Interval > 0 时为分钟级轮询任务；Daily 非空（"HH:MM"）时为每日任务（cron_lock 防重）。
type JobConfig struct {
	Enable   bool          `mapstructure:"enable"`
	Interval time.Duration `mapstructure:"interval"`
	Daily    string        `mapstructure:"daily"`
}

// Server HTTP 服务配置。
type Server struct {
	Host         string        `mapstructure:"host"`
	Port         int           `mapstructure:"port"`
	Mode         string        `mapstructure:"mode"`          // debug | release
	Timeout      time.Duration `mapstructure:"timeout"`       // HTTP read/write 超时
	AllowOrigins []string      `mapstructure:"allow_origins"` // CORS 允许的前端域名
}

// Database PostgreSQL 连接配置。
type Database struct {
	Host          string        `mapstructure:"host"`
	Port          int           `mapstructure:"port"`
	User          string        `mapstructure:"user"`
	Password      string        `mapstructure:"password"`
	DBName        string        `mapstructure:"dbname"`
	SSLMode       string        `mapstructure:"sslmode"`
	TimeZone      string        `mapstructure:"timezone"`     // 仅影响连接时区展示；生效判定一律 Asia/Shanghai
	MaxOpen       int           `mapstructure:"max_open"`     // 连接池上限
	MaxIdle       int           `mapstructure:"max_idle"`     // 空闲连接上限
	MaxLifetime   time.Duration `mapstructure:"max_lifetime"` // 连接最大存活时间
	SlowThreshold time.Duration `mapstructure:"slow_threshold"`
}

// Redis 配置。Redis 为可选组件：enable=false 时降级为进程内实现（见 SysDesign §12）。
type Redis struct {
	Enable   bool   `mapstructure:"enable"`
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}

// Auth 认证相关配置，骨架阶段仅保留结构，鉴权中间件在第 2 步实现。
type Auth struct {
	TokenSecret  string        `mapstructure:"token_secret"`
	AccessTTL    time.Duration `mapstructure:"access_ttl"`
	RefreshTTL   time.Duration `mapstructure:"refresh_ttl"`
	MaxLoginFail int           `mapstructure:"max_login_fail"`
	LockDuration time.Duration `mapstructure:"lock_duration"`
}

// Log 日志配置。
type Log struct {
	Level  string `mapstructure:"level"`  // debug | info | warn | error
	Format string `mapstructure:"format"` // console | json
	File   string `mapstructure:"file"`   // 预留，当前输出到 stdout
}
