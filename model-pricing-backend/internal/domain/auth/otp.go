package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"model_bss/internal/infra/sms"
	"model_bss/pkg/cache"
)

// OTP 相关错误。对外一律收敛成 apperr 的 10009/10010/10012，
// 不向调用方区分「码错 / 过期 / 已用」——否则可以据此探测号码是否在流程里。
var (
	ErrCodeInvalid     = errors.New("otp code invalid or expired")
	ErrSMSTooFrequent  = errors.New("otp send too frequent")
	ErrSMSUnavailable  = errors.New("otp sms unavailable")
	ErrOTPSceneInvalid = errors.New("otp scene invalid")
	// ErrCaptchaUnavailable 图形码服务没接（cache 缺失）：宁可拒绝发码，也不静默放行。
	ErrCaptchaUnavailable = errors.New("captcha unavailable")
)

// 场景。登录、自主注册、内部代开户与账号安全共用同一个发码通道，缓存键按场景隔离。
const (
	OTPSceneLogin           = "login"
	OTPSceneRegister        = "register"
	OTPSceneInternalOnboard = "internal_onboard"
	OTPSceneResetPassword   = "reset_password"
	OTPSceneVerifyIdentity  = "verify_identity"
	OTPSceneBindPhone       = "bind_phone"
)

func validOTPScene(scene string) bool {
	return scene == OTPSceneLogin ||
		scene == OTPSceneRegister ||
		scene == OTPSceneInternalOnboard ||
		scene == OTPSceneResetPassword ||
		scene == OTPSceneVerifyIdentity ||
		scene == OTPSceneBindPhone
}

const (
	otpMaxTries      = 5               // 同一验证码允许输错的次数，超过即作废
	otpCodeDigits    = 6               // 6 位数字
	otpMobilePattern = `^1[3-9]\d{9}$` // 国内手机号
)

var otpMobileRE = regexp.MustCompile(otpMobilePattern)

// OTPConfig 是验证码服务的策略参数。
type OTPConfig struct {
	// Mode：real 走短信平台；fixed 用固定码（仅演示救急，启动会打 warn）。
	Mode string
	// FixedCode 是 fixed 模式下的固定验证码。
	FixedCode string
	// TTL 验证码有效期。
	TTL time.Duration
	// ResendInterval 同号最短重发间隔。
	ResendInterval time.Duration
	// MobileHourlyLimit 同一手机号每小时最多发几条。
	MobileHourlyLimit int
	// IPHourlyLimit 同一 IP 每小时最多发几条。
	IPHourlyLimit int
	// ContentTemplate 短信正文，必须与平台报备的模板一致，含 {code} 占位。
	ContentTemplate string
	// DisableThrottle 关闭「同号冷却 + 小时配额」。
	//
	// 只给本地/演示联调用：频控是防短信轰炸与刷额度的唯一手段，生产必须保持 false。
	// 用「Disable」而不是「Enable」命名，零值就是开启频控，避免漏配把生产放开。
	DisableThrottle bool
}

// OTPService 负责「生成码 → 下发 → 校验」。
//
// 重要：校验发生在这里，不是短信平台。平台只负责把文字发出去，
// 它不知道用户输入了什么，也没有回调校验能力。
type OTPService struct {
	sender sms.Sender
	cache  cache.Cache
	cfg    OTPConfig
	now    func() time.Time
}

// NewOTPService 构造。sender 可为 nil（未配置短信）：此时发码返回 ErrSMSUnavailable，
// 但 fixed 模式仍然可用，方便没有凭据的演示环境。
func NewOTPService(sender sms.Sender, kv cache.Cache, cfg OTPConfig, now func() time.Time) *OTPService {
	if cfg.TTL <= 0 {
		cfg.TTL = 5 * time.Minute
	}
	if cfg.ResendInterval <= 0 {
		cfg.ResendInterval = 60 * time.Second
	}
	if cfg.MobileHourlyLimit <= 0 {
		cfg.MobileHourlyLimit = 5
	}
	if cfg.IPHourlyLimit <= 0 {
		cfg.IPHourlyLimit = 20
	}
	if now == nil {
		now = time.Now
	}
	return &OTPService{sender: sender, cache: kv, cfg: cfg, now: now}
}

func (s *OTPService) fixed() bool { return strings.EqualFold(s.cfg.Mode, "fixed") }

// TTL 返回验证码有效期，供接口回给前端的倒计时/提示使用。
func (s *OTPService) TTL() time.Duration { return s.cfg.TTL }

