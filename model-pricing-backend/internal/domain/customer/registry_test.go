package customer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"model_bss/pkg/perm"
)

// 客户创建与基础档案的领域测试（G4-B1）。
//
// 覆盖：校验矩阵（每条一个用例）、默认值与归一化、重名透传、数据域判定。
// 「事务回滚不留孤儿主体」必须靠真实数据库证明，放在
// internal/infra/supplypg/customer_registry_store_integration_test.go。

// fakeRegistryStore 记录落到仓储的参数，并按需返回预设错误/结果。
type fakeRegistryStore struct {
	created      []CreateCustomerRecord
	createErr    error
	createResult *CustomerProfile

	profile   *CustomerProfile
	found     bool
	inScope   bool
	getErr    error
	scopeSeen OwnerScope

	updated   []UpdateCustomerProfileRecord
	updateErr error

	taxUpdates []UpdateTaxRateRecord
	taxMeta    *TaxRateMeta
	taxErr     error

	ownerChanges []int64
	ownerErr     error
}

func (f *fakeRegistryStore) ChangeCustomerOwner(_ context.Context, customerID, newOwnerStaffID, operatorID int64, requestID, reason string) (*ChangeCustomerOwnerResult, error) {
	f.ownerChanges = append(f.ownerChanges, newOwnerStaffID)
	if f.ownerErr != nil {
		return nil, f.ownerErr
	}
	return &ChangeCustomerOwnerResult{
		OwnerStaffID: newOwnerStaffID,
		OwnerName:    "新责任人",
		ChangedBy:    "超管",
		ChangedAt:    time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC),
	}, nil
}

func TestRegistryChangeOwnerRules(t *testing.T) {
	store := &fakeRegistryStore{}
	svc := NewRegistryService(store)

	// 非超管必须被拒绝 403
	if _, err := svc.ChangeOwner(context.Background(), 10, ChangeCustomerOwnerInput{OwnerStaffID: 5, Reason: "调岗"}, false, 1, "r1"); !errors.Is(err, ErrCustomerOwnerChangeForbidden) {
		t.Fatalf("non-superadmin err = %v, want ErrCustomerOwnerChangeForbidden", err)
	}
	// 不可清空责任人
	if _, err := svc.ChangeOwner(context.Background(), 10, ChangeCustomerOwnerInput{OwnerStaffID: 0, Reason: "清空"}, true, 1, "r2"); !errors.Is(err, ErrCustomerOwnerRequired) {
		t.Fatalf("empty owner err = %v, want ErrCustomerOwnerRequired", err)
	}
	// 变更说明必填
	if _, err := svc.ChangeOwner(context.Background(), 10, ChangeCustomerOwnerInput{OwnerStaffID: 5, Reason: "  "}, true, 1, "r3"); !errors.Is(err, ErrCustomerReasonRequired) {
		t.Fatalf("empty reason err = %v, want ErrCustomerReasonRequired", err)
	}
	// 超管合法更换通过
	res, err := svc.ChangeOwner(context.Background(), 10, ChangeCustomerOwnerInput{OwnerStaffID: 5, Reason: "业务交接"}, true, 1, "r4")
	if err != nil || res.OwnerStaffID != 5 {
		t.Fatalf("valid change owner failed: res=%+v err=%v", res, err)
	}
}

// UpdateCustomerTaxRate 记录税率维护入参（需求 10）。
func (f *fakeRegistryStore) UpdateCustomerTaxRate(_ context.Context, in UpdateTaxRateRecord) (*TaxRateMeta, error) {
	f.taxUpdates = append(f.taxUpdates, in)
	if f.taxErr != nil {
		return nil, f.taxErr
	}
	if f.taxMeta != nil {
		return f.taxMeta, nil
	}
	return &TaxRateMeta{By: "测试员", At: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}, nil
}

func (f *fakeRegistryStore) UpdateCustomerProfile(_ context.Context, in UpdateCustomerProfileRecord) error {
	f.updated = append(f.updated, in)
	return f.updateErr
}

