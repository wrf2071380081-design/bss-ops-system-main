package supply

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// F12CreditWriteCommand is the normalized input for appending a credit version.
// File ownership, subject authorization, version allocation, and persistence are
// verified by their transaction-bound providers; this validator only checks the
// stable business fields that do not depend on those providers.
type F12CreditWriteCommand struct {
	SubjectType     string
	SubjectID       string
	Direction       string
	Amount          string
	Currency        string
	DocumentName    string
	DocumentNo      string
	FileID          string
	SourceFlowID    string
	SourceModuleKey string
	// ExpectedFlowRevision is a client CAS token. The trusted B/C provider
	// compares it with the current flow under the write transaction; it is
	// never persisted as the source revision.
	ExpectedFlowRevision uint64
	SourceFlowRevision   uint64
	Reason               string
	// Platform 是适用业务平台（CN / OVERSEAS），v2 任务 02；空串 = 未登记。
	Platform string
}

// F12ContractWriteCommand is the normalized input for a contract version.
// Referenced file ownership and write authorization are checked by the
// transaction-bound providers, not by this request-shape validator.
type F12ContractWriteCommand struct {
	Amount               *string
	SubjectType          string
	SubjectID            string
	DocumentName         string
	DocumentNo           string
	FileID               string
	SourceFlowID         string
	SourceModuleKey      string
	ExpectedFlowRevision uint64
	SourceFlowRevision   uint64
	Reason               string
	// AppliesToPlatforms 是适用业务平台（多选），v2 任务 02；空 = 未登记适用范围。
	AppliesToPlatforms []string
	// SettlementCurrency 是合同结算币种（需求 10 §3.2）：三字母大写或空。
	// 空 = 币种未记录（历史合同/暂不登记），**不推断成 CNY** ——
	// 合同币种与主体币种没有派生关系，猜一个等于替业务签字。
	SettlementCurrency string
}

func ValidateF12ContractArchiveCommand(input F12ContractArchiveCommand) (F12ContractArchiveCommand, error) {
	input.SourceFlowID = strings.TrimSpace(input.SourceFlowID)
	input.SourceModuleKey = strings.TrimSpace(input.SourceModuleKey)
	if !validF12ExpectedFlowContext(input.SourceFlowID, input.SourceModuleKey, input.ExpectedFlowRevision) {
		return F12ContractArchiveCommand{}, invalid("expected_flow_revision", "flow, module, and expected revision must form a valid source context")
	}
	if input.SourceFlowRevision != 0 {
		return F12ContractArchiveCommand{}, invalid("source_flow_revision", "must be assigned by the trusted flow provider")
	}
	return input, nil
}

// ValidateF12CreditArchiveCommand 校验授信作废的来源上下文（与合同归档同口径）。
//
// 币种/平台/金额不在入参里：作废的对象是「某一行的 id」，其链键由库里那一行决定，
// 让调用方再传一遍币种等于给了两个真相来源。
func ValidateF12CreditArchiveCommand(input F12CreditArchiveCommand) (F12CreditArchiveCommand, error) {
	input.SourceFlowID = strings.TrimSpace(input.SourceFlowID)
	input.SourceModuleKey = strings.TrimSpace(input.SourceModuleKey)
	if !validF12ExpectedFlowContext(input.SourceFlowID, input.SourceModuleKey, input.ExpectedFlowRevision) {
		return F12CreditArchiveCommand{}, invalid("expected_flow_revision", "flow, module, and expected revision must form a valid source context")
	}
	if input.SourceFlowRevision != 0 {
		return F12CreditArchiveCommand{}, invalid("source_flow_revision", "must be assigned by the trusted flow provider")
	}
	return input, nil
}

func validF12SourceContext(flowID, moduleKey string, revision uint64, requireRevision bool) bool {
	flowID, moduleKey = strings.TrimSpace(flowID), strings.TrimSpace(moduleKey)
	if flowID == "" && moduleKey == "" {
		return revision == 0
	}
	if !validID(flowID) || !validF12Text(moduleKey) {
		return false
	}
	if !requireRevision {
		return revision <= math.MaxInt32
	}
	return revision > 0 && revision <= math.MaxInt32
}

func validF12ExpectedFlowContext(flowID, moduleKey string, expectedRevision uint64) bool {
	flowID, moduleKey = strings.TrimSpace(flowID), strings.TrimSpace(moduleKey)
	if flowID == "" && moduleKey == "" {
		return expectedRevision == 0
	}
	return validID(flowID) && validF12Text(moduleKey) && expectedRevision > 0 && expectedRevision <= math.MaxInt32
}