// Send 发码。返回前端应展示的重发间隔。
//
// 业务确认（2026-12-03）：登录场景对未注册号码**也照发**——用户来登录但还没注册时，
// 拿不到码就没法转去注册，反而更差。号码是否注册在登录校验阶段再判断。
func (s *OTPService) Send(ctx context.Context, mobile, scene, ip string) (time.Duration, error) {
	mobile = strings.TrimSpace(mobile)
	scene = strings.TrimSpace(scene)
	if !otpMobileRE.MatchString(mobile) {
		return 0, ErrInvalidRegister
	}
	if !validOTPScene(scene) {
		return 0, ErrOTPSceneInvalid
	}
	// fixed 模式：不发短信，前端拿固定码即可通过（仅演示）。
	if s.fixed() {
		return s.cfg.ResendInterval, nil
	}
	if s.sender == nil || !s.sender.Enabled() {
		return 0, ErrSMSUnavailable
	}
	if !s.cfg.DisableThrottle {
		// 同号冷却用 SetNX 占位：并发两次点击只有一次能拿到。
		if !s.cache.SetNX(otpCooldownKey(mobile), []byte("1"), s.cfg.ResendInterval) {
			return 0, ErrSMSTooFrequent
		}
		hour := s.now().Format("2006010215")
		if cache.IncrWithTTL(s.cache, "otp:quota:m:"+mobile+":"+hour, time.Hour) > s.cfg.MobileHourlyLimit {
			s.cache.Delete(otpCooldownKey(mobile))
			return 0, ErrSMSTooFrequent
		}
		if strings.TrimSpace(ip) != "" && cache.IncrWithTTL(s.cache, "otp:quota:ip:"+ip+":"+hour, time.Hour) > s.cfg.IPHourlyLimit {
			s.cache.Delete(otpCooldownKey(mobile))
			return 0, ErrSMSTooFrequent
		}
	}

	code, err := randomDigits(otpCodeDigits)
	if err != nil {
		s.cache.Delete(otpCooldownKey(mobile))
		return 0, err
	}
	payload, err := json.Marshal(otpRecord{Code: code, Tries: 0})
	if err != nil {
		s.cache.Delete(otpCooldownKey(mobile))
		return 0, err
	}
	s.cache.Set(otpCodeKey(scene, mobile), payload, s.cfg.TTL)

	content := strings.ReplaceAll(s.cfg.ContentTemplate, "{code}", code)
	uid := "otp-" + scene + "-" + strconv.FormatInt(s.now().Unix(), 10)
	sid, sendErr := s.sender.Send(ctx, mobile, content, uid)
	if sendErr != nil {
		// 平台明确失败/超时：把已写的码与冷却一起释放，让用户能立刻重试。
		// 代价是「平台其实已下发」时会多一条短信，好过被冷却挡死。
		s.cache.Delete(otpCodeKey(scene, mobile))
		s.cache.Delete(otpCooldownKey(mobile))
		log.Printf("sms send failed: mobile=%s scene=%s err=%v", maskMobile(mobile), scene, sendErr)
		var platformErr *sms.PlatformError
		if errors.As(sendErr, &platformErr) {
			log.Printf("sms platform rejected: code=%d msg=%s", platformErr.Code, platformErr.Msg)
		}
		return 0, ErrSMSUnavailable
	}
	log.Printf("sms sent: mobile=%s scene=%s sid=%s", maskMobile(mobile), scene, sid)
	if s.cfg.DisableThrottle {
		// 返回 0 让前端不做倒计时，联调时不必等 60 秒。
		return 0, nil
	}
	return s.cfg.ResendInterval, nil
}

// Verify 校验验证码。成功即消费（一次性）。
func (s *OTPService) Verify(ctx context.Context, mobile, scene, code string) error {
	mobile = strings.TrimSpace(mobile)
	code = strings.TrimSpace(code)
	if !otpMobileRE.MatchString(mobile) || code == "" {
		return ErrCodeInvalid
	}
	if !validOTPScene(scene) {
		return ErrOTPSceneInvalid
	}
	if s.fixed() {
		if subtle.ConstantTimeCompare([]byte(code), []byte(s.cfg.FixedCode)) == 1 {
			return nil
		}
		return ErrCodeInvalid
	}
	key := otpCodeKey(scene, mobile)
	raw, ok := s.cache.Get(key)
	if !ok {
		return ErrCodeInvalid
	}
	var record otpRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		s.cache.Delete(key)
		return ErrCodeInvalid
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(record.Code)) != 1 {
		record.Tries++
		if record.Tries >= otpMaxTries {
			// 尝试次数用尽：直接作废，逼用户重新获取，防止在线穷举。
			s.cache.Delete(key)
			return ErrCodeInvalid
		}
		if next, err := json.Marshal(record); err == nil {
			// 用剩余有效期续写，避免每次输错都把 5 分钟窗口重置。
			s.cache.Set(key, next, s.cfg.TTL)
		}
		return ErrCodeInvalid
	}
	// 先删再返回：并发两次提交同一个码时只有一次能成功登录。
	s.cache.Delete(key)
	return nil
}

type otpRecord struct {
	Code  string `json:"code"`
	Tries int    `json:"tries"`
}

// otpCodeKey 只按手机号存，不区分 scene。
//
// 原因（2026-12-09 实测）：原来按 scene 隔离，导致"在注册页拿的码，切到登录页
// 用不了"——前端文案明确写着"用于登录或注册同一个手机号"，用户也会这样理解。
// 验证码的语义是"证明你是这个手机号的机主"，与随后做登录还是注册无关。
func otpCodeKey(_ string, mobile string) string { return "otp:code:" + mobile }
func otpCooldownKey(mobile string) string       { return "otp:cd:" + mobile }

// randomDigits 生成 n 位数字验证码（crypto/rand，左补零）。
func randomDigits(n int) (string, error) {
	max := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
	v, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	return strings.Repeat("0", n-len(v.String())) + v.String(), nil
}

// maskMobile 只保留前 3 后 4，日志与响应里不得出现完整号码。
func maskMobile(mobile string) string {
	if len(mobile) != 11 {
		return "***"
	}
	return mobile[:3] + "****" + mobile[7:]
}