func (f *fakeRegistryStore) CreateCustomer(_ context.Context, in CreateCustomerRecord) (*CustomerProfile, error) {
	f.created = append(f.created, in)
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createResult != nil {
		return f.createResult, nil
	}
	return &CustomerProfile{ID: 1, LegalName: in.LegalName}, nil
}

func (f *fakeRegistryStore) GetCustomerProfile(_ context.Context, _ int64, scope OwnerScope) (*CustomerProfile, bool, bool, error) {
	f.scopeSeen = scope
	if f.getErr != nil {
		return nil, false, false, f.getErr
	}
	return f.profile, f.found, f.inScope, nil
}

// validCreateInput 是一份最小合法入参，各用例只改一个字段。
func validCreateInput() CreateCustomerInput {
	return CreateCustomerInput{
		LegalName:            "蓝海电商",
		Region:               "CN",
		SubjectAttribute:     SubjectAttributeDomestic,
		SettlementCurrency:   "CNY",
		OwnerSalesOperatorID: 7,
	}
}

// TestRegistryCreateNormalizesInput 正常路径：默认值、去空格、税归一化、核验状态。
func TestRegistryCreateNormalizesInput(t *testing.T) {
	store := &fakeRegistryStore{}
	svc := NewRegistryService(store)

	profile, err := svc.Create(context.Background(), CreateCustomerInput{
		LegalName:            "  蓝海电商  ",
		USCC:                 " 91310000test001xyz ", // 小写 + 首尾空格，应被归一化
		Region:               " cn ",
		SubjectAttribute:     " domestic ",
		SettlementCurrency:   "cny",
		TaxRate:              "0.06",
		OwnerSalesOperatorID: 7,
		Reason:               "  新签客户  ",
	}, 42, "req-1")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if profile == nil || profile.ID == 0 {
		t.Fatal("应返回带 id 的档案")
	}
	if len(store.created) != 1 {
		t.Fatalf("期望落库 1 次，got %d", len(store.created))
	}
	record := store.created[0]
	if record.LegalName != "蓝海电商" {
		t.Fatalf("名称应去首尾空格，got %q", record.LegalName)
	}
	if record.SubjectType != SubjectTypeCompany {
		t.Fatalf("主体类型默认 COMPANY，got %q", record.SubjectType)
	}
	if record.Region != "CN" || record.SettlementCurrency != "CNY" {
		t.Fatalf("区域/币种应大写归一，got %q/%q", record.Region, record.SettlementCurrency)
	}
	if record.USCC == nil || *record.USCC != "91310000TEST001XYZ" {
		t.Fatalf("USCC 应大写去空格，got %v", record.USCC)
	}
	if record.TaxRate == nil || *record.TaxRate != "0.0600" {
		t.Fatalf("税率应归一化到 4 位小数，got %v", record.TaxRate)
	}
	if record.PaymentType != defaultPaymentType {
		t.Fatalf("结算方式默认 PREPAID，got %q", record.PaymentType)
	}
	if record.BillingCycle != defaultBillingCycle {
		t.Fatalf("账期默认 30，got %d", record.BillingCycle)
	}
	if record.VerificationStatus != "VERIFIED" {
		t.Fatalf("人工创建的客户应直接 VERIFIED，got %q", record.VerificationStatus)
	}
	if record.OperatorID != 42 || record.RequestID != "req-1" || record.Reason != "新签客户" {
		t.Fatalf("操作员/请求号/原因未透传：%+v", record)
	}
}

func TestOpportunityRegistrationNumber(t *testing.T) {
	for _, tc := range []struct {
		country, number, want string
		wantErr               error
	}{
		{"SG", " 20261234A ", "20261234A", nil},
		{"US", "12-3456789", "12-3456789", nil},
		{"", "Local-321", "Local-321", nil},
		{"CN", "12-3456789", "", ErrCustomerUSCCInvalid},
		{"SG", strings.Repeat("1", 19), "", ErrCustomerRegistrationNumberTooLong},
	} {
		t.Run(tc.country+"-"+tc.number, func(t *testing.T) {
			record, err := normalizeCreateInput(CreateCustomerInput{
				LegalName: "商机建档测试", RegistrationCountry: tc.country, USCC: tc.number,
			}, 42, "req")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
			if err == nil && (record.USCC == nil || *record.USCC != tc.want) {
				t.Fatalf("企业注册编号应为 %q", tc.want)
			}
		})
	}
}

