// Package auth 的 service.go：登录、登出与权限包装配。
// 设计文档 §3.1：登录一次装配权限包并快照进 login_session.role_snapshot；
// token 用 crypto/rand 32 字节生成 hex，明文只在登录响应出现一次，库中只存 sha256。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/perm"
)

// FailLimiter 抽象登录失败计数（pkg/cache 实现）。
type FailLimiter interface {
	// Incr 对 key 自增并设置 TTL，返回当前累计值。
	Incr(key string, ttl time.Duration) int
	// Get 读取当前计数（用于超限预检，不自增）。
	Get(key string) int
	// Reset 清除某个 key 的计数（登录成功后调用）。
	Reset(key string)
}

// TimeFunc 可注入时钟，便于单测锁定/过期逻辑（默认 time.Now）。
type TimeFunc func() time.Time

// SessionTTLDefault 会话默认有效期（12h），供中间件滑动续期引用。
const SessionTTLDefault = 12 * time.Hour

// Service 是登录/登出的领域服务。
type Service struct {
	store Store
	limit FailLimiter
	now   TimeFunc
	cfg   Config
	// otp 是短信验证码服务；nil 时退回旧的固定码比对（仅便于单测与未配置环境）。
	otp *OTPService
}

// WithOTP 注入短信验证码服务。传 nil 表示继续用固定码（devSMSCode）。
func (s *Service) WithOTP(otp *OTPService) *Service {
	s.otp = otp
	return s
}

// Config 控制登录安全参数。
type Config struct {
	// MaxLoginFail 同一 login_id 连续失败多少次后锁定（默认 5）。
	MaxLoginFail int
	// LockTTL 锁定窗口（默认 15 分钟）。
	LockTTL time.Duration
	// SessionTTL 会话有效期（默认 12 小时）。
	SessionTTL time.Duration
	// MaxIPFail 同一 IP 15 分钟内失败多少次后拦截（默认 50）。
	MaxIPFail int
}

// NewService 构造登录服务。
func NewService(store Store, limit FailLimiter, cfg Config) *Service {
	if cfg.MaxLoginFail <= 0 {
		cfg.MaxLoginFail = 5
	}
	if cfg.LockTTL <= 0 {
		cfg.LockTTL = 15 * time.Minute
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 12 * time.Hour
	}
	if cfg.MaxIPFail <= 0 {
		cfg.MaxIPFail = 50
	}
	return &Service{store: store, limit: limit, now: time.Now, cfg: cfg}
}

// Login 执行账号密码登录：
//  1. IP 维度软限流 + login_id 锁定预检（超阈值 → ErrLoginLocked）
//  2. 定位账号；账号不存在**不做失败计数**（防止随机 login_id 打爆缓存）
//  3. 主体冻结/停用检查 → ErrAccountFrozen / ErrAccountInactive
//  4. bcrypt 比对失败 → 计数
//  5. 成功 → 清零计数 → 装配权限包 → 建会话 → 返回 token + 快照
func (s *Service) Login(ctx context.Context, portal, loginID, password, clientIP string) (*LoginResult, error) {
	// 供应商走手机号登录时 loginID 也是手机号，归一化后查；内部账号是拼音/手机号，去掉空格无副作用。
	if strings.EqualFold(portal, "SUPPLIER") {
		loginID = NormalizeMobile(loginID)
	} else {
		loginID = strings.TrimSpace(loginID)
	}
	failKey := fmt.Sprintf("login_fail:%s:%s", portal, loginID)
	ipKey := fmt.Sprintf("login_fail_ip:%s:%s", portal, clientIP)

	// 锁定预检（不自增）：同一 login_id 连续失败 >= 阈值（默认 5）即锁定，
	// 即第 5 次失败之后的下一次尝试（第 6 次）会被拦截。
	if s.limit.Get(failKey) >= s.cfg.MaxLoginFail || s.limit.Get(ipKey) >= s.cfg.MaxIPFail {
		return nil, ErrLoginLocked
	}

	acct, err := s.store.FindAccountByLogin(ctx, portal, loginID)
	switch {
	case err != nil:
		return nil, fmt.Errorf("find account: %w", err)
	case acct == nil:
		// 账号不存在：不计 login_id 维度失败（防止随机 login_id 打爆缓存），
		// 但计入 IP 维度（同一 IP 撞号行为需要被拦截）。
		if clientIP != "" {
			s.limit.Incr(ipKey, s.cfg.LockTTL)
		}
		return nil, ErrBadCredentials // 不泄露账号是否存在
	}

	// 主体状态：账号停用/资质冻结/信用冻结 → 423
	if acct.IsSubjectFrozen() {
		return nil, ErrAccountFrozen
	}
	if acct.Status != "ACTIVE" {
		return nil, ErrAccountInactive
	}

	// bcrypt 比对
	if err := bcrypt.CompareHashAndPassword([]byte(acct.PasswordHash), []byte(password)); err != nil {
		s.limit.Incr(failKey, s.cfg.LockTTL)
		if clientIP != "" {
			s.limit.Incr(ipKey, s.cfg.LockTTL)
		}
		return nil, ErrBadCredentials
	}

	// 登录成功：清失败计数
	s.limit.Reset(failKey)
	if clientIP != "" {
		s.limit.Reset(ipKey)
	}

	return s.issueSession(ctx, acct, portal, acct.SupplierName, acct.SupplierRegion)
}

