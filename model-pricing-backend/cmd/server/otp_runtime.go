package main

import (
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"model_bss/internal/domain/auth"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/sms"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/pkg/cache"
)

// newCaptchaService 装配图形验证码服务（与 OTP 同源：进程内 cache，不引入 Redis）。
//
// 每次启动都是全新缓存，重启后未用的图形码自然失效——这正是我们要的。
func newCaptchaService() *auth.CaptchaService {
	return auth.NewCaptchaService(cache.New())
}

// newObjectStore 装配腾讯云 COS 对象存储（营业执照/资质这类"按 key 存对象"的上传）。
//
// 没配齐环境变量时返回 nil 并 **warn 一次**：调用方会自动退回本地磁盘，
// 开发和演示环境不需要凭据也能跑，但日志里必须能看出"现在文件是落本地的"。
func newObjectStore(log *zap.Logger) *supplyfiles.COSObjectStore {
	store, err := supplyfiles.NewCOSObjectStoreFromEnv()
	if err != nil {
		log.Warn("COS 未配置，上传文件将写入本地磁盘（COS_SECRET_ID/COS_SECRET_KEY/COS_REGION/COS_BUCKET）",
			zap.Error(err))
		return nil
	}
	log.Info("COS 对象存储已启用", zap.String("bucket", os.Getenv("COS_BUCKET")), zap.String("region", os.Getenv("COS_REGION")))
	return store
}

// newOTPService 装配短信验证码服务。
//
// 失败策略与测试平台一致：这是旁路能力，配置不全会让「发码」不可用，
// 但不能让服务起不来。fixed 模式（固定码）只用于本地演示，启动必须打 warn。
func newOTPService(cfg *config.Config, log *zap.Logger) *auth.OTPService {
	if cfg == nil {
		return nil
	}
	smsCfg := cfg.SMS
	mode := strings.TrimSpace(strings.ToLower(smsCfg.Mode))
	if mode == "" {
		mode = "real"
	}

	var sender sms.Sender
	if smsCfg.Enable && mode != "fixed" {
		client, err := sms.New(sms.Config{
			Domain:    smsCfg.Domain,
			ClientID:  smsCfg.ClientID,
			Password:  smsCfg.Password,
			Timeout:   smsCfg.Timeout,
			ResolveIP: smsCfg.ResolveIP,
			SignMode:  smsCfg.SignMode,
		})
		if err != nil {
			log.Warn("sms outbound disabled: client_id/password/domain not configured", zap.Error(err))
		} else {
			sender = client
			log.Info("sms outbound enabled",
				zap.String("domain", smsCfg.Domain),
				zap.String("sign_mode", smsCfg.SignMode),
				// 只打长度，不打印密钥本身。
				zap.Int("password_len", len(smsCfg.Password)))
		}
	}
	if mode == "fixed" {
		log.Warn("短信验证码使用固定码（sms.mode=fixed），仅限演示环境；生产必须改为 real")
	}

	return auth.NewOTPService(sender, cache.New(), auth.OTPConfig{
		Mode:              mode,
		FixedCode:         smsCfg.FixedCode,
		TTL:               smsCfg.OTPTTL,
		ResendInterval:    smsCfg.ResendInterval,
		MobileHourlyLimit: smsCfg.MobileHourlyLimit,
		IPHourlyLimit:     smsCfg.IPHourlyLimit,
		ContentTemplate:   smsCfg.Template,
		DisableThrottle:   smsCfg.DisableThrottle,
	}, time.Now)
}
