package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"model_bss/internal/domain/supply"
)

type captureRegisterStore struct {
	*fakeStore
	captured SupplierRegisterInput
}

func newCaptureRegisterStore() *captureRegisterStore {
	return &captureRegisterStore{fakeStore: newFakeStore()}
}

func (s *captureRegisterStore) CreateSupplierWithAccount(ctx context.Context, in SupplierRegisterInput) (*Account, error) {
	s.captured = in
	return &Account{
		ID:           99,
		PortalType:   "SUPPLIER",
		OwnerType:    "SUPPLIER",
		OwnerID:      88,
		LoginID:      in.Phone,
		PasswordHash: in.PasswordHash,
		Status:       "ACTIVE",
	}, nil
}

func validBaseRegisterInput() SupplierRegisterInput {
	return SupplierRegisterInput{
		Phone:               "13800138000",
		Code:                devSMSCode,
		Password:            "Pass1234",
		CompanyName:         "云桥算力科技有限公司",
		RegistrationCountry: "CN",
		DeploymentNode:      "CN",
		CreditCode:          "91310000MA1K000001",
		Contact:             "张经理",
		ContactTitle:        "商务总监",
		Proofs:              []SupplierProofFile{{Name: "license.pdf", FileRef: "supplier-license/onboarding/a.pdf"}},
	}
}

func TestRegisterSupplier_SuccessDomesticAndOverseas(t *testing.T) {
	// 1) 中国大陆（CN）
	store := newCaptureRegisterStore()
	svc := NewService(store, newFakeLimiter(), Config{})
	in := validBaseRegisterInput()
	in.InternalRemark = "恶意注入备注"
	in.AuthConfirmed = true
	in.AuthOperatorID = 7

	res, err := svc.RegisterSupplier(context.Background(), in)
	require.NoError(t, err)
	require.NotEmpty(t, res.Token)
	require.Equal(t, "CN", store.captured.RegistrationCountry)
	require.Equal(t, supply.DeploymentNodeCN, store.captured.DeploymentNode)
	require.Equal(t, supply.SubjectAttributeDomestic, store.captured.SubjectAttribute)
	require.Equal(t, "CN", store.captured.Region)
	require.False(t, store.captured.MustChangePassword)
	// 自主注册必须清空内部字段
	require.Empty(t, store.captured.InternalRemark)
	require.False(t, store.captured.AuthConfirmed)
	require.Zero(t, store.captured.AuthOperatorID)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.captured.PasswordHash), []byte("Pass1234")))

	// 2) 境外（SG）+ 非 18 位注册编号 + 国内/海外节点分离
	store2 := newCaptureRegisterStore()
	svc2 := NewService(store2, newFakeLimiter(), Config{})
	in2 := validBaseRegisterInput()
	in2.RegistrationCountry = "sg"
	in2.DeploymentNode = "OVERSEAS"
	in2.CreditCode = "202412345K"
	res2, err := svc2.RegisterSupplier(context.Background(), in2)
	require.NoError(t, err)
	require.NotEmpty(t, res2.Token)
	require.Equal(t, "SG", store2.captured.RegistrationCountry)
	require.Equal(t, supply.SubjectAttributeOverseas, store2.captured.SubjectAttribute)
	require.Equal(t, "202412345K", store2.captured.CreditCode)
}

func TestRegisterSupplier_ValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*SupplierRegisterInput)
		wantErr error
	}{
		{"missing country", func(in *SupplierRegisterInput) { in.RegistrationCountry = "" }, ErrRegistrationCountryRequired},
		{"invalid country", func(in *SupplierRegisterInput) { in.RegistrationCountry = "XX" }, ErrRegistrationCountryRequired},
		{"missing deployment node", func(in *SupplierRegisterInput) { in.DeploymentNode = "" }, ErrDeploymentNodeRequired},
		{"missing contact", func(in *SupplierRegisterInput) { in.Contact = "  " }, ErrContactRequired},
		{"missing credit code", func(in *SupplierRegisterInput) { in.CreditCode = "" }, ErrCreditCodeRequired},
		{"invalid domestic credit code", func(in *SupplierRegisterInput) { in.CreditCode = "12345" }, ErrCreditCodeInvalid},
		{"missing proofs", func(in *SupplierRegisterInput) { in.Proofs = nil }, ErrProofRequired},
		{"weak password short", func(in *SupplierRegisterInput) { in.Password = "abc123" }, ErrPasswordInvalid},
		{"weak password digits only", func(in *SupplierRegisterInput) { in.Password = "12345678" }, ErrPasswordInvalid},
		{"bad otp", func(in *SupplierRegisterInput) { in.Code = "9999" }, ErrBadCredentials},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newCaptureRegisterStore()
			svc := NewService(store, newFakeLimiter(), Config{})
			in := validBaseRegisterInput()
			tc.mutate(&in)
			_, err := svc.RegisterSupplier(context.Background(), in)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestOnboardSupplierByInternal_SuccessAndValidation(t *testing.T) {
	store := newCaptureRegisterStore()
	svc := NewService(store, newFakeLimiter(), Config{})

	// 未勾选授权必须拒绝
	unauth := validBaseRegisterInput()
	unauth.AuthConfirmed = false
	unauth.AuthOperatorID = 10
	_, err := svc.OnboardSupplierByInternal(context.Background(), unauth)
	require.ErrorIs(t, err, ErrAuthConfirmationRequired)

	// 正常经授权开户
	in := validBaseRegisterInput()
	in.Password = "" // 内部开户由服务端生成初始密码
	in.InternalRemark = "华东大区主供"
	in.AuthConfirmed = true
	in.AuthOperatorID = 10
	in.AuthOperatorName = "林舟"

	res, err := svc.OnboardSupplierByInternal(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, int64(88), res.SupplierID)
	require.Equal(t, int64(99), res.AccountID)
	require.True(t, res.MustChangePassword)
	require.True(t, res.AuthConfirmed)
	require.Equal(t, int64(10), res.AuthOperatorID)
	require.Equal(t, "林舟", res.AuthOperatorName)
	require.Equal(t, "华东大区主供", res.InternalRemark)
	require.True(t, ValidPassword(res.InitialPassword), "initial password must satisfy password policy")
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.captured.PasswordHash), []byte(res.InitialPassword)))
	require.True(t, store.captured.MustChangePassword)
}