// issueSession 装配权限包、生成 token、落会话；登录/注册/手机号登录共用。
func (s *Service) issueSession(ctx context.Context, acct *Account, portal, supplierName, supplierRegion string) (*LoginResult, error) {
	snap, err := s.buildSnapshot(ctx, acct)
	if err != nil {
		return nil, err
	}
	snap.SupplierName = supplierName
	snap.SupplierRegion = supplierRegion
	snap.MustChangePassword = acct.MustChangePassword
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	sess := &Session{
		AccountID:    acct.ID,
		TokenHash:    tokenHash(token),
		PortalType:   portal,
		ClientType:   "WEB", // 本期仅 WEB；H5/MP/OPEN 留接入点
		OperatorType: operatorTypeOf(acct),
		OperatorID:   operatorIDOf(acct),
		RoleSnapshot: *snap,
		ExpiresAt:    s.now().UTC().Add(s.cfg.SessionTTL),
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return &LoginResult{Token: token, Snapshot: *snap}, nil
}

// devSMSCode 是未接短信通道时的固定验证码（仅 otp==nil 的兜底路径使用）。
const devSMSCode = "1234"

// verifyOTP 是登录与注册共用的验证码校验入口。
//
// otp 未注入（单测、未配置环境）时退回固定码，保证既有用例与演示不受影响；
// 注入后一律走 OTP 服务，固定码只由 sms.mode=fixed 表达。
func (s *Service) verifyOTP(ctx context.Context, mobile, scene, code string) error {
	if s.otp == nil {
		if code != devSMSCode {
			return ErrBadCredentials
		}
		return nil
	}
	if err := s.otp.Verify(ctx, mobile, scene, code); err != nil {
		return ErrBadCredentials
	}
	return nil
}

// LoginSupplierByMobile 供应商手机号 + 验证码登录。
// NormalizeMobile 是手机号的**唯一归一化规则**：去首尾空白、去掉中间的空格（含全角）。
//
// 为什么单独抽出来：注册写 `supplier.phone` / `account.login_id` 用的是这个值，
// 登录按手机号查也用这个值——两边必须是同一套规则，否则会出现"注册了但登不上"。
// 不去掉 `+86` 或横线：那是另一个产品口径（区号处理），改它会影响存量号码的匹配。
func NormalizeMobile(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.ReplaceAll(raw, " ", "")
	raw = strings.ReplaceAll(raw, "\u3000", "")
	return raw
}

func (s *Service) LoginSupplierByMobile(ctx context.Context, mobile, code string) (*LoginResult, error) {
	mobile = NormalizeMobile(mobile)
	if err := s.verifyOTP(ctx, mobile, OTPSceneLogin, code); err != nil {
		return nil, err
	}
	sup, err := s.store.FindSupplierByPhone(ctx, mobile)
	if err != nil {
		return nil, fmt.Errorf("find supplier: %w", err)
	}
	if sup == nil || sup.Status != "ACTIVE" {
		return nil, ErrBadCredentials
	}
	acct, err := s.store.FindAccountByOwner(ctx, "SUPPLIER", "SUPPLIER", sup.ID)
	if err != nil {
		return nil, fmt.Errorf("find supplier account: %w", err)
	}
	if acct == nil || acct.Status != "ACTIVE" {
		return nil, ErrBadCredentials
	}
	return s.issueSession(ctx, acct, "SUPPLIER", sup.Name, sup.Region)
}

// ValidPassword 校验密码强度：8～64 个字符，且同时包含字母和数字。
func ValidPassword(raw string) bool {
	n := utf8.RuneCountInString(raw)
	if n < 8 || n > 64 {
		return false
	}
	var hasLetter, hasDigit bool
	for _, r := range raw {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	return hasLetter && hasDigit
}

// GenerateInitialPassword 生成 12 位高强度随机初始密码（含大写、小写、数字，去掉易混淆字符 0/O/1/I/l）。
func GenerateInitialPassword() (string, error) {
	const (
		upper = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower = "abcdefghjkmnpqrstuvwxyz"
		digit = "23456789"
		all   = upper + lower + digit
	)
	pick := func(alphabet string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return 0, err
		}
		return alphabet[n.Int64()], nil
	}
	buf := make([]byte, 12)
	var err error
	if buf[0], err = pick(upper); err != nil {
		return "", err
	}
	if buf[1], err = pick(lower); err != nil {
		return "", err
	}
	if buf[2], err = pick(digit); err != nil {
		return "", err
	}
	for i := 3; i < len(buf); i++ {
		if buf[i], err = pick(all); err != nil {
			return "", err
		}
	}
	// Fisher-Yates 洗牌，避免前三位固定类型。
	for i := len(buf) - 1; i > 0; i-- {
		jBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return "", err
		}
		j := int(jBig.Int64())
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf), nil
}