// TestRegistryCreateValidationMatrix 校验矩阵：每条一个用例，错误必须是可读中文。
func TestRegistryCreateValidationMatrix(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(in *CreateCustomerInput)
		want   error
	}{
		{"名称为空", func(in *CreateCustomerInput) { in.LegalName = "   " }, ErrCustomerNameRequired},
		{"名称超 128", func(in *CreateCustomerInput) { in.LegalName = strings.Repeat("名", 129) }, ErrCustomerNameTooLong},
		{"主体类型非法", func(in *CreateCustomerInput) { in.SubjectType = "GOV" }, ErrCustomerSubjectType},
		{"个人主体 v1 不支持", func(in *CreateCustomerInput) { in.SubjectType = "INDIVIDUAL" }, ErrCustomerIndividualUnsupported},
		{"USCC 17 位", func(in *CreateCustomerInput) { in.USCC = "91310000TEST001XY" }, ErrCustomerUSCCInvalid},
		{"USCC 含小写以外的非法字符", func(in *CreateCustomerInput) { in.USCC = "91310000TEST001-X" }, ErrCustomerUSCCInvalid},
		// 需求 10：分类由 region 派生，「缺属性」不再是错误，「与 region 冲突」才是。
		{"主体属性与地区冲突", func(in *CreateCustomerInput) { in.SubjectAttribute = SubjectAttributeOverseas }, ErrCustomerSubjectAttributeDerived},
		{"主体属性非法", func(in *CreateCustomerInput) { in.SubjectAttribute = "MARS" }, ErrCustomerSubjectAttributeDerived},
		{"区域非法", func(in *CreateCustomerInput) { in.Region = "APAC" }, ErrCustomerRegionInvalid},
		// 需求 10：币种由 region 派生，传了不一致的币种按「与属性不一致」拒绝（含非法值）。
		{"币种与地区不一致", func(in *CreateCustomerInput) { in.SettlementCurrency = "USD" }, ErrCustomerCurrencyMismatch},
		{"币种非法", func(in *CreateCustomerInput) { in.SettlementCurrency = "EUR" }, ErrCustomerCurrencyMismatch},
		{"币种位数不对", func(in *CreateCustomerInput) { in.SettlementCurrency = "CN" }, ErrCustomerCurrencyMismatch},
		{"税率为负", func(in *CreateCustomerInput) { in.TaxRate = "-0.1" }, ErrCustomerTaxRateInvalid},
		{"税率大于 1", func(in *CreateCustomerInput) { in.TaxRate = "1.01" }, ErrCustomerTaxRateInvalid},
		{"税率超过 4 位小数", func(in *CreateCustomerInput) { in.TaxRate = "0.12345" }, ErrCustomerTaxRateInvalid},
		{"税率非数字", func(in *CreateCustomerInput) { in.TaxRate = "六个点" }, ErrCustomerTaxRateInvalid},
		// 0.4.5 需求 3.1：新增商机允许不指定责任人（owner=0），仅拒绝负数。
		{"销售为负", func(in *CreateCustomerInput) { in.OwnerSalesOperatorID = -3 }, ErrCustomerOwnerRequired},
		{"结算方式非法", func(in *CreateCustomerInput) { in.PaymentType = "WEEKLY" }, ErrCustomerPaymentType},
		{"账期 0 天", func(in *CreateCustomerInput) { in.BillingCycle = intPtr(0) }, ErrCustomerBillingCycle},
		{"账期 366 天", func(in *CreateCustomerInput) { in.BillingCycle = intPtr(366) }, ErrCustomerBillingCycle},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeRegistryStore{}
			svc := NewRegistryService(store)
			in := validCreateInput()
			c.mutate(&in)
			_, err := svc.Create(context.Background(), in, 42, "req")
			if !errors.Is(err, c.want) {
				t.Fatalf("期望 %v，got %v", c.want, err)
			}
			if len(store.created) != 0 {
				t.Fatal("校验失败不得触发落库")
			}
			if err.Error() == "" {
				t.Fatal("错误文案不能为空")
			}
		})
	}
}

