package api

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var opsSupplierPrefixes = []struct {
	name      string
	canonical string
}{
	{"网宿科技", "网宿科技"},
	{"网宿", "网宿科技"},
	{"火山引擎", "火山引擎"},
	{"腾讯VOD", "腾讯VOD"},
	{"腾讯TokenHub", "腾讯TokenHub"},
	{"新灵犀", "新灵犀"},
	{"焦作粒算尘数", "焦作粒算尘数"},
	{"GZLJ02", "GZLJ02"},
	{"燧弘华创", "燧弘华创"},
	{"百度", "百度"},
	{"网易", "网易"},
	{"数据宝", "数据宝"},
	{"明略科技", "明略科技"},
	{"阿里云", "阿里云"},
	{"NewApi", "NewApi"},
	{"临数科技", "临数科技"},
	{"硅基流动", "硅基流动"},
	{"UCloud", "UCloud"},
	{"中发数科", "中发数科"},
	{"广州灵鲸", "广州灵鲸"},
	{"京东云", "京东云"},
	{"广西浦瀚", "广西浦瀚"},
	{"河南乐信", "河南乐信"},
	{"九章云极", "九章云极"},
	{"涅可斯", "涅可斯"},
	{"马来", "马来"},
	{"CSDN", "CSDN"},
	{"恒讯科技", "恒讯科技"},
	{"MiniMax", "MiniMax"},
}

func opsSupplierName(explicit, channel string) string {
	if supplied := strings.TrimSpace(explicit); supplied != "" {
		return supplied
	}
	if len(channel) > 1024 || !utf8.ValidString(channel) {
		return ""
	}
	for _, character := range channel {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return ""
		}
	}
	parsed := strings.Map(func(character rune) rune {
		if character >= '\uff01' && character <= '\uff5e' {
			character -= 0xfee0
		}
		switch character {
		case '\u2044', '\u2215', '\u29f8':
			return '/'
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212', '\ufe58', '\ufe63':
			return '-'
		}
		return character
	}, channel)
	parsed = strings.Join(strings.Fields(parsed), " ")
	if parsed == "" || strings.ContainsAny(parsed, ":\\?@=<>%") || strings.Contains(strings.ToLower(parsed), "www.") {
		return ""
	}
	for _, segment := range strings.Split(parsed, "/") {
		if strings.TrimSpace(segment) == "" {
			return ""
		}
	}
	separator := strings.Index(parsed, "/")
	if dash := strings.Index(parsed, " - "); dash >= 0 && (separator < 0 || dash < separator) {
		separator = dash
	}
	if separator >= 0 {
		parsed = strings.TrimSpace(parsed[:separator])
	}
	return opsSupplierFromChannel(parsed)
}

func opsSupplierFromChannel(value string) string {
	for _, prefix := range opsSupplierPrefixes {
		if strings.EqualFold(value, prefix.name) {
			return prefix.canonical
		}
		if !strings.HasPrefix(strings.ToLower(value), strings.ToLower(prefix.name)) {
			continue
		}
		suffix := strings.TrimLeft(value[len(prefix.name):], " -_")
		if opsSupplierModelPrefix(suffix) {
			return prefix.canonical
		}
	}
	for index := range value {
		if index == 0 {
			continue
		}
		suffix := value[index:]
		if !opsSupplierModelPrefix(suffix) {
			continue
		}
		previous := value[index-1]
		lower := strings.ToLower(suffix)
		if (previous >= 'A' && previous <= 'Z' || previous >= 'a' && previous <= 'z') && (strings.HasPrefix(lower, "ds") || strings.HasPrefix(lower, "glm") || strings.HasPrefix(lower, "gpt")) {
			continue
		}
		candidate := strings.TrimRight(value[:index], " -_")
		if opsSupplierCandidate(candidate) {
			return opsSupplierCanonical(candidate)
		}
	}
	if opsSupplierCandidate(value) {
		return opsSupplierCanonical(value)
	}
	return ""
}

func opsSupplierCanonical(value string) string {
	for _, prefix := range opsSupplierPrefixes {
		if strings.EqualFold(value, prefix.name) {
			return prefix.canonical
		}
	}
	return value
}

func opsSupplierCandidate(candidate string) bool {
	length := utf8.RuneCountInString(candidate)
	if length < 2 || length > 48 || opsSupplierModelPrefix(candidate) && !strings.EqualFold(candidate, "MiniMax") {
		return false
	}
	switch strings.ToLower(candidate) {
	case "供应商", "渠道", "普通渠道", "默认渠道", "测试", "测试渠道", "未知", "未知渠道", "unknown", "default", "test", "channel", "supplier", "null", "none", "n/a":
		return false
	}
	letters := make(map[rune]bool)
	for index, character := range candidate {
		if unicode.IsLetter(character) {
			letters[unicode.ToLower(character)] = true
			continue
		}
		if unicode.IsDigit(character) {
			continue
		}
		if index == 0 || index+utf8.RuneLen(character) == len(candidate) || !strings.ContainsRune(" -_&·()", character) {
			return false
		}
	}
	return len(letters) >= 2
}

func opsSupplierModelPrefix(value string) bool {
	lower := strings.ToLower(value)
	for _, prefix := range []string{
		"gpt", "chatgpt", "gemini", "claude", "glm", "智谱", "deepseek", "ds", "qwen", "通义", "千问", "kimi", "grok", "hailuo", "minimax", "doubao", "豆包", "llama", "mistral", "embedding", "模型", "语言模型", "aigc",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