// normalizeAndValidateOnboardingInput 校验并归一化供应商自主注册 / 内部代开户共用的企业资料。
func normalizeAndValidateOnboardingInput(in SupplierRegisterInput) (SupplierRegisterInput, error) {
	in.Phone = NormalizeMobile(in.Phone)
	in.CompanyName = strings.TrimSpace(in.CompanyName)
	in.Contact = strings.TrimSpace(in.Contact)
	in.ContactTitle = strings.TrimSpace(in.ContactTitle)
	in.InternalRemark = strings.TrimSpace(in.InternalRemark)
	in.RegistrationCountry = supply.NormalizeRegistrationCountry(in.RegistrationCountry)
	in.DeploymentNode = supply.NormalizeDeploymentNode(in.DeploymentNode)

	if in.Phone == "" || in.CompanyName == "" {
		return SupplierRegisterInput{}, ErrInvalidRegister
	}
	if in.RegistrationCountry == "" {
		return SupplierRegisterInput{}, ErrRegistrationCountryRequired
	}
	if in.DeploymentNode == "" {
		return SupplierRegisterInput{}, ErrDeploymentNodeRequired
	}
	if in.Contact == "" {
		return SupplierRegisterInput{}, ErrContactRequired
	}

	attribute := supply.SubjectAttributeForCountry(in.RegistrationCountry)
	if attribute == "" {
		return SupplierRegisterInput{}, ErrRegistrationCountryRequired
	}
	in.SubjectAttribute = attribute
	in.Region = supply.RegionForAttribute(attribute)

	// 0.4.5 需求 2.1：企业注册编号必填；国内须为 18 位统一社会信用代码，境外非空即可。
	code := normalizeCreditCode(in.CreditCode)
	if code == "" {
		return SupplierRegisterInput{}, ErrCreditCodeRequired
	}
	if attribute == supply.SubjectAttributeDomestic && !validUnifiedCreditCode(code) {
		return SupplierRegisterInput{}, ErrCreditCodeInvalid
	}
	in.CreditCode = code

	// 至少上传一份有效企业证明。
	validProofs := make([]SupplierProofFile, 0, len(in.Proofs))
	for _, p := range in.Proofs {
		name := strings.TrimSpace(p.Name)
		ref := strings.TrimSpace(p.FileRef)
		if name != "" && ref != "" {
			validProofs = append(validProofs, SupplierProofFile{Name: name, FileRef: ref})
		}
	}
	if len(validProofs) == 0 {
		return SupplierRegisterInput{}, ErrProofRequired
	}
	in.Proofs = validProofs
	return in, nil
}

