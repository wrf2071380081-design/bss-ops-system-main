package customer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestFormatQuoteNoAndValidation(t *testing.T) {
	if got := FormatQuoteNo("20261218", 1); got != "CQ-20261218-0001" {
		t.Fatalf("单号格式不对：%s", got)
	}
	// 超过 4 位流水不截断（10000 单照常递增，不能变成 0000）。
	if got := FormatQuoteNo("20261218", 10000); got != "CQ-20261218-10000" {
		t.Fatalf("超 4 位流水被截断：%s", got)
	}
	if _, err := NormalizeQuoteNo("  "); !errors.Is(err, ErrQuoteNoInvalid) {
		t.Fatal("空单号必须拒绝")
	}
	if _, err := NormalizeQuoteNo("CQ 2026/12/18"); !errors.Is(err, ErrQuoteNoInvalid) {
		t.Fatal("含空格与斜杠必须拒绝")
	}
	if got, err := NormalizeQuoteNo("  MY-2026-01 "); err != nil || got != "MY-2026-01" {
		t.Fatalf("手填单号应去空白后接受：%q %v", got, err)
	}
	if QuoteNoSeqFromNo("CQ-20261218-0007", "20261218") != 7 {
		t.Fatal("流水解析错")
	}
	if QuoteNoSeqFromNo("CQ-20261218-0007", "20261219") != 0 {
		t.Fatal("日期不符不该算流水")
	}
}

func exportFixture() (*fakeExportStore, *QuoteRow) {
	store := &fakeExportStore{
		quote: &QuoteRow{ID: 27, CustomerID: 24, Status: QuoteStatusDraft, QuoteType: QuoteTypeApply,
			OurCompany: "中国东信", OwnerSalesID: 52, VersionNo: 1},
		items: []QuoteItemDetail{
			{StandardModelID: 85, ResourceID: 193, PriceItemKey: "output", Currency: "USD",
				UnitPrice: decimal.RequireFromString("1.0008"), Region: "OVERSEAS",
				ModelName: "Claude Opus 5", SupplierName: "供应商甲", QuotationCoefficient: "0.834"},
			{StandardModelID: 85, ResourceID: 193, PriceItemKey: "input", Currency: "USD",
				UnitPrice: decimal.RequireFromString("0.4"), Region: "OVERSEAS",
				ModelName: "Claude Opus 5", SupplierName: "供应商甲", QuotationCoefficient: "0.834"},
		},
	}
	return store, store.quote
}

func TestExportNewQuoteAssignsQuoteNoAndFreezesSnapshot(t *testing.T) {
	store, _ := exportFixture()
	store.quoteSeq = 1 // 已有 0001 → 本次应为 0002
	svc := NewExportService(store, func() time.Time { return time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC) }, time.UTC)

	res, err := svc.ExportNewQuote(context.Background(), OwnerScope{StaffID: 52, Roles: []string{"LEADER"}}, 27, "xlsx", "", 52, "req-1")
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	if res.QuoteNo != "CQ-20261218-0002" {
		t.Fatalf("单号应为当日流水 +1：%s", res.QuoteNo)
	}
	if len(res.File) == 0 {
		t.Fatal("应返回文件字节")
	}
	if store.createdInput == nil {
		t.Fatal("没落库")
	}
	var snap ExportedSnapshot
	if err := json.Unmarshal(store.createdInput.Snapshot, &snap); err != nil {
		t.Fatalf("快照不是合法 JSON：%v", err)
	}
	// 同一模型 + 同一来源应归成一行，两个价项挂在行下。
	if len(snap.Lines) != 1 || len(snap.Lines[0].PriceItems) != 2 {
		t.Fatalf("快照归行不对：%+v", snap.Lines)
	}
	if snap.Lines[0].ModelName != "Claude Opus 5" || snap.Lines[0].QuotationCoefficient != "0.834" {
		t.Fatal("快照必须冻结模型名与系数")
	}
	if snap.QuoteNo != res.QuoteNo || snap.CustomerID != 24 {
		t.Fatal("快照里的单号/客户应一致")
	}
}

func TestExportNewQuoteRejectsExportedQuoteAndEmptyQuote(t *testing.T) {
	store, quote := exportFixture()
	quote.Status = QuoteStatusFormal
	svc := NewExportService(store, nil, time.UTC)
	if _, err := svc.ExportNewQuote(context.Background(), OwnerScope{StaffID: 52}, 27, "xlsx", "", 52, "r"); !errors.Is(err, ErrQuoteAlreadyExported) {
		t.Fatalf("已定稿的单不能再导出：%v", err)
	}

	store2, _ := exportFixture()
	store2.items = nil
	svc2 := NewExportService(store2, nil, time.UTC)
	if _, err := svc2.ExportNewQuote(context.Background(), OwnerScope{StaffID: 52}, 27, "xlsx", "", 52, "r"); !errors.Is(err, ErrQuoteHasNoLines) {
		t.Fatalf("空单应拒绝：%v", err)
	}
}

func TestExportNewQuotePropagatesQuoteNoConflict(t *testing.T) {
	store, _ := exportFixture()
	store.createErr = ErrQuoteNoConflict
	svc := NewExportService(store, nil, time.UTC)
	_, err := svc.ExportNewQuote(context.Background(), OwnerScope{StaffID: 52}, 27, "xlsx", "", 52, "r")
	if !errors.Is(err, ErrQuoteNoConflict) {
		t.Fatalf("单号冲突必须原样上抛（上层转 409）：%v", err)
	}
}

func TestDownloadQuotePrefersSnapshot(t *testing.T) {
	store, quote := exportFixture()
	quote.Status = QuoteStatusFormal
	quote.QuoteNo = "CQ-20261218-0001"
	// 快照里的模型名与当前数据**故意不同**：下载必须用快照，证明改名不影响已定稿的单。
	store.snapshot = []byte(`{"quote_no":"CQ-20261218-0001","customer_name":"上海临港","lines":[{"standard_model_id":85,"model_name":"旧模型名","quotation_coefficient":"0.834","region":"OVERSEAS"}]}`)
	store.items = []QuoteItemDetail{{StandardModelID: 85, Region: "OVERSEAS", ModelName: "新模型名", QuotationCoefficient: "0.9"}}
	svc := NewExportService(store, nil, time.UTC)
	data, err := svc.DownloadQuote(context.Background(), OwnerScope{StaffID: 52}, 27, "xlsx")
	if err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	if len(data) == 0 {
		t.Fatal("应返回文件")
	}
	// 快照路径不该再读明细：items 读数应为 0 次。
	if store.itemsCalls != 0 {
		t.Fatalf("有快照时不该读当前明细，实际读了 %d 次", store.itemsCalls)
	}
	if !strings.Contains(string(store.snapshot), "旧模型名") {
		t.Fatal("测试夹具本身有问题")
	}
}

func TestDownloadMissingSnapshotDoesNotRebuild(t *testing.T) {
	store, quote := exportFixture()
	quote.Status = QuoteStatusFormal
	svc := NewExportService(store, nil, time.UTC)
	for _, format := range []string{"xlsx", "detail"} {
		_, err := svc.DownloadQuote(context.Background(), OwnerScope{StaffID: 52}, 27, format)
		if !errors.Is(err, ErrMissingExportSnapshot) || store.itemsCalls != 0 {
			t.Fatalf("missing snapshot %s: %v", format, err)
		}
	}
}
