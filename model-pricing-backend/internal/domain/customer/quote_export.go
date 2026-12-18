// Package customer 的 quote_export.go：需求 07「独立正式报价单」的领域实现。
//
// 核心变化（一句话）：报价单从「同客户同编号多版本」改成「每次正式导出生成独立单号、
// 内容不可变」。本文件负责三件事：
//
//  1. 单号：`CQ-YYYYMMDD-NNNN` 的生成与格式校验（流水由仓储按「同客户当日最大值 +1」给）；
//  2. 定稿快照：把客户名、模型行、计费明细、导出人时间**冻结**成 JSON，重下只读它；
//  3. 与既有 `snapshot` 划清界限——那是商务属性留痕（币种/税率），金额链路不读，本文件不碰它。
//
// 并发兜底：删掉 uk_cq_ver 之后，唯一性由 `uk_cq_no` 提供。
// 并发生成同一单号会撞 23505，仓储翻译成 ErrQuoteNoConflict → 上层 409 让用户重试
// （刻意不自动重试：重试会掩盖真并发 bug，与 GenerateQuoteTx 的既有口径一致）。
package customer

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 单号相关错误。
var (
	// ErrQuoteNoInvalid：单号格式不合法（空、超长、含非法字符）。
	ErrQuoteNoInvalid = errors.New("报价单号不合法：允许字母、数字、- 和 _，长度 4~64")
	// ErrQuoteNoConflict：并发生成了同一个单号（unique_violation），提示用户重试。
	ErrQuoteNoConflict = errors.New("该报价单号已存在，请重试")
	// ErrQuoteAlreadyExported：对已定稿的单再次「正式导出」。
	// 定稿内容不可变，要改价请新建草稿——这是需求 07 的核心约束，不能放行。
	ErrQuoteAlreadyExported = errors.New("该报价单已定稿，内容不可变；改价请新建草稿后重新导出")
	// ErrExportedSnapshotMissing：老单没有定稿快照（迁移前导出）。
	ErrExportedSnapshotMissing = errors.New("该报价单没有定稿快照（0.3.3 之前导出），无法按原样重下")
	// ErrQuoteHasNoLines：报价单没有模型行，导出/成单没有意义。
	ErrQuoteHasNoLines = errors.New("报价单没有模型行，不能导出")
)

const (
	// QuoteNoPrefix 是对外单号前缀。
	QuoteNoPrefix = "CQ"
	quoteNoMinLen = 4
	quoteNoMaxLen = 64
	// quoteSeqWidth 是流水位数（0001 起）。超出 4 位照常递增，不截断。
	quoteSeqWidth = 4
)

// quoteNoPattern 允许字母、数字、- 和 _（设计 §3.2：兼容公司既有编号习惯）。
var quoteNoPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// QuoteNoDay 是单号里嵌入的日期部分（按业务时区算，不能用 UTC——
// 晚上 8 点后导出会跨到"第二天"，客户看到的日期就对不上）。
func QuoteNoDay(at time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return at.In(loc).Format("20060102")
}

// FormatQuoteNo 按「前缀-日期-流水」拼单号：CQ-20261218-0001。
func FormatQuoteNo(day string, seq int) string {
	if seq < 1 {
		seq = 1
	}
	return fmt.Sprintf("%s-%s-%0*d", QuoteNoPrefix, day, quoteSeqWidth, seq)
}

// NormalizeQuoteNo 校验并归一化用户手填的单号（去空白）。
//
// 空串返回 ErrQuoteNoInvalid：单号必须显式有值（系统会给默认值，但不接受"空着保存"）。
func NormalizeQuoteNo(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if len([]rune(text)) < quoteNoMinLen || len([]rune(text)) > quoteNoMaxLen || !quoteNoPattern.MatchString(text) {
		return "", ErrQuoteNoInvalid
	}
	return text, nil
}

// ExportedQuoteLine 是定稿快照里的一行（一个模型 + 一个来源）。
//
// 存的是**名称与数值**，不是外键：改客户名、改资源价、供应商改名都不该动已定稿的单。
type ExportedQuoteLine struct {
	StandardModelID      int64               `json:"standard_model_id"`
	ModelName            string              `json:"model_name"`
	OfficialID           string              `json:"official_id,omitempty"`
	SupplierName         string              `json:"supplier_name,omitempty"`
	ResourceID           int64               `json:"resource_id,omitempty"`
	QuotationCoefficient string              `json:"quotation_coefficient,omitempty"`
	Region               string              `json:"region,omitempty"`
	PriceItems           []ExportedPriceItem `json:"price_items,omitempty"`
}

// ExportedPriceItem 是定稿快照里的一个计费项。
type ExportedPriceItem struct {
	Label                string `json:"label,omitempty"`
	PriceItemKey         string `json:"price_item_key,omitempty"`
	Currency             string `json:"currency,omitempty"`
	UnitPrice            string `json:"unit_price,omitempty"`
	OfficialPrice        string `json:"official_price,omitempty"`
	QuotationCoefficient string `json:"quotation_coefficient,omitempty"`
}

// ExportedSnapshot 是 `customer_quote.exported_snapshot` 的结构（下载时唯一依据）。
type ExportedSnapshot struct {
	QuoteNo        string              `json:"quote_no"`
	ExportedAt     string              `json:"exported_at"`
	ExportedBy     int64               `json:"exported_by"`
	ExportedByName string              `json:"exported_by_name,omitempty"`
	CustomerID     int64               `json:"customer_id"`
	CustomerName   string              `json:"customer_name"`
	OurCompany     string              `json:"our_company,omitempty"`
	Currency       string              `json:"currency,omitempty"`
	TaxRate        string              `json:"tax_rate,omitempty"`
	Lines          []ExportedQuoteLine `json:"lines"`
}

// QuoteNoSeqFromNo 从单号里取流水号（只认 `CQ-<8位日期>-<数字>` 形态，其它返回 0）。
//
// 仓储算「当日最大值」时用它兜底比较；格式不合规的历史单号不参与流水计算。
func QuoteNoSeqFromNo(quoteNo, day string) int {
	prefix := fmt.Sprintf("%s-%s-", QuoteNoPrefix, day)
	if !strings.HasPrefix(quoteNo, prefix) {
		return 0
	}
	digits := strings.TrimPrefix(quoteNo, prefix)
	if digits == "" {
		return 0
	}
	seq := 0
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0
		}
		seq = seq*10 + int(r-'0')
		if seq > 1<<30 {
			return 0
		}
	}
	return seq
}
