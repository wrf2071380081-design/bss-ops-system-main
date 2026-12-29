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
//   - subject_attribute、税率和默认币种由有效注册国家或地区派生
//   - settle_currency 是 settlement_currency 的同值别名
func customerProfileView(profile *customer.CustomerProfile) *customer.CustomerProfile {
	if profile == nil {
		return nil
	}
	view := *profile
	view.RegistrationCountry = supply.NormalizeRegistrationCountry(view.RegistrationCountry)
	attribute, currency, rate := registrationDefaults(view.RegistrationCountry)
	view.SubjectAttribute, view.SettlementCurrency, view.TaxRate = attribute, currency, registrationTaxText(rate)
	view.SettleCurrency = view.SettlementCurrency
	return &view
}
