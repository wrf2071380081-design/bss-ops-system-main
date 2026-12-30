// Package config 中本文件定义环境变量与配置键的映射关系，以及负责加载的 Load 函数。
//
// 所有环境变量一律使用 MODEL_BSS_ 前缀，避免与机器上的其他程序冲突。
// 映射方式：MODEL_BSS_DB_HOST -> db.host，即去掉前缀后 "." 与 "_" 互换。
// 特例：MODEL_BSS_DB_NAME 映射到 db.dbname（与 YAML 中的键名约定一致）。
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// envPrefix 是所有应用环境变量必须携带的统一前缀。
const envPrefix = "MODEL_BSS_"

// keyReplacer 将环境变量名（MODEL_BSS_DB_HOST）转换为配置键（db.host）。
var keyReplacer = strings.NewReplacer(".", "_")

// Load 按以下顺序加载配置，后加载的覆盖先加载的：
//  1. configs/config.yaml（若存在）
//  2. 前缀为 MODEL_BSS_ 的环境变量
//
// 配置文件路径可通过环境变量 MODEL_BSS_CONFIG 指定（默认 "configs/config.yaml"）。
func Load() (*Config, error) {
	v := viper.New()

	v.SetConfigFile(configPath())
	v.SetEnvPrefix(strings.TrimSuffix(envPrefix, "_"))
	v.SetEnvKeyReplacer(keyReplacer)

	// 显式绑定关键键位，确保环境变量优先级高于配置文件。
	bindings := map[string]string{
		"server.port":         "MODEL_BSS_HTTP_PORT",
		"db.host":             "MODEL_BSS_DB_HOST",
		"db.port":             "MODEL_BSS_DB_PORT",
		"db.user":             "MODEL_BSS_DB_USER",
		"db.password":         "MODEL_BSS_DB_PASSWORD",
		"db.dbname":           "MODEL_BSS_DB_NAME",
		"db.sslmode":          "MODEL_BSS_DB_SSLMODE",
		"db.timezone":         "MODEL_BSS_TZ",
		"docs.enable":         "MODEL_BSS_DOCS_ENABLE",
		"resource_access_key": "MODEL_BSS_RESOURCE_ACCESS_KEY",
		// 门户上传目录（2026-10-27）：configs/config.yaml 被忽略，默认值必须落在代码里。
		"uploads.dir": "MODEL_BSS_UPLOAD_DIR",
		// 测试平台地址（2026-12-09）：公网部署要换成对外域名，但测试服务器还在用内网地址，
		// 所以只做"可覆盖"，不改 yaml 里的值。前端「查看平台任务」的跳转也读这一个配置
		// （main.go → supplyRoutes.TestPlatformBaseURL → /reports/:id/platform-link）。
		"test_platform.base_url": "MODEL_BSS_TEST_PLATFORM_BASE_URL",
	}

	// 在线接口调试页（Swagger UI）默认开启：内部 BSS 系统，前后端联调期都要用。
	// 生产用 docs.enable=false 或 MODEL_BSS_DOCS_ENABLE=false 显式关掉。
	// 放在这里而不是配置文件里，是因为 configs/config.yaml 被 .gitignore 忽略（含密码），
	// 默认值必须落在代码里才能对所有人都生效。
	v.SetDefault("docs.enable", true)

	// 上传目录默认落到服务进程工作目录下的 var/uploads（与 bin/test-reports 同思路），
	// 生产用 uploads.dir 或 MODEL_BSS_UPLOAD_DIR 显式指向独立卷。
	v.SetDefault("uploads.dir", "var/uploads")

	// 压测「有效成功率」要求值（2026-12-09）：只用于文案，不参与判定。
	v.SetDefault("test_platform.stress_min_success_rate", 0.995)

	// worker 默认开启（同理：configs/config.yaml 被 .gitignore 忽略，前端同事 clone 后
	// 没有这个文件，worker.enable 会落到 Go 零值 false → worker 不启动 → 成本重算不跑）。
	// 生产可用 worker.enable=false 或 MODEL_BSS_WORKER_ENABLE=false 显式关掉。
	// 默认值只覆盖默认开启的两个 job（activate_quote / cost_recalc），其余三个（quote_expire_*）
	// 默认关闭（零值 false），与 configs/config.yaml 的意图一致。
	v.SetDefault("worker.enable", true)
	v.SetDefault("worker.jobs.activate_quote.enable", true)
	v.SetDefault("worker.jobs.activate_quote.interval", time.Minute)
	v.SetDefault("worker.jobs.cost_recalc.enable", true)
	v.SetDefault("worker.jobs.cost_recalc.interval", time.Minute)
	v.SetDefault("worker.jobs.event_deliver.enable", true)
	v.SetDefault("worker.jobs.event_deliver.interval", time.Minute)
	v.SetDefault("worker.jobs.plan_reminder.enable", true)
	v.SetDefault("worker.jobs.plan_reminder.interval", time.Minute)

	// 测试平台（open-api v1）：默认值只给"安全的空壳"，地址与 token 必须由
	// configs/config.yaml 或环境变量提供；缺任何一个，运行装配会跳过出站调用。
	v.SetDefault("test_platform.enable", true)
	v.SetDefault("test_platform.timeout", 30*time.Second)
	// 结果轮询周期。测试平台侧通常 1-2 秒就出结果，15 秒只会让「测试已完成」
	// 在 BSS 这边迟迟不显示（用户感受是"平台很快、我们很慢"）。
	// 3 秒是延迟与平台压力的折中：每轮只查 ≤PollLimit 条待收口任务。
	v.SetDefault("test_platform.poll_interval", 3*time.Second)
	v.SetDefault("test_platform.poll_limit", 50)
	v.SetDefault("test_platform.report_dir", "bin/test-reports")
	v.SetDefault("test_platform.internal_base_url", "")
	v.SetDefault("test_platform.internal_api_key", "")

	// 短信验证码（供应商注册/登录）。
	// 凭据不落默认值：client_id / password 只能写在 config.yaml 或环境变量里，
	// 缺失时发码接口返回「短信服务暂不可用」，服务照常启动。
	v.SetDefault("sms.mode", "real")
	v.SetDefault("sms.enable", true)
	v.SetDefault("sms.domain", "api.sms.caih.com")
	v.SetDefault("sms.timeout", 10*time.Second)
	v.SetDefault("sms.sign_mode", "with_common")
	v.SetDefault("sms.otp_ttl", 5*time.Minute)
	v.SetDefault("sms.resend_interval", 60*time.Second)
	v.SetDefault("sms.mobile_hourly_limit", 5)
	v.SetDefault("sms.ip_hourly_limit", 20)
	v.SetDefault("sms.fixed_code", "1234")
	v.SetDefault("sms.disable_throttle", false)
	v.SetDefault("sms.sign", "中国东信")
	// 正文必须与平台报备模板逐字一致（含【签名】与中文标点），否则平台返回模板匹配失败。
	v.SetDefault("sms.template", "【中国东信】您的BSS验证码为：{code}，5分钟内有效，请勿泄露与他人。")

	// 模块开关（重构收敛）：原型 v0.19 用不到的模块默认关闭，路由返回 404。
	// configs/config.yaml 被 .gitignore 忽略，默认值必须落在代码里；
	// 要恢复某模块，改这里/配置为 true 即可（代码与表都还在，不删）。
	// 可用环境变量覆盖：MODEL_BSS_FEATURES_COST=true 等（AutomaticEnv 会映射成 features.cost）。
	v.SetDefault("features.approval", false)
	v.SetDefault("features.cost", false)
	v.SetDefault("features.legacy_price_sync", false)
	v.SetDefault("features.pricing_policy", false)
	v.SetDefault("features.price_upconduction", false)
	v.SetDefault("features.supplier_quote_approval", false)
	v.SetDefault("features.special_price", false)
	v.SetDefault("features.finance_legacy", false)
	v.SetDefault("features.customer_portal", false)

	for key, env := range bindings {
		if err := v.BindEnv(key, env); err != nil {
			return nil, fmt.Errorf("bind env %s to %s: %w", env, key, err)
		}
	}
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	cfg.BSSAgent = loadBSSAgent(v)
	return &cfg, nil
}

// Docker uses the example config for local DB, SMS and worker defaults. Only
// read bss_agent from the optional private file, never merge the entire file.
func loadBSSAgent(v *viper.Viper) BSSAgent {
	if path := os.Getenv("MODEL_BSS_AGENT_CONFIG_FILE"); path != "" {
		v = viper.New()
		v.SetConfigFile(path)
		if err := v.ReadInConfig(); err != nil {
			return BSSAgent{}
		}
	}
	var agent BSSAgent
	if err := v.UnmarshalKey("bss_agent", &agent); err != nil || !agent.Enable {
		return BSSAgent{}
	}
	return agent
}

// configPath 返回配置文件位置；MODEL_BSS_CONFIG 可覆盖，默认 configs/config.yaml。
func configPath() string {
	if p := strings.TrimSpace(os.Getenv("MODEL_BSS_CONFIG")); p != "" {
		return p
	}
	return "configs/config.yaml"
}
