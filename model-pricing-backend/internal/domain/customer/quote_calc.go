// Package customer 的 quote_calc.go：报价行的「基准金额 → 系数」反算与毛利。
//
// 为什么单独成文件、还用 math/big：
//
//	金额反算要做**向上取整到 3 位**（ceil），而 float64 的 1/1.2 = 0.8333333333333334
//	在某些边界上会落到 0.8339999…，Ceil 就少进一位（本该 0.834 变 0.833）。
//	所以这里一律在**整数域**做：把金额与官方价放大到同一标度，用 big.Int 做
//	(num + den - 1) / den，最后再除回 1000——全程没有浮点，也没有任何"精度截断后再判断"。
//
// 与既有「毛利率 → 系数」的 6 位取整是两套口径，**刻意不合并**（设计 §8 风险 2）：
// 那条是销售自己填毛利率倒推系数，允许 6 位；这里是"填金额反算对外报价"，价格型统一 3 位。
package customer

import (
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/shopspring/decimal"
)

// 金额反算相关错误。
var (
	// ErrAmountInputInvalid 金额模式必须填正数。
	ErrAmountInputInvalid = errors.New("销售金额必须是大于 0 的数字")
	// ErrOfficialPriceInvalid 该价项没有可用的官方基准价，无法反算。
	ErrOfficialPriceInvalid = errors.New("该计费项缺少官方基准价，无法按金额反算")
	// ErrQuoteCalcMismatch 前端传来的系数/单价与反算结果不一致（不允许直传"算好的值"）。
	ErrQuoteCalcMismatch = errors.New("系数或单价与金额反算结果不一致")
)

// 计价方式（customer_quote_item.pricing_mode，需求 06）。
const (
	// QuotePricingCoefficient 原倍率报价：销售填毛利率/系数，沿用 6 位取整口径。
	QuotePricingCoefficient = "COEFFICIENT"
	// QuotePricingAmount 基准金额报价：销售填销售金额，反算出 3 位系数。
	QuotePricingAmount = "AMOUNT"
)

// 价型的标度：金额与官方价都按 1e8 放大（数值与原库 numeric(20,8) 对齐），
// 系数固定 3 位（放大 1e3）。这两个常量是反算能"精确"的全部依赖。
const (
	priceScale       = 8
	coefficientScale = 3
)

// AmountReprice 是一次「金额 → 系数」反算的完整结果（界面要连偏差一起展示）。
type AmountReprice struct {
	// RawRatio 未取整的倍率（展示用，4 位），例如 0.8333。
	RawRatio string
	// Coefficient 向上取整后的最终倍率（3 位），例如 0.834。
	Coefficient string
	// SalePrice 用**取整后**的系数重算的实际单价，例如 1.0008；
	// 必须重算而不是用 amount 原值，否则明细里的"销售价"与系数对不上。
	SalePrice string
	// RoundingDiff 取整带来的金额差（销售价 − 输入金额），例如 0.0008。
	RoundingDiff string
}

// CeilToCoefficient 计算 ceil(amount / officialPrice, 3)，全程整数运算。
//
// 约定：
//   - amount 必须 > 0，officialPrice 必须 > 0（官方价缺失时不该走到这里，但也不猜）；
//   - 结果为 3 位小数的 decimal（例如 0.834），不做四舍五入。
func CeilToCoefficient(amount, officialPrice decimal.Decimal) (decimal.Decimal, error) {
	if !amount.IsPositive() {
		return decimal.Zero, ErrAmountInputInvalid
	}
	if !officialPrice.IsPositive() {
		return decimal.Zero, ErrOfficialPriceInvalid
	}
	// 把两者都放大到 1e8 的整数域。Round 只是防御：超过 8 位小数的输入按库的标度截断，
	// 而不是让它带着不可控的尾数进入整数除法。
	aScaled := toScaledInt(amount, priceScale)
	pScaled := toScaledInt(officialPrice, priceScale)
	// k = ceil(amount*1000 / price) = (amountScaled*1000 + priceScaled - 1) / priceScaled
	numerator := new(big.Int).Mul(aScaled, big.NewInt(1000))
	numerator.Add(numerator, new(big.Int).Sub(pScaled, big.NewInt(1)))
	k := new(big.Int).Quo(numerator, pScaled) // 两个正数，Quo 即向下取整（已被 +den-1 变成向上）
	if k.Sign() <= 0 {
		// 金额远小于单价时（例如 1e-8 对 1.2），ceil 后仍是 1 个最小单位；
		// 真为 0 只可能是入参被截断成 0，按 0.001 兜底会让价格凭空变大，所以报错。
		return decimal.Zero, ErrAmountInputInvalid
	}
	// k / 1000：用 decimal 的 scale 表示，避免再除一次丢精度。
	return decimal.NewFromBigInt(k, -coefficientScale), nil
}

// trimDecimalText 去掉小数尾零（"0.40080000" → "0.4008"）。
//
// 与 repo 包里的 trimDecimal 是同一件事，但那是 repo 私有的；
// domain 不能反向依赖 repo，所以这里放一份最小实现（只处理展示文本）。
func trimDecimalText(value string) string {
	if !strings.Contains(value, ".") {
		return value
	}
	trimmed := strings.TrimRight(value, "0")
	trimmed = strings.TrimRight(trimmed, ".")
	if trimmed == "" || trimmed == "-" {
		return "0"
	}
	return trimmed
}

