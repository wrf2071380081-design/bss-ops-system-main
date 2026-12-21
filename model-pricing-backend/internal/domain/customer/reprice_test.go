package customer

import (
	"context"
	"errors"
	"testing"
)

// 需求 09：重新报价入口的四条判定与 can_reprice 放开。

func repriceFixture() *fakeLinkStore {
	return &fakeLinkStore{
		repriceFacts: &RepriceFacts{
			LinkID: 57, CustomerID: 24, CustomerName: "上海临港",
			StandardModelID: 85, ModelName: "Claude Opus 5",
			ResourceID: 193, SupplierName: "供应商甲",
			Region: "CN", ResourceCoefficient: "0.6",
			QuoteID: 30, QuoteNo: "CQ-20261216-0001", QuoteCoefficient: "0.834",
			State: LinkStateActive, OwnerSalesID: 52,
		},
	}
}

func TestRepriceContextFillsPlatformAndCurrency(t *testing.T) {
	svc := NewResourceLinkService(repriceFixture())
	got, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got.Platform != "CN" || got.Currency != "CNY" {
		t.Fatalf("平台/币种应由平台派生：%+v", got)
	}
	// 系数取报价时记录的值，不是资源的采购系数。
	if got.CurrentCoefficient != "0.834" {
		t.Fatalf("当前系数应取报价系数，got %s", got.CurrentCoefficient)
	}
	if got.CurrentQuoteNo != "CQ-20261216-0001" || got.SuggestedResourceID != 193 {
		t.Fatalf("旧单/建议来源不符：%+v", got)
	}
}

func TestRepriceContextOverseasCurrencyIsUSD(t *testing.T) {
	store := repriceFixture()
	store.repriceFacts.Region = "OVERSEAS"
	svc := NewResourceLinkService(store)
	got, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got.Currency != "USD" {
		t.Fatalf("海外平台应为 USD，got %s", got.Currency)
	}
}

func TestRepriceContextRejectsOutOfScopeAndBadState(t *testing.T) {
	svc := NewResourceLinkService(repriceFixture())
	// 别人（非责任人、非领导/运营）打开 → 越域
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 99}); !errors.Is(err, ErrCustomerOutOfScope) {
		t.Fatalf("越域应 403，got %v", err)
	}
	// 领导可越责任人
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 99, Roles: []string{"LEADER"}}); err != nil {
		t.Fatalf("领导应可进入，got %v", err)
	}

	store := repriceFixture()
	store.repriceFacts.State = LinkStateSupplyOfflinePending
	svc = NewResourceLinkService(store)
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52}); !errors.Is(err, ErrRepriceStateNotAllowed) {
		t.Fatalf("来源待处理的行不应可重新报价，got %v", err)
	}

	store = repriceFixture()
	store.repriceFacts.Archived = true
	svc = NewResourceLinkService(store)
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52}); !errors.Is(err, ErrRepriceStateNotAllowed) {
		t.Fatalf("已归档的行不应可重新报价，got %v", err)
	}
}

func TestRepriceContextRejectsPendingAndMissingQuote(t *testing.T) {
	store := repriceFixture()
	store.pendingReprice = []int64{85}
	svc := NewResourceLinkService(store)
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52}); !errors.Is(err, ErrRepricePending) {
		t.Fatalf("有进行中改价应 409，got %v", err)
	}

	store = repriceFixture()
	store.repriceFacts.QuoteID = 0
	svc = NewResourceLinkService(store)
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52}); !errors.Is(err, ErrRepriceNoQuote) {
		t.Fatalf("无历史报价应 40903，got %v", err)
	}
}

func TestRepriceContextNotFound(t *testing.T) {
	svc := NewResourceLinkService(&fakeLinkStore{})
	if _, err := svc.RepriceContext(context.Background(), 57, OwnerScope{StaffID: 52}); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("绑定不存在应 404，got %v", err)
	}
}

// TestListCustomerModelsRepriceFlags 锁 can_reprice 的三条口径：
// 已接入可报价、有进行中改价不可报价、没有绑定（只有待开通）也不可报价。
func TestListCustomerModelsRepriceFlags(t *testing.T) {
	store := &fakeLinkStore{
		rows: []CustomerModelServiceRow{
			{StandardModelID: 11, ModelName: "A", PrimaryState: LinkStateActive},
			{StandardModelID: 12, ModelName: "B", PrimaryState: LinkStateActive},
			{StandardModelID: 13, ModelName: "C", PrimaryState: "", PendingConfig: true,
				OnboardingStatus: OnboardingModelPending, OnboardingModelID: 900},
		},
		details: []CustomerLinkDetail{
			{LinkID: 1, StandardModelID: 11, State: LinkStateActive},
			{LinkID: 2, StandardModelID: 12, State: LinkStateDisabled},
		},
		pendingReprice: []int64{12},
	}
	svc := NewResourceLinkService(store)
	list, err := svc.ListCustomerModels(context.Background(), 7, 52)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	byID := map[int64]CustomerModelService{}
	for _, row := range list {
		byID[row.StandardModelID] = row
	}
	if !byID[11].CanReprice {
		t.Fatal("已接入（ACTIVE）且无进行中改价 → 应可重新报价")
	}
	// 已停用的行也能重新报价（设计允许），但这里它在进行中改价里 → false 且带标记
	if byID[12].CanReprice {
		t.Fatal("有进行中改价 → 不应可重新报价")
	}
	if !byID[12].HasPendingReprice {
		t.Fatal("应下发 has_pending_reprice=true 供前端提示")
	}
	if byID[13].CanReprice {
		t.Fatal("没有绑定（只有待开通明细）→ 不应可重新报价")
	}
}