func TestChangePassword_FirstLoginAndDaily(t *testing.T) {
	store := newFakeStore()
	initHash, err := bcrypt.GenerateFromPassword([]byte("InitPass12"), bcrypt.DefaultCost)
	require.NoError(t, err)
	store.account = &Account{
		ID:                 501,
		PortalType:         "SUPPLIER",
		OwnerType:          "SUPPLIER",
		OwnerID:            88,
		LoginID:            "13800138000",
		Phone:              "13800138000",
		PasswordHash:       string(initHash),
		MustChangePassword: true,
		Status:             "ACTIVE",
	}
	svc := NewService(store, newFakeLimiter(), Config{})

	// 1) 首次登录强制改密：无需填原密码，直接填新密码即可
	require.NoError(t, svc.ChangePassword(context.Background(), 501, "", "NewPass123"))
	require.False(t, store.account.MustChangePassword)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.account.PasswordHash), []byte("NewPass123")))

	// 2) 日常改密：原密码错误必须拒绝且密码不变
	err = svc.ChangePassword(context.Background(), 501, "WrongPass1", "NextPass456")
	require.ErrorIs(t, err, ErrOldPasswordWrong)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.account.PasswordHash), []byte("NewPass123")))

	// 3) 日常改密：原密码正确则更新成功
	require.NoError(t, svc.ChangePassword(context.Background(), 501, "NewPass123", "NextPass456"))
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.account.PasswordHash), []byte("NextPass456")))

	// 4) 弱密码必须拒绝
	require.ErrorIs(t, svc.ChangePassword(context.Background(), 501, "NextPass456", "123456"), ErrPasswordInvalid)
}

func TestResetPasswordByPhoneOTP(t *testing.T) {
	store := newFakeStore()
	oldHash, err := bcrypt.GenerateFromPassword([]byte("OldPass123"), bcrypt.DefaultCost)
	require.NoError(t, err)
	store.account = &Account{
		ID:                 502,
		PortalType:         "SUPPLIER",
		OwnerType:          "SUPPLIER",
		OwnerID:            88,
		LoginID:            "13800138000",
		Phone:              "13800138000",
		PasswordHash:       string(oldHash),
		MustChangePassword: false,
		Status:             "ACTIVE",
	}
	svc := NewService(store, newFakeLimiter(), Config{})

	// 1) 验证码错误必须拒绝且原密码不变
	err = svc.ResetPasswordByPhoneOTP(context.Background(), 502, "9999", "ResetPass99")
	require.ErrorIs(t, err, ErrCodeInvalid)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.account.PasswordHash), []byte("OldPass123")))

	// 2) 弱密码必须拒绝
	err = svc.ResetPasswordByPhoneOTP(context.Background(), 502, devSMSCode, "123456")
	require.ErrorIs(t, err, ErrPasswordInvalid)

	// 3) 验证码正确重设成功
	require.NoError(t, svc.ResetPasswordByPhoneOTP(context.Background(), 502, devSMSCode, "ResetPass99"))
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(store.account.PasswordHash), []byte("ResetPass99")))
}

func TestRebindPhone_AndKeepAtLeastOneContact(t *testing.T) {
	store := newFakeStore()
	store.account = &Account{
		ID:         503,
		PortalType: "SUPPLIER",
		OwnerType:  "SUPPLIER",
		OwnerID:    88,
		LoginID:    "13800138000",
		Phone:      "13800138000",
		Status:     "ACTIVE",
	}
	svc := NewService(store, newFakeLimiter(), Config{})

	// 1) 新号与旧号相同必须拒绝
	require.ErrorIs(t, svc.RebindPhone(context.Background(), 503, devSMSCode, "13800138000", devSMSCode), ErrPhoneUnchanged)
	// 2) 原手机验证码错拒绝
	require.ErrorIs(t, svc.RebindPhone(context.Background(), 503, "9999", "13900139000", devSMSCode), ErrCodeInvalid)
	require.Equal(t, "13800138000", store.account.Phone)
	// 3) 新手机验证码错拒绝
	require.ErrorIs(t, svc.RebindPhone(context.Background(), 503, devSMSCode, "13900139000", "9999"), ErrCodeInvalid)
	require.Equal(t, "13800138000", store.account.Phone)
	// 4) 双码均通过，换绑成功
	require.NoError(t, svc.RebindPhone(context.Background(), 503, devSMSCode, "13900139000", devSMSCode))
	require.Equal(t, "13900139000", store.account.Phone)
	require.Equal(t, "13900139000", store.account.LoginID)
	// 5) 仅剩唯一联系方式不允许移除
	require.ErrorIs(t, svc.RemovePhone(context.Background(), 503), ErrLastContactMethod)
}
