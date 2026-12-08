package api

import (
	"strings"
	"testing"
)

func TestOpsSupplierNameExamples(t *testing.T) {
	tests := []struct {
		channel string
		want    string
	}{
		{"网宿科技/GPTImage", "网宿科技"},
		{"网宿科技GPTImage", "网宿科技"},
		{"网宿科技Gemini", "网宿科技"},
		{"网宿科技Gpt", "网宿科技"},
		{"网宿科技Claude", "网宿科技"},
		{"网宿科技Embedding", "网宿科技"},
		{"网宿科技/ GPT-6.2", "网宿科技"},
		{"网宿科技/DoubaoSeed", "网宿科技"},
		{"网宿科技/DoubaoSeed (#189)", "网宿科技"},
		{"网宿GLMFlash", "网宿科技"},
		{"火山引擎 - DeepSeek", "火山引擎"},
		{"腾讯VOD - Hailuo", "腾讯VOD"},
		{"腾讯TokenHub / 智谱GLM", "腾讯TokenHub"},
		{"新灵犀 - kimi", "新灵犀"},
		{"焦作粒算尘数/数据堂特供gpt-image-2", "焦作粒算尘数"},
		{"焦作粒算尘数/TokenMall/DeepSeek", "焦作粒算尘数"},
		{"GZLJ02/kimi", "GZLJ02"},
		{"燧弘华创/kimi-k3", "燧弘华创"},
		{"百度/KIMI", "百度"},
		{"网易/kimi", "网易"},
		{"数据宝 - kimi", "数据宝"},
		{"明略科技/kimi3.1", "明略科技"},
		{"阿里云/Qwen", "阿里云"},
		{"NewApi/Open-Source-Group1", "NewApi"},
		{"临数科技-kimi-k3.1", "临数科技"},
		{"硅基流动 - Qwen系列", "硅基流动"},
		{"UCloud-Grok", "UCloud"},
		{"中发数科/虹仁词元 - 6折资源", "中发数科"},
		{"广州灵鲸/glm", "广州灵鲸"},
		{"京东云/GLM/anthropic协议", "京东云"},
		{"广西浦瀚 - GLM5.3", "广西浦瀚"},
		{"河南乐信", "河南乐信"},
		{"临数文化", "临数文化"},
		{"临数文化DeepSeek", "临数文化"},
		{"临数文化deepseek-v3.2", "临数文化"},
		{"临数文化/DeepSeek", "临数文化"},
		{"临数文化-DeepSeek", "临数文化"},
		{"临数文化_DeepSeek", "临数文化"},
		{"新供应商", "新供应商"},
		{"新供应商Gemini", "新供应商"},
		{"新供应商 - Claude", "新供应商"},
		{"Acme-Cloud", "Acme-Cloud"},
		{"Acme-Cloud-DeepSeek", "Acme-Cloud"},
		{"CloudSmith", "CloudSmith"},
		{"AdsCloud", "AdsCloud"},
		{"NewSupplierDeepSeek", "NewSupplier"},
		{"Acme-CloudDeepSeek", "Acme-Cloud"},
		{"  临数文化　ＤｅｅｐＳｅｅｋ  ", "临数文化"},
		{"临数文化　－　DeepSeek", "临数文化"},
		{"MiniMax", "MiniMax"},
		{"MiniMax/语言模型", "MiniMax"},
		{"未知供应商GPTImage", "未知供应商"},
		{"未知供应商-kimi", "未知供应商"},
		{"网宿科技未知后缀", "网宿科技未知后缀"},
		{"网宿科技备份/GPT", "网宿科技备份"},
		{"网宿科技GPTImage/备用", "网宿科技"},
		{"九章云极-glm5.3", "九章云极"},
		{"涅可斯glm", "涅可斯"},
		{"马来/qwen", "马来"},
		{"网宿科技GlmDSQwen", "网宿科技"},
		{"CSDN-DS", "CSDN"},
		{"网易-Gpt", "网易"},
		{"网易-千问", "网易"},
		{"恒讯科技-DeepSeek", "恒讯科技"},
		{"马来/DS", "马来"},
		{"MiniMax_语言模型", "MiniMax"},
		{"腾讯-AIGC生文能力", "腾讯"},
	}
	for _, test := range tests {
		t.Run(test.channel, func(t *testing.T) {
			if got := opsSupplierName("", test.channel); got != test.want {
				t.Fatalf("opsSupplierName(%q) = %q, want %q", test.channel, got, test.want)
			}
		})
	}
}