// RegisterSupplier 供应商自主注册（0.4.5 需求 2.1：手机号验证 + 密码 + 完整企业资料 + 企业证明），成功后直接建会话。
func (s *Service) RegisterSupplier(ctx context.Context, in SupplierRegisterInput) (*LoginResult, error) {
	// 门户自主注册强制清空内部字段，防止外部伪造。
	in.InternalRemark = ""
	in.AuthConfirmed = false
	in.AuthOperatorID = 0
	in.AuthOperatorName = ""
	in.MustChangePassword = false

	in, err := normalizeAndValidateOnboardingInput(in)
	if err != nil {
		return nil, err
	}
	if !ValidPassword(in.Password) {
		return nil, ErrPasswordInvalid
	}
	if err := s.verifyOTP(ctx, in.Phone, OTPSceneRegister, in.Code); err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	in.PasswordHash = string(hash)
	in.Password = ""

	acct, err := s.store.CreateSupplierWithAccount(ctx, in)
	if err != nil {
		return nil, err
	}
	return s.issueSession(ctx, acct, "SUPPLIER", in.CompanyName, in.Region)
}

// OnboardSupplierByInternal 内部经授权新增供应商并一并开户（0.4.5 需求 2.1）。
// 生成一次性初始密码并标记首次登录必须改密；失败不留半份档案或孤立账号。
func (s *Service) OnboardSupplierByInternal(ctx context.Context, in SupplierRegisterInput) (*InternalSupplierOnboardResult, error) {
	if !in.AuthConfirmed || in.AuthOperatorID <= 0 {
		return nil, ErrAuthConfirmationRequired
	}
	if strings.TrimSpace(in.AuthOperatorName) == "" {
		if staff, err := s.store.FindStaff(ctx, in.AuthOperatorID); err == nil && staff != nil {
			in.AuthOperatorName = strings.TrimSpace(staff.Name)
		}
	}
	in, err := normalizeAndValidateOnboardingInput(in)
	if err != nil {
		return nil, err
	}
	if err := s.verifyOTP(ctx, in.Phone, OTPSceneInternalOnboard, in.Code); err != nil {
		return nil, err
	}
	initialPassword, err := GenerateInitialPassword()
	if err != nil {
		return nil, fmt.Errorf("generate initial password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(initialPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("hash initial password: %w", err)
	}
	in.Password = ""
	in.PasswordHash = string(hash)
	in.MustChangePassword = true

	acct, err := s.store.CreateSupplierWithAccount(ctx, in)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	return &InternalSupplierOnboardResult{
		SupplierID:          acct.OwnerID,
		AccountID:           acct.ID,
		Name:                in.CompanyName,
		RegistrationCountry: in.RegistrationCountry,
		RegistrationNo:      in.CreditCode,
		DeploymentNode:      in.DeploymentNode,
		SubjectAttribute:    in.SubjectAttribute,
		SettlementCurrency:  supply.SettleCurrencyForAttribute(in.SubjectAttribute),
		TaxRate:             supply.DefaultTaxRateForCountry(in.RegistrationCountry),
		InternalRemark:      in.InternalRemark,
		Contact:             in.Contact,
		ContactTitle:        in.ContactTitle,
		LoginID:             acct.LoginID,
		Phone:               in.Phone,
		InitialPassword:     initialPassword,
		MustChangePassword:  true,
		AuthConfirmed:       true,
		AuthOperatorID:      in.AuthOperatorID,
		AuthOperatorName:    in.AuthOperatorName,
		AuthConfirmedAt:     now,
	}, nil
}

// Logout 按 token 明文吊销会话。
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.store.RevokeSession(ctx, tokenHash(token))
}

