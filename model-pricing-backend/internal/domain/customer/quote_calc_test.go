package customer

import (
	"errors"
	"testing"

	"github.com/shopspring/decimal"
)

// 需求 06 的核心：金额反算必须**精确十进制**。
// 这条用例就是需求原文给的例子，算错一位就说明取整口径坏了。

func TestComputeAmountRepriceMatchesRequirementExample(t *testing.T) {
	// 官方基准价 1.2 CNY / 百万 Token，客户填销售金额 1
	got, err := ComputeAmountReprice("1", "1.2")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got.Coefficient != "0.834" {
		t.Fatalf("系数应为 0.834（ceil(1/1.2, 3)），got %s", got.Coefficient)
	}
	// 销售价必须用**取整后**的系数重算：1.2 × 0.834 = 1.0008
	if got.SalePrice != "1.0008" {
		t.Fatalf("实际单价应为 1.0008，got %s", got.SalePrice)
	}
	// 未取整倍率与取整差异（界面要展示）
	if got.RawRatio != "0.8333" {
		t.Fatalf("未取整倍率应为 0.8333，got %s", got.RawRatio)
	}
	if got.RoundingDiff != "0.0008" {
		t.Fatalf("取整差异应为 0.0008，got %s", got.RoundingDiff)
	}
}

// TestCeilToCoefficientIsCeilNotRound 边界：0.01/1.2 = 0.008333… → 0.009（向上，不是四舍五入的 0.008）。
func TestCeilToCoefficientIsCeilNotRound(t *testing.T) {
	got, err := ComputeAmountReprice("0.01", "1.2")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got.Coefficient != "0.009" {
		t.Fatalf("0.01/1.2 应向上取整成 0.009，got %s", got.Coefficient)
	}

	// 1/3 = 0.3333… → 0.334
	got, _ = ComputeAmountReprice("1", "3")
	if got.Coefficient != "0.334" {
		t.Fatalf("1/3 应向上取整成 0.334，got %s", got.Coefficient)
	}
	// 销售价用取整后的系数重算：3 × 0.334 = 1.002（比输入的 1 多 0.002）
	if got.SalePrice != "1.002" {
		t.Fatalf("3 × 0.334 应为 1.002，got %s", got.SalePrice)
	}
	if got.RoundingDiff != "0.002" {
		t.Fatalf("取整差异应为 0.002，got %s", got.RoundingDiff)
	}
}

// TestCeilToCoefficientExactDivision 整除时不进一位：A = P → 1.000。
func TestCeilToCoefficientExactDivision(t *testing.T) {
	got, err := ComputeAmountReprice("1.2", "1.2")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got.Coefficient != "1.000" {
		t.Fatalf("金额=官方价时系数应为 1.000，got %s", got.Coefficient)
	}
	if got.SalePrice != "1.2" {
		t.Fatalf("销售价应回到 1.2，got %s", got.SalePrice)
	}
	if got.RoundingDiff != "0" {
		t.Fatalf("整除时取整差异应为 0，got %s", got.RoundingDiff)
	}
}

// TestCeilToCoefficientRejectsBadInput 金额 ≤0 / 官方价缺失必须拒绝，不能静默算成 0。
func TestCeilToCoefficientRejectsBadInput(t *testing.T) {
	if _, err := ComputeAmountReprice("0", "1.2"); !errors.Is(err, ErrAmountInputInvalid) {
		t.Fatalf("金额 0 应被拒，got %v", err)
	}
	if _, err := ComputeAmountReprice("-1", "1.2"); !errors.Is(err, ErrAmountInputInvalid) {
		t.Fatalf("负金额应被拒，got %v", err)
	}
	if _, err := ComputeAmountReprice("1", "0"); !errors.Is(err, ErrOfficialPriceInvalid) {
		t.Fatalf("官方价 0 应被拒，got %v", err)
	}
	if _, err := ComputeAmountReprice("1", ""); !errors.Is(err, ErrOfficialPriceInvalid) {
		t.Fatalf("官方价缺失应被拒，got %v", err)
	}
	if _, err := ComputeAmountReprice("abc", "1.2"); !errors.Is(err, ErrAmountInputInvalid) {
		t.Fatalf("非数字应被拒，got %v", err)
	}
}

// TestValidateAmountQuoteRejectsTampering 前端直传「算好的值」但算错 → 必须拒。
func TestValidateAmountQuoteRejectsTampering(t *testing.T) {
	// 正确的一对：通过
	if err := ValidateAmountQuote("1", "1.2", "0.834", "1.0008"); err != nil {
		t.Fatalf("自洽的系数+单价应通过，got %v", err)
	}
	// 少进一位（典型的 float 误差结果）
	if err := ValidateAmountQuote("1", "1.2", "0.833", "0.9996"); !errors.Is(err, ErrQuoteCalcMismatch) {
		t.Fatalf("系数 0.833 应被拒，got %v", err)
	}
	// 系数对、单价被改
	if err := ValidateAmountQuote("1", "1.2", "0.834", "1.2"); !errors.Is(err, ErrQuoteCalcMismatch) {
		t.Fatalf("单价与系数不自洽应被拒，got %v", err)
	}
	// 文本差异不算不一致：0.8340 vs 0.834
	if err := ValidateAmountQuote("1", "1.2", "0.8340", "1.00080000"); err != nil {
		t.Fatalf("尾零不应算不一致，got %v", err)
	}
}

// TestGrossMarginPercent 毛利 = (销售价 − 采购价) ÷ 销售价，两位小数；缺依据返回 false。
func TestGrossMarginPercent(t *testing.T) {
	sale := decimal.RequireFromString("1.0008")
	purchase := decimal.RequireFromString("0.96")
	got, ok := GrossMarginPercent(sale, purchase, true)
	if !ok {
		t.Fatal("有采购价时应算得出毛利")
	}
	if got.StringFixed(2) != "4.08" {
		t.Fatalf("(1.0008-0.96)/1.0008 = 4.08%%，got %s", got.StringFixed(2))
	}

	// 缺采购系数 → 不算，交给前端显示「待核对」
	if _, ok := GrossMarginPercent(sale, purchase, false); ok {
		t.Fatal("缺采购价时不应给出毛利数字")
	}
	// 销售价为 0（没填）→ 同样不给
	if _, ok := GrossMarginPercent(decimal.Zero, purchase, true); ok {
		t.Fatal("销售价为 0 时不应给出毛利")
	}
}

// TestPurchasePriceUsesOfficialTimesCoefficient 采购价 = 官方价 × 采购系数（不是成本基线 unit_cost）。
func TestPurchasePriceUsesOfficialTimesCoefficient(t *testing.T) {
	got := PurchasePrice(decimal.RequireFromString("1.2"), decimal.RequireFromString("0.8"))
	if got.StringFixed(4) != "0.9600" {
		t.Fatalf("1.2 × 0.8 = 0.96，got %s", got.StringFixed(4))
	}
}