// TestRegistryCreateAcceptsValidBillingCycleEdges 边界值 1 与 365 必须放行。
func TestRegistryCreateAcceptsValidBillingCycleEdges(t *testing.T) {
	for _, cycle := range []int{1, 30, 365} {
		store := &fakeRegistryStore{}
		svc := NewRegistryService(store)
		in := validCreateInput()
		in.BillingCycle = &cycle
		if _, err := svc.Create(context.Background(), in, 42, "req"); err != nil {
			t.Fatalf("账期 %d 应放行：%v", cycle, err)
		}
		if store.created[0].BillingCycle != cycle {
			t.Fatalf("账期未透传：want %d got %d", cycle, store.created[0].BillingCycle)
		}
	}
}

// TestRegistryCreatePropagatesDuplicateName 重名由仓储判重后透传，且不得产生任何写入。
func TestRegistryCreatePropagatesDuplicateName(t *testing.T) {
	store := &fakeRegistryStore{createErr: ErrCustomerNameDuplicate}
	svc := NewRegistryService(store)
	_, err := svc.Create(context.Background(), validCreateInput(), 42, "req")
	if !errors.Is(err, ErrCustomerNameDuplicate) {
		t.Fatalf("got %v", err)
	}
	if len(store.created) != 1 {
		t.Fatalf("期望透传 1 次（由仓储判重），got %d", len(store.created))
	}
	if !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("重名文案要能直接给用户看：%s", err.Error())
	}
}

