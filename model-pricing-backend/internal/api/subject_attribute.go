package api

import (
	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/supply"
)

func registrationDefaults(country string) (attribute, currency string, taxRate *string) {
	attribute = supply.SubjectAttributeForCountry(country)
	return attribute, supply.SettleCurrencyForAttribute(attribute), supply.DefaultTaxRateForCountry(country)
}

func registrationTaxText(taxRate *string) string {
	if taxRate == nil {
		return ""
	}
	return *taxRate
}

// customerProfileView 把客户档案转成对外形状：
//   - 主体分类、默认税率和默认币种由有效注册地区派生，已登记的税率优先
//   - settle_currency 是 settlement_currency 的同值别名
func customerProfileView(profile *customer.CustomerProfile) *customer.CustomerProfile {
	if profile == nil {
		return nil
	}
	view := *profile
	view.RegistrationCountry = supply.NormalizeRegistrationCountry(view.RegistrationCountry)
	attribute, currency, rate := registrationDefaults(view.RegistrationCountry)
	view.SubjectAttribute, view.SettlementCurrency = attribute, currency
	view.RegisteredTaxRate = profile.TaxRate
	if view.TaxRate == "" {
		view.TaxRate = registrationTaxText(rate)
	}
	view.SettleCurrency = view.SettlementCurrency
	return &view
}
