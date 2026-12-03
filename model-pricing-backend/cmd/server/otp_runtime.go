package main

import (
	"strings"
	"time"

	"go.uber.org/zap"

	"model_bss/internal/domain/auth"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/sms"
	"model_bss/pkg/cache"
)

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