// TestRegistryProfileScope 404 / 403 / 正常三分支。
func TestRegistryProfileScope(t *testing.T) {
	profile := &CustomerProfile{ID: 3, LegalName: "蓝海电商", OwnerSalesOperatorID: 7}

	t.Run("不存在 404", func(t *testing.T) {
		svc := NewRegistryService(&fakeRegistryStore{found: false})
		if _, err := svc.Profile(context.Background(), 3, OwnerScope{}); !errors.Is(err, ErrCustomerProfileNotFound) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("越权 403", func(t *testing.T) {
		svc := NewRegistryService(&fakeRegistryStore{profile: profile, found: true, inScope: false})
		if _, err := svc.Profile(context.Background(), 3, OwnerScope{}); !errors.Is(err, ErrCustomerOutOfScope) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("正常返回", func(t *testing.T) {
		store := &fakeRegistryStore{profile: profile, found: true, inScope: true}
		svc := NewRegistryService(store)
		got, err := svc.Profile(context.Background(), 3, OwnerScope{})
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		if got.LegalName != "蓝海电商" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("非法 id", func(t *testing.T) {
		svc := NewRegistryService(&fakeRegistryStore{})
		if _, err := svc.Profile(context.Background(), 0, OwnerScope{}); !errors.Is(err, ErrCustomerProfileNotFound) {
			t.Fatalf("got %v", err)
		}
	})
}

// TestOwnerScopeWriteGuard 2026-12-11 起读侧全开，写侧按责任判定。
// 原来的 AllowsOwner（按 data_scope 判可见）已删除：它和客户列表、客户工作台
// 是三处独立实现，改一处漏两处。现在只有 CanWriteOwner / CanWriteAny。
func TestOwnerScopeWriteGuard(t *testing.T) {
	cases := []struct {
		name  string
		scope OwnerScope
		owner int64
		want  bool
	}{
		{"责任人本人", OwnerScope{StaffID: 7}, 7, true},
		{"SELF 销售看别人（不可改）", OwnerScope{StaffID: 7, Roles: []string{"SALES"}}, 8, false},
		{"领导可改全部", OwnerScope{StaffID: 7, Roles: []string{"LEADER"}}, 99, true},
		{"运营可改全部", OwnerScope{StaffID: 7, Roles: []string{"OPS"}}, 99, true},
		{"财务不可改别人", OwnerScope{StaffID: 7, Roles: []string{"FINANCE"}}, 99, false},
		{"无角色无归属", OwnerScope{}, 99, false},
	}
	for _, c := range cases {
		if got := c.scope.CanWriteOwner(c.owner); got != c.want {
			t.Fatalf("%s：got %v want %v", c.name, got, c.want)
		}
	}
}

// TestRegistryWithoutStoreFailsLoudly 未装配仓储时必须显式报错。
func TestRegistryWithoutStoreFailsLoudly(t *testing.T) {
	var svc *RegistryService
	if _, err := svc.Create(context.Background(), validCreateInput(), 1, ""); !errors.Is(err, ErrCustomerCreateUnavailable) {
		t.Fatalf("got %v", err)
	}
	if _, err := NewRegistryService(nil).Profile(context.Background(), 1, OwnerScope{}); !errors.Is(err, ErrCustomerCreateUnavailable) {
		t.Fatalf("got %v", err)
	}
}

// TestRegistryCreateDerivesTaxRateByRegion 是需求 10 之后的税率口径：
//
//	未填  → NULL（未登记；展示层按 region 给「按地区默认」建议值，不写进库）
//	"0"   → 0.0000（明确零税率，与"未登记"严格区分）
//	"0.06"→ 0.0600（归一化到 4 位小数）
//
// 以前未填会按属性补 6% / 0%，把系统猜的值写成了运营登记的事实，需求 10 改掉。
func TestRegistryCreateDerivesTaxRateByRegion(t *testing.T) {
	cases := []struct {
		name     string
		attr     string
		region   string
		currency string
		taxInput string
		want     string // "" = 期望 NULL
	}{
		{"国内未填 → 未登记(NULL)", SubjectAttributeDomestic, "CN", "CNY", "", ""},
		{"海外未填 → 未登记(NULL)", SubjectAttributeOverseas, "OVERSEAS", "USD", "", ""},
		{"国内显式传 0 → 保留 0", SubjectAttributeDomestic, "CN", "CNY", "0", "0.0000"},
		{"国内显式传 0.06 → 归一化", SubjectAttributeDomestic, "CN", "CNY", "0.06", "0.0600"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeRegistryStore{}
			svc := NewRegistryService(store)
			in := validCreateInput()
			in.SubjectAttribute, in.Region, in.SettlementCurrency, in.TaxRate = c.attr, c.region, c.currency, c.taxInput
			if _, err := svc.Create(context.Background(), in, 42, "req"); err != nil {
				t.Fatalf("unexpected: %v", err)
			}
			got := store.created[0].TaxRate
			if c.want == "" {
				if got != nil {
					t.Fatalf("未填写应落 NULL（未登记），got %v", *got)
				}
			} else if got == nil || *got != c.want {
				t.Fatalf("税率期望 %s，got %v", c.want, got)
			}
			// 主体分类由 region 派生（需求 10）。
			if store.created[0].SubjectAttribute != SubjectAttributeOf(c.region) {
				t.Fatalf("主体属性应由 region 派生：got %q", store.created[0].SubjectAttribute)
			}
		})
	}
}

// TestRegistryCreateDerivesCategoryFromRegion 覆盖验收 013/014/015：
// 分类由注册地区派生；与地区不一致的手填属性一律拒绝。
func TestRegistryCreateDerivesCategoryFromRegion(t *testing.T) {
	store := &fakeRegistryStore{}
	svc := NewRegistryService(store)
	in := validCreateInput()
	in.Region, in.SubjectAttribute, in.SettlementCurrency = "OVERSEAS", "", ""
	if _, err := svc.Create(context.Background(), in, 42, "req"); err != nil {
		t.Fatalf("只传 region 必须能建档：%v", err)
	}
	if store.created[0].SubjectAttribute != SubjectAttributeOverseas || store.created[0].SettlementCurrency != "USD" {
		t.Fatalf("海外地区应派生 OVERSEAS/USD，got %q/%q", store.created[0].SubjectAttribute, store.created[0].SettlementCurrency)
	}

	conflict := validCreateInput()
	conflict.Region, conflict.SubjectAttribute = "OVERSEAS", SubjectAttributeDomestic
	if _, err := svc.Create(context.Background(), conflict, 42, "req"); !errors.Is(err, ErrCustomerSubjectAttributeDerived) {
		t.Fatalf("与地区冲突的主体分类应被拒，got %v", err)
	}
}

// TestRegistryUpdateProfileRejectsSubjectAttribute 验收 015：
// 改主体资料的接口不能再改分类，必须提示去改注册地区。
func TestRegistryUpdateProfileRejectsSubjectAttribute(t *testing.T) {
	store := &fakeRegistryStore{profile: &CustomerProfile{ID: 1, OwnerSalesOperatorID: 7}, found: true, inScope: true}
	svc := NewRegistryService(store)
	_, err := svc.UpdateProfile(context.Background(), 1, UpdateCustomerProfileInput{
		ContactName: "张三", Reason: "改资料", SubjectAttribute: SubjectAttributeOverseas,
	}, OwnerScope{Roles: []string{perm.RoleLeader}}, 42, "req")
	if !errors.Is(err, ErrCustomerSubjectAttributeDerived) {
		t.Fatalf("改主体属性应被拒，got %v", err)
	}
	if len(store.updated) != 0 {
		t.Fatal("被拒的请求不得落库")
	}
}

// TestRegistryUpdateTaxRateKeepsNullAndZeroApart 覆盖验收 010/011/012：
// 留空存 NULL、填 0 存 0.0000、响应带维护人与时间。
func TestRegistryUpdateTaxRateKeepsNullAndZeroApart(t *testing.T) {
	store := &fakeRegistryStore{profile: &CustomerProfile{ID: 1, OwnerSalesOperatorID: 7}, found: true, inScope: true}
	svc := NewRegistryService(store)

	// 清空：tax_rate 不传 → nil → 落 NULL。
	view, err := svc.UpdateTaxRate(context.Background(), 1, UpdateTaxRateInput{Note: "未确认"}, OwnerScope{Roles: []string{perm.RoleLeader}}, 42, "req-1")
	if err != nil {
		t.Fatalf("清空税率应允许：%v", err)
	}
	if store.taxUpdates[0].TaxRate != nil || view.TaxRate != "" {
		t.Fatalf("未填写必须落 NULL，got %v / %q", store.taxUpdates[0].TaxRate, view.TaxRate)
	}
	if view.TaxMeta == nil || view.TaxMeta.By == "" || view.TaxMeta.At.IsZero() {
		t.Fatalf("响应必须带维护留痕，got %+v", view.TaxMeta)
	}

	// 明确 0%：与 NULL 严格区分。
	zero := "0"
	if _, err := svc.UpdateTaxRate(context.Background(), 1, UpdateTaxRateInput{TaxRate: &zero, Note: "确认零税率"}, OwnerScope{Roles: []string{perm.RoleLeader}}, 42, "req-2"); err != nil {
		t.Fatalf("明确零税率应允许：%v", err)
	}
	if got := store.taxUpdates[1].TaxRate; got == nil || *got != "0.0000" {
		t.Fatalf("明确 0 应存 0.0000，got %v", got)
	}

	// 未填说明 → 400。
	if _, err := svc.UpdateTaxRate(context.Background(), 1, UpdateTaxRateInput{TaxRate: &zero}, OwnerScope{Roles: []string{perm.RoleLeader}}, 42, "req-3"); !errors.Is(err, ErrCustomerTaxNoteRequired) {
		t.Fatalf("缺说明应被拒，got %v", err)
	}

	// 超范围 → 400。
	bad := "1.5"
	if _, err := svc.UpdateTaxRate(context.Background(), 1, UpdateTaxRateInput{TaxRate: &bad, Note: "越界"}, OwnerScope{Roles: []string{perm.RoleLeader}}, 42, "req-4"); !errors.Is(err, ErrCustomerTaxRateInvalid) {
		t.Fatalf("税率越界应被拒，got %v", err)
	}
}

func intPtr(value int) *int { return &value }
