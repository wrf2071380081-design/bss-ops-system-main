package supply

import (
	"context"
	"errors"
	"testing"
	"time"
)

type f12ReadFixture struct {
	contractQuery F12ContractQuery
	creditQuery   F12CreditQuery
	contracts     []*F12ContractRecord
	contractTotal int64
	credits       []*F12CreditRecord
	creditTotal   int64
	latest        []*F12CreditRecord
}

func (f *f12ReadFixture) ListF12Contracts(_ context.Context, q F12ContractQuery) ([]*F12ContractRecord, int64, error) {
	f.contractQuery = q
	return f.contracts, f.contractTotal, nil
}
func (f *f12ReadFixture) ListF12Credits(_ context.Context, q F12CreditQuery) ([]*F12CreditRecord, int64, []*F12CreditRecord, error) {
	f.creditQuery = q
	return f.credits, f.creditTotal, f.latest, nil
}

var f12ReadAt = time.Date(2026, 10, 22, 8, 0, 0, 0, time.UTC)

func TestF12ReadUsesSafeSupplierProjectionAndCurrentCreditByVersion(t *testing.T) {
	contract := &F12ContractRecord{ID: "8", SubjectType: "SUPPLIER", SubjectID: "21", Status: "PROCESSING", Version: 2, HasAttachment: true, CreatedAt: f12ReadAt, UpdatedAt: f12ReadAt}
	credit := &F12CreditRecord{ID: "9", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "80.00", Currency: "CNY", Status: "ACTIVE", Version: 2, CreatedAt: f12ReadAt}
	reader := NewF12Reader(&f12ReadFixture{contracts: []*F12ContractRecord{contract}, contractTotal: 1, credits: []*F12CreditRecord{credit}, creditTotal: 1, latest: []*F12CreditRecord{credit}})

	contracts, err := reader.ListContracts(context.Background(), F12ContractQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil || contracts.Page != 1 || contracts.Size != 20 || len(contracts.List) != 1 || !contracts.List[0].HasAttachment {
		t.Fatalf("contract projection invalid: %+v %v", contracts, err)
	}
	credits, err := reader.ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil || credits.Page != 1 || credits.Size != 20 || len(credits.List) != 1 || len(credits.Current) != 1 {
		t.Fatalf("credit projection invalid: %+v %v", credits, err)
	}
	if credits.Current[0].Status != "AVAILABLE" || credits.Current[0].Record == nil || credits.Current[0].Record.Amount != "80.00" {
		t.Fatalf("current credit not selected by version: %+v", credits.Current)
	}
}

func TestF12ReadSupportsCustomerSubjectAndCreditDirection(t *testing.T) {
	contract := &F12ContractRecord{ID: "18", SubjectType: "CUSTOMER", SubjectID: "21", Status: "PROCESSING", Version: 1, CreatedAt: f12ReadAt, UpdatedAt: f12ReadAt}
	credit := &F12CreditRecord{ID: "19", SubjectType: "CUSTOMER", SubjectID: "21", Direction: "US_TO_CUSTOMER", Amount: "80.00", Currency: "CNY", Status: "ACTIVE", Version: 2, CreatedAt: f12ReadAt}
	store := &f12ReadFixture{contracts: []*F12ContractRecord{contract}, contractTotal: 1, credits: []*F12CreditRecord{credit}, creditTotal: 1, latest: []*F12CreditRecord{credit}}
	reader := NewF12Reader(store)

	contracts, err := reader.ListContracts(context.Background(), F12ContractQuery{SubjectType: "CUSTOMER", SubjectID: "21"})
	if err != nil || len(contracts.List) != 1 || contracts.List[0].SubjectType != "CUSTOMER" {
		t.Fatalf("customer contract history should be readable: %+v %v", contracts, err)
	}
	credits, err := reader.ListCredits(context.Background(), F12CreditQuery{SubjectType: "CUSTOMER", SubjectID: "21", Direction: "US_TO_CUSTOMER"})
	if err != nil || len(credits.List) != 1 || len(credits.Current) != 1 || credits.Current[0].Record == nil || credits.Current[0].Record.Direction != "US_TO_CUSTOMER" {
		t.Fatalf("customer credit history and current amount should be readable: %+v %v", credits, err)
	}
	if store.creditQuery.SubjectType != "CUSTOMER" || store.creditQuery.Direction != "US_TO_CUSTOMER" {
		t.Fatalf("customer type and direction must pass unchanged to the store: %+v", store.creditQuery)
	}
}

func TestF12ReadDoesNotGuessAmongTiedLatestCreditVersions(t *testing.T) {
	a := &F12CreditRecord{ID: "10", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "80.00", Currency: "CNY", Status: "ACTIVE", Version: 3, CreatedAt: f12ReadAt}
	b := *a
	b.ID, b.Amount = "11", "90.00"
	reader := NewF12Reader(&f12ReadFixture{latest: []*F12CreditRecord{a, &b}})
	page, err := reader.ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil || len(page.Current) != 1 || page.Current[0].Status != "AMBIGUOUS_VERSION" || page.Current[0].Record != nil {
		t.Fatalf("tied latest versions must not produce a guessed amount: %+v %v", page, err)
	}
}

func TestF12ReadRejectsUnsupportedOrUnsafeQueriesBeforeStore(t *testing.T) {
	reader := NewF12Reader(&f12ReadFixture{})
	for _, q := range []F12ContractQuery{{SubjectType: "BROKER", SubjectID: "21"}, {SubjectType: "SUPPLIER", SubjectID: "021"}, {SubjectType: "SUPPLIER", SubjectID: "21", Status: "DELETED"}, {SubjectType: "SUPPLIER", SubjectID: "21", Page: 1, Size: 101}} {
		if _, err := reader.ListContracts(context.Background(), q); err == nil {
			t.Fatalf("unsafe contract query accepted: %+v", q)
		}
	}
	for _, q := range []F12CreditQuery{{SubjectType: "SUPPLIER", SubjectID: "21", Direction: "US_TO_CUSTOMER"}, {SubjectType: "CUSTOMER", SubjectID: "21", Direction: "SUPPLIER_TO_US"}, {SubjectType: "SUPPLIER", SubjectID: "21", Currency: "usd"}, {SubjectType: "SUPPLIER", SubjectID: "21", Size: 101}} {
		if _, err := reader.ListCredits(context.Background(), q); err == nil {
			t.Fatalf("unsafe credit query accepted: %+v", q)
		}
	}
}

func TestF12LatestContractLookupChecksArchiveAndAmbiguity(t *testing.T) {
	row := &F12ContractRecord{ID: "18", ContractKey: "8", SubjectType: "CUSTOMER", SubjectID: "21", Status: "PROCESSING", Version: 9, IsLatest: true, CreatedAt: f12ReadAt, UpdatedAt: f12ReadAt}
	store := &f12ReadFixture{contracts: []*F12ContractRecord{row}, contractTotal: 1}
	reader := NewF12Reader(store)
	query := F12ContractQuery{SubjectType: "CUSTOMER", SubjectID: "21", ContractKey: "8", LatestOnly: true, Page: 1, Size: 2}
	if _, err := reader.ListContracts(context.Background(), query); err != nil {
		t.Fatal(err)
	}
	row.ContractKey = "9"
	if _, err := reader.ListContracts(context.Background(), query); err != ErrReadContract {
		t.Fatalf("wrong archive accepted: %v", err)
	}
	row.ContractKey = "8"
	store.contractTotal = 2
	if _, err := reader.ListContracts(context.Background(), query); err != ErrRevisionConflict {
		t.Fatalf("ambiguous latest version accepted: %v", err)
	}
	query.ContractKey = ""
	if _, err := reader.ListContracts(context.Background(), query); err == nil {
		t.Fatal("latest query without archive accepted")
	}
}

func TestF12ReadMissingDependencyAndInvalidLegacyAmount(t *testing.T) {
	if _, err := NewF12Reader(nil).ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"}); !errors.Is(err, ErrDependencyUnavailable) {
		t.Fatalf("missing reader dependency: %v", err)
	}
	zero := &F12CreditRecord{ID: "12", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "0.00", Currency: "CNY", Status: "ACTIVE", Version: 1, CreatedAt: f12ReadAt}
	page, err := NewF12Reader(&f12ReadFixture{latest: []*F12CreditRecord{zero}}).ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil || len(page.Current) != 1 || page.Current[0].Status != "INVALID_LEGACY_AMOUNT" || page.Current[0].Record != nil {
		t.Fatalf("zero legacy amount must not be shown as current credit: %+v %v", page, err)
	}
}