// GetAccountSecurity 读取当前登录账号的安全状态（手机号、邮箱、是否设密、是否首次强制改密）。
func (s *Service) GetAccountSecurity(ctx context.Context, accountID int64) (*AccountSecurityView, error) {
	acct, err := s.store.FindAccountByID(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("find account %d: %w", accountID, err)
	}
	if acct == nil {
		return nil, ErrBadCredentials
	}
	count := 0
	if strings.TrimSpace(acct.Phone) != "" {
		count++
	}
	if strings.TrimSpace(acct.Email) != "" {
		count++
	}
	return &AccountSecurityView{
		AccountID:          acct.ID,
		Phone:              acct.Phone,
		Email:              acct.Email,
		HasPassword:        strings.TrimSpace(acct.PasswordHash) != "",
		MustChangePassword: acct.MustChangePassword,
		AuthMethodCount:    count,
	}, nil
}

// ChangePassword 供应商修改密码：
//   - 若账号处于首次登录强制改密（must_change_password=true）或历史未设密状态，直接校验新密码并保存；
//   - 日常改密须先验证当前密码（oldPassword），验证失败原密码不变。
func (s *Service) ChangePassword(ctx context.Context, accountID int64, oldPassword, newPassword string) error {
	if !ValidPassword(newPassword) {
		return ErrPasswordInvalid
	}
	acct, err := s.store.FindAccountByID(ctx, accountID)
	if err != nil {
		return fmt.Errorf("find account %d: %w", accountID, err)
	}
	if acct == nil || acct.Status != "ACTIVE" {
		return ErrBadCredentials
	}
	reason := "供应商修改登录密码"
	if acct.MustChangePassword {
		reason = "首次登录修改初始密码"
	} else if strings.TrimSpace(acct.PasswordHash) != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(acct.PasswordHash), []byte(oldPassword)); err != nil {
			return ErrOldPasswordWrong
		}
	} else {
		reason = "供应商首次设置登录密码"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash new password: %w", err)
	}
	return s.store.UpdateAccountPassword(ctx, acct.ID, string(hash), true, reason)
}

// ResetPasswordByPhoneOTP 供应商在「账号安全」通过已绑定手机号的短信验证码重设密码（忘记原密码场景）。
func (s *Service) ResetPasswordByPhoneOTP(ctx context.Context, accountID int64, code, newPassword string) error {
	if !ValidPassword(newPassword) {
		return ErrPasswordInvalid
	}
	acct, err := s.store.FindAccountByID(ctx, accountID)
	if err != nil {
		return fmt.Errorf("find account %d: %w", accountID, err)
	}
	if acct == nil || acct.Status != "ACTIVE" {
		return ErrBadCredentials
	}
	phone := NormalizeMobile(acct.Phone)
	if phone == "" {
		phone = NormalizeMobile(acct.LoginID)
	}
	if phone == "" {
		return ErrBadCredentials
	}
	if err := s.verifyOTP(ctx, phone, OTPSceneResetPassword, code); err != nil {
		return ErrCodeInvalid
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash reset password: %w", err)
	}
	return s.store.UpdateAccountPassword(ctx, acct.ID, string(hash), true, "RESET_PASSWORD:通过绑定手机验证码重设登录密码")
}

// RebindPhone 供应商换绑手机号（0.4.5 需求 2.2）：
// 须先核验原绑定手机号（oldCode），再验证新手机号（newCode），两项都通过才执行换绑。
func (s *Service) RebindPhone(ctx context.Context, accountID int64, oldCode, newPhone, newCode string) error {
	acct, err := s.store.FindAccountByID(ctx, accountID)
	if err != nil {
		return fmt.Errorf("find account %d: %w", accountID, err)
	}
	if acct == nil || acct.Status != "ACTIVE" {
		return ErrBadCredentials
	}
	oldPhone := NormalizeMobile(acct.Phone)
	if oldPhone == "" {
		oldPhone = NormalizeMobile(acct.LoginID)
	}
	newPhone = NormalizeMobile(newPhone)
	if !otpMobileRE.MatchString(newPhone) {
		return ErrInvalidRegister
	}
	if oldPhone == "" {
		return ErrBadCredentials
	}
	if newPhone == oldPhone {
		return ErrPhoneUnchanged
	}
	// 先验本人原手机号，再验新手机号；任一失败不改绑定关系。
	if err := s.verifyOTP(ctx, oldPhone, OTPSceneVerifyIdentity, oldCode); err != nil {
		return ErrCodeInvalid
	}
	if err := s.verifyOTP(ctx, newPhone, OTPSceneBindPhone, newCode); err != nil {
		return ErrCodeInvalid
	}
	return s.store.UpdateAccountPhone(ctx, acct.ID, newPhone)
}

