package api

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"model_bss/internal/domain/supply"
)

var trialMainland = regexp.MustCompile(`(?i)中国(?:内地|大陆|境内)|国内|大陆地区|内地部署|华[北东南中西]|西[南北]|东北|北京|上海|杭州|深圳|广州|成都|重庆|武汉|南京|青岛|张家口|呼和浩特|乌兰察布|宁夏|天津|贵阳|济南|长沙|福州|厦门|苏州|郑州|西安|沈阳|石家庄|合肥|\b(?:mainland[- ]china|china[- ]mainland|cn-[a-z]+|beijing|shanghai|guangzhou|shenzhen|hangzhou)\b`)
var trialOtherRegion = regexp.MustCompile(`(?i)海外|境外|国际|全球|非中国|大陆以外|港澳|香港|台湾|澳门|新加坡|日本|东京|大阪|美国|美洲|弗吉尼亚|硅谷|德国|法兰克福|欧洲|欧盟|英国|伦敦|印度|孟买|澳大利亚|悉尼|印尼|雅加达|马来西亚|吉隆坡|泰国|曼谷|迪拜|韩国|首尔|加拿大|巴西|中东|东南亚|美元|美金|港元|日元|欧元|新台币|新加坡元|[$€£]|\b(?:USD|HKD|JPY|EUR|GBP|TWD|SGD|global|international|overseas|offshore|outside china|non[- ](?:cn|china)|hong[- ]?kong|maca[ou]|taiwan|singapore|tokyo|japan|virginia|frankfurt|europe|germany|us|usa|uk|sg|jp|hk|tw|mo|eu|ap|intl)\b`)

func trialMainlandItem(item supply.PriceItem, evidence captureEvidence) bool {
	if item.Currency != "CNY" || evidence.Currency != "" && evidence.Currency != "CNY" {
		return false
	}
	source := item.SourceURL
	if source == "" {
		source = evidence.SourceURL
	}
	if !captureTrialURL(source) || evidence.SourceURL != "" && (!captureTrialURL(evidence.SourceURL) || trialOtherRegion.MatchString(evidence.SourceURL)) {
		return false
	}
	u, _ := url.Parse(source)
	if trialOtherRegion.MatchString(u.Hostname() + u.Path) {
		return false
	}
	terms := []string{item.Label, item.Condition, evidence.Value, evidence.Quote, evidence.Scope}
	for _, dims := range []map[string]string{item.Dimensions, evidence.Dimensions} {
		for _, value := range dims {
			terms = append(terms, value)
		}
		if region := strings.TrimSpace(dims["region"]); region != "" {
			if strings.EqualFold(region, "CN") || strings.EqualFold(region, "China") || region == "中国" {
				terms = append(terms, "中国大陆")
			} else if !trialMainland.MatchString(region) {
				return false
			}
		}
	}
	text := strings.Join(terms, " ")
	return !trialOtherRegion.MatchString(text) && (trialMainland.MatchString(text) || strings.HasSuffix(strings.ToLower(u.Hostname()), ".cn"))
}

// Out-of-market prices never reach domestic reviews. Without a region,
// keep prices for reference only, even when evidence warnings are acknowledged.
func captureRegionPrices(model *captureObservedModel, region string) {
	if region != "CN_MAINLAND" && region != "UNKNOWN" {
		return
	}
	model.Data.PriceItems = slices.DeleteFunc(model.Data.PriceItems, func(item supply.PriceItem) bool {
		return region == "UNKNOWN" || !trialMainlandItem(item, captureEvidence{})
	})
	if region == "CN_MAINLAND" {
		model.Fields = slices.DeleteFunc(model.Fields, func(field captureField) bool {
			var item supply.PriceItem
			return isCapturePrice(field) && (json.Unmarshal(field.Raw, &item) != nil || !trialMainlandItem(item, field.Candidate))
		})
		return
	}
	for i := range model.Fields {
		field := &model.Fields[i]
		if !isCapturePrice(*field) {
			continue
		}
		field.CanAdopt = false
		field.Kind = "incompatible"
		field.Reason = "价格区域待确认，本次试抓仅供参考。启用后重新抓取可核对价格。"
	}
}