// TestF12CreditTotalsNeverMixCurrencies 是需求 10 §5.2 的核心口径回归：
//   - 多币种各成一组，**不相加**；
//   - 归档链（最新版已 ARCHIVED，store 不再返回当前版）既不进 current 也不进 totals，
//     但它的历史行必须照常可读（归档不等于抹掉历史）。
func TestF12CreditTotalsNeverMixCurrencies(t *testing.T) {
	cny := &F12CreditRecord{ID: "30", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "100000.00", Currency: "CNY", Platform: "CN", Status: "ACTIVE", Version: 2, CreatedAt: f12ReadAt}
	usd := &F12CreditRecord{ID: "31", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "50000.00", Currency: "USD", Platform: "OVERSEAS", Status: "ACTIVE", Version: 1, CreatedAt: f12ReadAt}
	archivedOld := &F12CreditRecord{ID: "32", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "700.00", Currency: "CNY", Platform: "OVERSEAS", Status: "ACTIVE", Version: 1, CreatedAt: f12ReadAt}
	archivedLatest := &F12CreditRecord{ID: "33", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "700.00", Currency: "CNY", Platform: "OVERSEAS", Status: "ARCHIVED", Version: 2, CreatedAt: f12ReadAt}

	// The archived latest version must suppress the older active version.
	store := &f12ReadFixture{
		credits:     []*F12CreditRecord{cny, usd, archivedOld, archivedLatest},
		creditTotal: 4,
		latest:      []*F12CreditRecord{cny, cny, usd, archivedLatest},
	}
	page, err := NewF12Reader(store).ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil {
		t.Fatalf("ListCredits() error = %v", err)
	}
	if len(page.Current) != 2 || len(page.Totals) != 2 {
		t.Fatalf("多币种应各成一组：current=%d totals=%d", len(page.Current), len(page.Totals))
	}
	if page.Totals[0].Currency != "CNY" || page.Totals[0].Amount != "100000.00" {
		t.Fatalf("CNY 合计 = %+v", page.Totals[0])
	}
	if page.Totals[1].Currency != "USD" || page.Totals[1].Amount != "50000.00" {
		t.Fatalf("USD 合计 = %+v（不同币种绝不能相加成 150000）", page.Totals[1])
	}
	// 归档链不产生当前授信（CURRENT 只有 2 条），但历史行仍在 list 里。
	if len(page.List) != 4 {
		t.Fatalf("归档不得抹掉历史行，list=%d", len(page.List))
	}
	if len(page.UnrecordedCurrency) != 0 {
		t.Fatalf("无缺币种数据时桶必须为空，got %d", len(page.UnrecordedCurrency))
	}
}