// toScaledInt 把 decimal 放大 10^scale 并转成 big.Int（带四舍五入防御）。
func toScaledInt(value decimal.Decimal, scale int32) *big.Int {
	scaled := value.Shift(scale).Round(0)
	return scaled.BigInt()
}

// ComputeAmountReprice 是界面与保存校验共用的入口：给定金额与官方价，算出全套展示值。
func ComputeAmountReprice(amountText, officialPriceText string) (*AmountReprice, error) {
	amount, err := decimal.NewFromString(strings.TrimSpace(amountText))
	if err != nil {
		return nil, ErrAmountInputInvalid
	}
	official, err := decimal.NewFromString(strings.TrimSpace(officialPriceText))
	if err != nil || !official.IsPositive() {
		return nil, ErrOfficialPriceInvalid
	}
	coefficient, err := CeilToCoefficient(amount, official)
	if err != nil {
		return nil, err
	}
	sale := SalePrice(official, coefficient)
	return &AmountReprice{
		// 未取整倍率给 4 位就够看（0.8333），不做二次取整。
		RawRatio:     trimDecimalText(amount.DivRound(official, 4).StringFixed(4)),
		Coefficient:  coefficient.StringFixed(coefficientScale),
		SalePrice:    trimDecimalText(sale.StringFixed(priceScale)),
		RoundingDiff: trimDecimalText(sale.Sub(amount).StringFixed(priceScale)),
	}, nil
}

// SalePrice 销售价 = 官方基准价 × 销售系数。
//
// 必须用**取整后**的系数：明细里"销售价 = 官方价 × 系数"这条恒等式是前端校验的依据，
// 拿未取整的倍率去乘会差 0.0001 级别，界面上就出现"系数 0.834、单价 1.0007"的矛盾。
func SalePrice(officialPrice, coefficient decimal.Decimal) decimal.Decimal {
	return officialPrice.Mul(coefficient)
}

// PurchasePrice 采购价 = 官方基准价 × 采购系数（resource.coefficient）。
//
// 注意：这不是成本域的 unit_cost（那含损耗与通道费），报价明细不用成本基线口径。
func PurchasePrice(officialPrice, purchaseCoefficient decimal.Decimal) decimal.Decimal {
	return officialPrice.Mul(purchaseCoefficient)
}

// 毛利口径（margin_basis）。
const (
	// MarginBasisCoefficientDiff 按系数差算，与价格差数学等价，标出来便于追溯。
	MarginBasisCoefficientDiff = "COEFFICIENT_DIFF"
	// MarginBasisPending 缺采购系数或官方价，显示「待核对」而不是 0。
	MarginBasisPending = "PENDING"
)

// GrossMarginPercent 毛利率 = (销售价 − 采购价) ÷ 销售价，返回两位小数的百分数。
//
// 缺任一依据（销售价 ≤ 0 / 采购价缺失）返回 ok=false，调用方显示「待核对」——
// 显示 0 会被误读成"毛利为零"，那是完全不同的一件事。
func GrossMarginPercent(salePrice, purchasePrice decimal.Decimal, hasPurchase bool) (decimal.Decimal, bool) {
	if !hasPurchase || !salePrice.IsPositive() {
		return decimal.Zero, false
	}
	diff := salePrice.Sub(purchasePrice)
	return diff.Div(salePrice).Mul(decimal.NewFromInt(100)).Round(2), true
}

// ValidateAmountQuote 服务端保存时的自洽校验（设计 §5.2 的 40002）：
// 金额模式下，前端传来的系数与单价必须与反算结果一致，不允许直传"算好的值"。
//
// 比较前把系数规整到 3 位、单价按 1e8 标度比较，避免 "0.8340" 与 "0.834" 这类
// 纯文本差异被当成不一致。
func ValidateAmountQuote(amount, officialPrice, coefficient, unitPrice string) error {
	expected, err := ComputeAmountReprice(amount, officialPrice)
	if err != nil {
		return err
	}
	gotCoefficient, err := decimal.NewFromString(strings.TrimSpace(coefficient))
	if err != nil {
		return ErrQuoteCalcMismatch
	}
	if !gotCoefficient.Equal(decimal.RequireFromString(expected.Coefficient)) {
		return fmt.Errorf("%w：金额 %s ÷ 官方价 %s 应得系数 %s，收到 %s",
			ErrQuoteCalcMismatch, amount, officialPrice, expected.Coefficient, strings.TrimSpace(coefficient))
	}
	if strings.TrimSpace(unitPrice) != "" {
		gotPrice, err := decimal.NewFromString(strings.TrimSpace(unitPrice))
		if err != nil {
			return ErrQuoteCalcMismatch
		}
		expectedPrice := decimal.RequireFromString(expected.SalePrice)
		if !gotPrice.Round(int32(priceScale)).Equal(expectedPrice) {
			return fmt.Errorf("%w：官方价 %s × 系数 %s 应得单价 %s，收到 %s",
				ErrQuoteCalcMismatch, officialPrice, expected.Coefficient, expected.SalePrice, strings.TrimSpace(unitPrice))
		}
	}
	return nil
}