// RemovePhone 移除绑定手机号（保底规则：始终至少保留一种有效的登录联系方式）。
func (s *Service) RemovePhone(ctx context.Context, accountID int64) error {
	acct, err := s.store.FindAccountByID(ctx, accountID)
	if err != nil {
		return fmt.Errorf("find account %d: %w", accountID, err)
	}
	if acct == nil || acct.Status != "ACTIVE" {
		return ErrBadCredentials
	}
	if strings.TrimSpace(acct.Email) == "" {
		return ErrLastContactMethod
	}
	return ErrLastContactMethod
}

// buildSnapshot 装配 role_snapshot：
// perms = 所有角色 role_permission 并集；field_mask = 所有角色 field_mask 并集；
// data_scope/scope_paths 由 Synthesize 纯函数合成。
func (s *Service) buildSnapshot(ctx context.Context, acct *Account) (*Snapshot, error) {
	operatorType := operatorTypeOf(acct)
	operatorID := operatorIDOf(acct)

	grants, err := s.store.ListRolesByOperator(ctx, operatorType, operatorID)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}

	snap := &Snapshot{
		AccountID:    acct.ID,
		PortalType:   acct.PortalType,
		OperatorType: operatorType,
		OperatorID:   operatorID,
		Roles:        []RoleSnap{},
		Perms:        []string{},
	}

	fieldSet := map[string]struct{}{}
	for _, g := range grants {
		role := g.Role
		snap.Roles = append(snap.Roles, RoleSnap{
			Code:         role.Code,
			Name:         role.Name,
			IsFunctional: role.IsFunctional,
			FieldMask:    role.FieldMask,
		})
		for _, f := range role.FieldMask {
			fieldSet[f] = struct{}{}
		}

		perms, err := s.store.ListPermPointsByRole(ctx, role.ID)
		if err != nil {
			return nil, fmt.Errorf("list perms of role %s: %w", role.Code, err)
		}
		snap.Perms = append(snap.Perms, perms...)
	}

	// staff 组织信息（operator_type=STAFF 时）
	if operatorType == "STAFF" {
		staff, err := s.store.FindStaff(ctx, operatorID)
		if err != nil {
			return nil, fmt.Errorf("find staff: %w", err)
		}
		if staff != nil {
			// 供应商档案与客户协作的入口对内部成员开放，业务层仍校验单据和办理人。
			snap.Perms = append(snap.Perms, perm.M3View, perm.M8View, perm.M8Edit, perm.M9View, perm.M9Edit)
			snap.StaffID = staff.ID
			snap.MyOrgID = staff.OrgUnitID
			snap.StaffName = staff.Name
			snap.CanApproveSupplier = staff.CanApproveSupplier
			snap.CanApproveCustomerQuote = staff.CanApproveCustomerQuote
		}
	}

	// 2026-12-14：data_scope 已退役（角色收敛后它从未生效，且"看全开、改按责任"
	// 不再需要数据域）。这里只剩 perms 并集与审批标记，不做任何范围合成。

	// perms 去重（并集语义）
	snap.Perms = dedupe(snap.Perms)
	return snap, nil
}

// FieldMask 提取快照中所有角色 field_mask 的并集（不含快照 JSON 结构字段）。
func (s *Snapshot) FieldMask() []string {
	set := map[string]struct{}{}
	for _, r := range s.Roles {
		for _, f := range r.FieldMask {
			set[f] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	return out
}

func operatorTypeOf(a *Account) string {
	switch a.PortalType {
	case "INTERNAL":
		return "STAFF"
	default:
		return a.PortalType // SUPPLIER / CUSTOMER
	}
}

func operatorIDOf(a *Account) int64 {
	// INTERNAL: owner_id = internal_staff.id；门户：owner_id = subject_operator.id
	// 但 account.owner_type 已表达归属类型，owner_id 直接作为 operator_id。
	return a.OwnerID
}

// randomToken 生成 32 字节随机 hex（64 字符）。
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// tokenHash 计算 token 的 sha256 hex。
func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// dedupe 稳定去重字符串切片。
func dedupe(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