// TestF12CreditUnrecordedCurrencyStaysOutOfTotals：币种未记录（空串）的行单独成桶，
// 不进 current、不进 totals，也不参与任何币种合计。
func TestF12CreditUnrecordedCurrencyStaysOutOfTotals(t *testing.T) {
	known := &F12CreditRecord{ID: "40", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "100.00", Currency: "CNY", Status: "ACTIVE", Version: 1, CreatedAt: f12ReadAt}
	unknown := &F12CreditRecord{ID: "41", SubjectType: "SUPPLIER", SubjectID: "21", Direction: "SUPPLIER_TO_US", Amount: "1000.00", Currency: "", Status: "ACTIVE", Version: 1, CreatedAt: f12ReadAt}
	page, err := NewF12Reader(&f12ReadFixture{latest: []*F12CreditRecord{known, unknown}}).ListCredits(context.Background(), F12CreditQuery{SubjectType: "SUPPLIER", SubjectID: "21"})
	if err != nil {
		t.Fatalf("ListCredits() error = %v", err)
	}
	if len(page.UnrecordedCurrency) != 1 || page.UnrecordedCurrency[0].ID != "41" {
		t.Fatalf("缺币种应单独成桶：%+v", page.UnrecordedCurrency)
	}
	if len(page.Totals) != 1 || page.Totals[0].Amount != "100.00" {
		t.Fatalf("缺币种不得计入任何币种合计：%+v", page.Totals)
	}
	if len(page.Current) != 1 || page.Current[0].Record.ID != "40" {
		t.Fatalf("缺币种不得出现在 current：%+v", page.Current)
	}
}