func TestOpsSupplierNameConservativeFallback(t *testing.T) {
	channels := []string{
		"", "   ", "普通渠道", "https://example.com/channel", "//example.com/channel",
		"www.example.com/channel", "/channel", "供应商/", "供应商/   ",
		"GPT-6.2", "GPT-6.2/channel", "GPT - 6.2",
		"Claude/代理", "Gemini - 直连", "智谱GLM/渠道", "DS/渠道", "Qwen系列/渠道",
		"12345/kimi", "---/kimi", "普通渠道/GPT",
		"临数文化-", "临数文化_", "DeepSeek", "Gemini", "123456", "https://example.com",
		"默认渠道 - kimi", "测试/GLM", "供应商/模型", "unknown/GPT",
		"网宿科技\n/GPT", "网宿科技\t/GPT", "网宿科技\x00/GPT", "网宿科技\u200b/GPT",
		"网宿科技\u202e/GPT", "供应商\\路径/GPT", "供应商?token=x/GPT",
		"网宿科技/https://example.com", "供应商//GPT", "供应商/ /GPT",
		strings.Repeat("长", 49) + "/kimi", strings.Repeat("a", 49) + "/kimi",
		strings.Repeat("网宿科技", 300) + "/GPT", string([]byte{0xff}) + "/GPT",
	}
	for _, channel := range channels {
		t.Run(channel, func(t *testing.T) {
			if got := opsSupplierName("", channel); got != "" {
				t.Fatalf("unreliable channel %q inferred %q", channel, got)
			}
		})
	}
}

func TestOpsSupplierNameParseNormalization(t *testing.T) {
	tests := []struct {
		channel string
		want    string
	}{
		{"  网宿科技　／　ＧＰＴ－６．２  ", "网宿科技"},
		{"网宿科技∕GPT", "网宿科技"},
		{"网宿科技⁄GPT", "网宿科技"},
		{"火山引擎　—　DeepSeek", "火山引擎"},
		{"临数科技–kimi-k3.1", "临数科技"},
		{"UCloud−Grok", "UCloud"},
		{"网宿 / GLM", "网宿科技"},
		{"ｕｃｌｏｕｄ-Grok", "UCloud"},
		{"Acme-Cloud/GPT-6.2", "Acme-Cloud"},
		{"Acme-Cloud - GPT-6.2", "Acme-Cloud"},
		{"Acme　 Cloud / GPT", "Acme Cloud"},
		{"新供应商 / 自定义模型", "新供应商"},
	}
	for _, test := range tests {
		t.Run(test.channel, func(t *testing.T) {
			original := test.channel
			if got := opsSupplierName("", test.channel); got != test.want {
				t.Fatalf("opsSupplierName(%q) = %q, want %q", test.channel, got, test.want)
			}
			if test.channel != original {
				t.Fatal("original channel changed")
			}
		})
	}
}

func TestOpsSupplierNameExplicitPreferred(t *testing.T) {
	for _, channel := range []string{"网宿科技/GPT", "普通渠道", "https://example.com/channel", ""} {
		if got := opsSupplierName("　 Explicit / Supplier-Name  ", channel); got != "Explicit / Supplier-Name" {
			t.Fatalf("explicit supplier lost: %q", got)
		}
	}
	if got := opsSupplierName(" \t　", "网宿科技/GPT"); got != "网宿科技" {
		t.Fatalf("blank explicit supplier prevented inference: %q", got)
	}
	if got := opsSupplierName("r0018-ls", "临数文化DeepSeek"); got != "r0018-ls" {
		t.Fatal("explicit supplier must not be replaced by channel extraction", got)
	}
}

func TestOpsSupplierInferenceDoesNotChangeGrouping(t *testing.T) {
	input := opsColleagueInput(t, strings.Replace(opsColleagueSample, "网宿科技/DoubaoSeed", "临数文化DeepSeek", 1))
	before, key := opsHash(input), input.groupKey()
	if !strings.Contains(opsSnapshot(input), `"supplier_name":"临数文化"`) {
		t.Fatal("supplier should be extracted for display")
	}
	if opsHash(input) != before || input.groupKey() != key || input.ChannelName != "临数文化DeepSeek" || len(input.ModelNames) != 2 {
		t.Fatal("display preprocessing changed channel, models, grouping or retry hash")
	}
}