func ValidateF12ContractWriteCommand(input F12ContractWriteCommand) (F12ContractWriteCommand, error) {
	input.SubjectType = strings.TrimSpace(input.SubjectType)
	input.SubjectID = strings.TrimSpace(input.SubjectID)
	input.DocumentName = strings.TrimSpace(input.DocumentName)
	input.DocumentNo = strings.TrimSpace(input.DocumentNo)
	input.FileID = strings.TrimSpace(input.FileID)
	input.SourceFlowID = strings.TrimSpace(input.SourceFlowID)
	input.SourceModuleKey = strings.TrimSpace(input.SourceModuleKey)
	input.Reason = strings.TrimSpace(input.Reason)
	if input.SubjectType != "SUPPLIER" && input.SubjectType != "CUSTOMER" {
		return F12ContractWriteCommand{}, invalid("subject_type", "expected SUPPLIER or CUSTOMER")
	}
	if !validID(input.SubjectID) {
		return F12ContractWriteCommand{}, invalid("subject_id", "expected a positive bigint string")
	}
	for _, field := range []struct{ name, value string }{
		{"document_name", input.DocumentName}, {"document_no", input.DocumentNo}, {"file_id", input.FileID}, {"reason", input.Reason},
	} {
		if !validF12Text(field.value) {
			return F12ContractWriteCommand{}, invalid(field.name, "field is required and must be valid text")
		}
	}
	if !validF12ExpectedFlowContext(input.SourceFlowID, input.SourceModuleKey, input.ExpectedFlowRevision) {
		return F12ContractWriteCommand{}, invalid("expected_flow_revision", "flow, module, and expected revision must form a valid source context")
	}
	platforms, err := normalizePlatforms(input.AppliesToPlatforms)
	if err != nil {
		return F12ContractWriteCommand{}, err
	}
	input.AppliesToPlatforms = platforms
	// 合同结算币种：允许为空（未记录），填了必须是三字母大写。
	if input.Amount != nil {
		value := strings.TrimSpace(*input.Amount)
		if value != "" {
			amount, err := decimal.NewFromString(value)
			if !f12AmountText.MatchString(value) || len(strings.SplitN(value, ".", 2)[0]) > 18 || strings.HasPrefix(value, "-") || err != nil {
				return F12ContractWriteCommand{}, invalid("amount", "expected a non-negative decimal with at most two fractional digits")
			}
			value = amount.StringFixed(2)
		}
		input.Amount = &value
	}
	input.SettlementCurrency = strings.ToUpper(strings.TrimSpace(input.SettlementCurrency))
	if input.SettlementCurrency != "" && !currencyCode.MatchString(input.SettlementCurrency) {
		return F12ContractWriteCommand{}, invalid("settlement_currency", "expected a three-letter uppercase currency or empty")
	}
	return input, nil
}

// normalizePlatforms 归一化适用业务平台：大写、去重、只允许 CN/OVERSEAS、最多两个、顺序固定。
// 空输入返回空切片（= 未登记），不补造默认值。
func normalizePlatforms(values []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, value := range values {
		v := strings.ToUpper(strings.TrimSpace(value))
		if v == "" {
			continue
		}
		if v != "CN" && v != "OVERSEAS" {
			return nil, invalid("applies_to_platforms", "expected CN or OVERSEAS")
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) > 2 {
		return nil, invalid("applies_to_platforms", "at most two platforms")
	}
	sort.Strings(out)
	return out, nil
}

func ValidateF12CreditWriteCommand(input F12CreditWriteCommand) (F12CreditWriteCommand, error) {
	input.SubjectType = strings.TrimSpace(input.SubjectType)
	input.SubjectID = strings.TrimSpace(input.SubjectID)
	input.Direction = strings.TrimSpace(input.Direction)
	input.Amount = strings.TrimSpace(input.Amount)
	input.Currency = strings.TrimSpace(input.Currency)
	input.DocumentName = strings.TrimSpace(input.DocumentName)
	input.DocumentNo = strings.TrimSpace(input.DocumentNo)
	input.FileID = strings.TrimSpace(input.FileID)
	input.SourceFlowID = strings.TrimSpace(input.SourceFlowID)
	input.SourceModuleKey = strings.TrimSpace(input.SourceModuleKey)
	input.Reason = strings.TrimSpace(input.Reason)

	if input.SubjectType != "SUPPLIER" && input.SubjectType != "CUSTOMER" {
		return F12CreditWriteCommand{}, invalid("subject_type", "expected SUPPLIER or CUSTOMER")
	}
	if !validID(input.SubjectID) {
		return F12CreditWriteCommand{}, invalid("subject_id", "expected a positive bigint string")
	}
	if expected := f12CreditDirection(input.SubjectType); input.Direction != expected {
		return F12CreditWriteCommand{}, invalid("direction", "credit direction does not match subject type")
	}
	// 适用业务平台（v2 任务 02）：单值，可为空（历史未登记）；只允许 CN / OVERSEAS。
	input.Platform = strings.ToUpper(strings.TrimSpace(input.Platform))
	if input.Platform != "" && input.Platform != "CN" && input.Platform != "OVERSEAS" {
		return F12CreditWriteCommand{}, invalid("platform", "expected CN or OVERSEAS")
	}
	if !currencyCode.MatchString(input.Currency) {
		return F12CreditWriteCommand{}, invalid("currency", "expected a three-letter uppercase currency")
	}
	if !f12AmountText.MatchString(input.Amount) {
		return F12CreditWriteCommand{}, invalid("amount", "expected a positive decimal with at most two fractional digits")
	}
	integerPart := strings.SplitN(input.Amount, ".", 2)[0]
	if len(integerPart) > 18 {
		return F12CreditWriteCommand{}, invalid("amount", "amount exceeds the supported precision")
	}
	amount, err := decimal.NewFromString(input.Amount)
	if err != nil || !amount.IsPositive() {
		return F12CreditWriteCommand{}, invalid("amount", "expected a positive decimal with at most two fractional digits")
	}
	input.Amount = amount.StringFixed(2)
	for _, field := range []struct{ name, value string }{
		{"document_name", input.DocumentName}, {"document_no", input.DocumentNo}, {"file_id", input.FileID}, {"reason", input.Reason},
	} {
		if !validF12Text(field.value) {
			return F12CreditWriteCommand{}, invalid(field.name, "field is required and must be valid text")
		}
	}
	if !validF12ExpectedFlowContext(input.SourceFlowID, input.SourceModuleKey, input.ExpectedFlowRevision) {
		return F12CreditWriteCommand{}, invalid("expected_flow_revision", "flow, module, and expected revision must form a valid source context")
	}
	return input, nil
}

func validF12Text(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
