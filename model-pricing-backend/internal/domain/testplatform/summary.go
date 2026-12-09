package testplatform

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Interpret 把平台结果翻译成可直接落库的事实。
//
// 设计取舍：平台的 summary 字段随门类与引擎版本变化，这里按"候选键依次尝试"的
// 宽容策略取值，取不到就留空（页面显示未提供），**绝不编造数值**。
// 数据是否"完整"由 DataComplete 表达，供 Q1 的提交门禁使用；
// 是否"通过"只看 verdict，供登记接入门禁使用。
func Interpret(category Category, state JobState, reportJSON []byte) Outcome {
	out := Outcome{Verdict: state.Verdict}
	passed := state.Verdict == "pass" || state.Verdict == "pass_with_warnings"

	var tier map[string]any
	summary := decodeObject(state.Summary)
	document := decodeObject(reportJSON)
	// 报告的 summary 可能嵌在文档里（{"summary":{...}}），也可能平铺在根上，两种都试。
	nested, _ := lookup(document, "summary").(map[string]any)

	switch category {
	case CategoryProtocolProbe:
		// 判定词表：pass / fail / inconclusive。inconclusive（429、5xx、鉴权失败）
		// 说明"没测出来"，不能当成不通过，交给办理环节重测。
		out.ConnectivityPassed = passed
		out.DataComplete = state.Verdict != "" && state.Verdict != "inconclusive"
	case CategoryBaseline, CategoryComprehensive:
		out.ConnectivityPassed = passed
		// 真机实测：summary 是 {"checks":[{layer,name,result,ttft_ms,duration_ms,...}]}，
		// 没有扁平的 connection_ms。连通耗时取 L1 minimal_chat 的 ttft_ms，
		// 没有再退回 duration_ms；最后才尝试扁平键（兼容旧引擎）。
		check := findCheck("L1", "minimal_chat", summary, nested, document)
		out.ConnectionMS = firstDecimal(check, summary, nested, document,
			"ttft_ms", "duration_ms",
			"connection_ms", "minimal_chat_ms", "first_token_ms", "latency_ms")
		out.DataComplete = passed && out.ConnectionMS != nil
	case CategoryVideoQuality:
		// 视频门类：verdict 取值 FULL/SUSPECT/WATERED/INCONCLUSIVE。
		// 只有 INCONCLUSIVE 表示"没测出来"（欠费、生成失败），其余都算测出来了；
		// WATERED 是画质掺水，属于明确不通过。
		passed := state.Verdict == "FULL" || state.Verdict == "SUSPECT"
		out.ConnectivityPassed = passed
		out.DataComplete = state.Verdict != "" && state.Verdict != "INCONCLUSIVE"
	case CategoryStress:
		// 真机实测：summary.performance_tiers 是档位数组，每档 outcome+summary{concurrency,qps,tps,...}。
		// Q2 口径：取 outcome=completed 的最高并发档（被 limited 的档不选）。
		out.PressurePassed = passed
		tier = bestTier(summary, nested, document)
		out.RPS = firstDecimal(tier, summary, nested, document, "qps", "steady_qps", "last30s_qps", "rps")
		out.TPS = firstDecimal(tier, summary, nested, document, "tps", "steady_tps", "last30s_tps")
		// 业务口径（2026-11-23）：TPS = 输入 TPS + 输出 TPS。
		// 只看输出会把预填充（高缓存命中）场景的吞吐严重低估。
		if in := firstDecimal(tier, summary, nested, document, "input_tps"); in != nil && out.TPS != nil {
			if a, err1 := strconv.ParseFloat(*in, 64); err1 == nil {
				if b, err2 := strconv.ParseFloat(*out.TPS, 64); err2 == nil {
					total := strconv.FormatFloat(a+b, 'f', 2, 64)
					out.TPS = &total
				}
			}
		}
		// 成功率三列（2026-12-09）：平台报告每档都带 ok / errors / requests，
		// 界面要靠它给"有效成功率 X%，低于要求 Y%"这类结论（回调 summary 里没有）。
		out.Availability, out.SampleCount, out.FailureCount = stressSuccess(tier, summary, nested, document)
		// 目标 RPS / 稳态 RPS：只用于报告展示（"6.72 / 目标 10.00 未达标"），不参与判定。
		// 键名按平台可能给的几种都试一遍；都没有就留空，**不推断、不编造**。
		out.TargetRPS = firstDecimal(tier, summary, nested, document,
			"target_rps", "target_qps", "target_qps_open_loop", "open_loop_qps", "目标rps")
		out.SteadyRPS = firstDecimal(tier, summary, nested, document,
			"steady_qps", "steady_rps", "steady_state_qps")
		out.DataComplete = passed && out.RPS != nil && out.TPS != nil
	default:
		out.DataComplete = passed
	}
	out.CacheHitTokens, out.CacheInputTokens = firstTokens(summary, nested, document)
	out.CacheRatioPercent = firstRatio(tier, summary, nested, document,
		"cache_hit_ratio_pct", "cache_hit_ratio", "cache.hit_ratio_pct")
	out.CacheRatioProvided = out.CacheRatioPercent != nil
	if scene := firstString(summary, nested, document, "scene", "cache_scene", "cache.scene"); scene != "" {
		out.Scene = scene
	}
	return out
}

// firstRatio 取缓存命中率百分比。只认 0-100 的数值，超范围视为脏数据丢弃。
func firstRatio(sources ...any) *string {
	var objects []map[string]any
	var keys []string
	for _, source := range sources {
		if object, ok := source.(map[string]any); ok {
			objects = append(objects, object)
			continue
		}
		if key, ok := source.(string); ok {
			keys = append(keys, key)
		}
	}
	for _, object := range objects {
		for _, key := range keys {
			value, ok := numericString(lookup(object, key))
			if !ok {
				continue
			}
			parsed, err := strconv.ParseFloat(value, 64)
			if err != nil || parsed < 0 || parsed > 100 {
				continue
			}
			return &value
		}
	}
	return nil
}

// findCheck 在 summary/报告里定位 checks[] 中 layer+name 命中的一项。
// 真机结构是 {"checks":[...]}；报告里也可能是 {"metrics":{"checks":[...]}}。
func findCheck(layer, name string, sources ...map[string]any) map[string]any {
	for _, source := range sources {
		if source == nil {
			continue
		}
		lists := make([][]any, 0, 2)
		if raw, ok := source["checks"].([]any); ok {
			lists = append(lists, raw)
		}
		if metrics, ok := source["metrics"].(map[string]any); ok {
			if raw, ok := metrics["checks"].([]any); ok {
				lists = append(lists, raw)
			}
		}
		for _, list := range lists {
			for _, item := range list {
				check, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if l, _ := check["layer"].(string); l != layer {
					continue
				}
				if n, _ := check["name"].(string); n == name {
					return check
				}
			}
		}
	}
	return nil
}

// bestTier 选出 outcome=completed 且并发最高的档位，返回该档的 summary 对象。
// 没有可用档位时返回 nil（调用方按缺失处理，不编造数值）。
func bestTier(sources ...map[string]any) map[string]any {
	var best map[string]any
	bestConcurrency := -1.0
	for _, source := range sources {
		if source == nil {
			continue
		}
		tiers, ok := source["performance_tiers"].([]any)
		if !ok {
			if metrics, ok := source["metrics"].(map[string]any); ok {
				tiers, _ = metrics["performance_tiers"].([]any)
			}
		}
		for _, item := range tiers {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if outcome, _ := entry["outcome"].(string); outcome != "completed" {
				continue
			}
			tierSummary, ok := entry["summary"].(map[string]any)
			if !ok {
				continue
			}
			concurrency := 0.0
			if raw, ok := numericString(tierSummary["concurrency"]); ok {
				if parsed, err := strconv.ParseFloat(raw, 64); err == nil {
					concurrency = parsed
				}
			}
			if concurrency > bestConcurrency {
				bestConcurrency, best = concurrency, tierSummary
			}
		}
	}
	return best
}

// decodeObject 宽容解码：非法 JSON 或非对象一律返回空 map，调用方无需判空。
func decodeObject(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return object
}

// lookup 按点分路径取值，支持 map[string]any 逐层下钻。
func lookup(object map[string]any, path string) any {
	if object == nil {
		return nil
	}
	current := any(object)
	for _, segment := range strings.Split(path, ".") {
		asMap, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		next, exists := asMap[segment]
		if !exists {
			return nil
		}
		current = next
	}
	return current
}

// firstDecimal 返回第一个能解析成非负小数的候选值。
func firstDecimal(sources ...any) *string {
	var objects []map[string]any
	var keys []string
	for _, source := range sources {
		if object, ok := source.(map[string]any); ok {
			objects = append(objects, object)
			continue
		}
		if key, ok := source.(string); ok {
			keys = append(keys, key)
		}
	}
	for _, object := range objects {
		for _, key := range keys {
			if value, ok := numericString(lookup(object, key)); ok {
				return &value
			}
		}
	}
	return nil
}

// firstString 返回第一个非空字符串候选值。
func firstString(sources ...any) string {
	var objects []map[string]any
	var keys []string
	for _, source := range sources {
		if object, ok := source.(map[string]any); ok {
			objects = append(objects, object)
			continue
		}
		if key, ok := source.(string); ok {
			keys = append(keys, key)
		}
	}
	for _, object := range objects {
		for _, key := range keys {
			if raw, exists := lookup(object, key).(string); exists && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	return ""
}

// firstTokens 提取缓存命中/输入 token 计数；两者必须同时存在且自洽，否则都留空。
func firstTokens(sources ...map[string]any) (*int64, *int64) {
	for _, object := range sources {
		hit, okHit := integerValue(lookup(object, "cache_hit_tokens"))
		input, okInput := integerValue(lookup(object, "cache_input_tokens"))
		if !okHit {
			hit, okHit = integerValue(lookup(object, "cache_hit_prompt_tokens"))
		}
		if !okInput {
			input, okInput = integerValue(lookup(object, "total_prompt_tokens"))
		}
		if !okHit || !okInput {
			hit, okHit = integerValue(lookup(object, "cache.hit_tokens"))
			input, okInput = integerValue(lookup(object, "cache.input_tokens"))
		}
		if okHit && okInput && input > 0 && hit >= 0 && hit <= input {
			return &hit, &input
		}
	}
	return nil, nil
}

// numericString 把 JSON 数字或数字字符串规范成十进制字符串。
func numericString(value any) (string, bool) {
	switch typed := value.(type) {
	case float64:
		formatted := FormatDecimal(typed)
		if formatted == nil {
			return "", false
		}
		return *formatted, true
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return "", false
		}
		formatted := FormatDecimal(parsed)
		if formatted == nil {
			return "", false
		}
		return *formatted, true
	case string:
		trimmed := strings.TrimSpace(typed)
		if !decimalPattern.MatchString(trimmed) {
			return "", false
		}
		return trimmed, true
	}
	return "", false
}

// integerValue 把 JSON 数字或数字字符串解析成整数。
func integerValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case float64:
		if typed < 0 || typed != float64(int64(typed)) {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// stressSuccess 解析压测的「有效成功率 / 总请求数 / 失败数」。
//
// 平台报告（JSON 版，LiteLLM 风格文档）每档都带：
//
//	requests  总请求数
//	ok        成功请求数
//	errors    失败请求数
//
// 所以优先用**计数**算比率（ok/requests），这样和平台页面上的"成功 100 / 失败 0"
// 完全对得上；只有在计数缺失时才退回平台直接给的百分数（success_rate 等）。
//
// 单位换算是最容易错的地方：平台给的是**百分数**（100 表示 100%），
// 落库的 availability 是 0..1，必须除以 100 —— 存成 13 会被界面算成 1300%。
//
// 老报告没有这些列时返回 (nil, nil, nil)，界面显示「—」而不是报错。
func stressSuccess(tier, summary, nested, document map[string]any) (*string, *int64, *int64) {
	ok := firstInt(tier, summary, nested, document, "ok", "success", "succeeded", "success_count", "success_requests")
	// errors 有两种形态：失败数（数字）或失败明细（数组）。真机报告里是数组（[]=没有失败），
	// 所以先把"数组长度"当失败数，取不到再按数字字段解析。
	failed := errorItemsCount(tier, summary, nested, document)
	if failed == nil {
		failed = firstInt(tier, summary, nested, document, "errors", "failed", "failures", "error_count", "failed_count", "failed_requests")
	}
	total := firstInt(tier, summary, nested, document, "requests", "total_requests", "request_count", "total")

	if total == nil && ok != nil && failed != nil {
		sum := *ok + *failed
		total = &sum
	}
	if total != nil && *total <= 0 {
		total = nil
	}

	var availability *string
	switch {
	case ok != nil && total != nil && *ok >= 0 && *ok <= *total:
		// 计数齐全：用计数算，精确到四位小数（与 numeric(6,4) 对齐）。
		rate := float64(*ok) / float64(*total)
		formatted := strconv.FormatFloat(rate, 'f', 4, 64)
		availability = &formatted
	case ok == nil && failed != nil && total != nil && *failed <= *total:
		rate := float64(*total-*failed) / float64(*total)
		formatted := strconv.FormatFloat(rate, 'f', 4, 64)
		availability = &formatted
	default:
		// 没有计数：退回平台给的百分数（严格要求 0..100）。
		if pct := firstDecimal(tier, summary, nested, document,
			"success_rate", "success_rate_pct", "success_pct", "success_percent", "成功率"); pct != nil {
			if value, err := strconv.ParseFloat(*pct, 64); err == nil && value >= 0 && value <= 100 {
				formatted := strconv.FormatFloat(value/100, 'f', 4, 64)
				availability = &formatted
			}
		}
	}

	// 失败数优先用算术：总数 - 成功数。平台的 errors 数组有时只装"分类后的错误样本"，
	// 空数组并不代表没有失败（真机 8.json 就是 ok=13 / requests=100 / errors=[]），
	// 拿它当 0 会把 error_rate 算成 0。
	if total != nil && ok != nil && *total >= *ok {
		diff := *total - *ok
		failed = &diff
	}
	if availability == nil {
		return nil, nil, nil
	}
	return availability, total, failed
}

// firstInt 返回第一个非负整数候选值（计数类字段用它）。
func firstInt(sources ...any) *int64 {
	var objects []map[string]any
	var keys []string
	for _, source := range sources {
		if object, ok := source.(map[string]any); ok {
			objects = append(objects, object)
			continue
		}
		if key, ok := source.(string); ok {
			keys = append(keys, key)
		}
	}
	for _, object := range objects {
		for _, key := range keys {
			if value, ok := integerValue(lookup(object, key)); ok && value >= 0 {
				result := value
				return &result
			}
		}
	}
	return nil
}

// errorItemsCount 把 errors 当「失败明细数组」读长度（真机报告的形态）。
// 不是数组就返回 nil，交给数字字段那条路。
func errorItemsCount(sources ...map[string]any) *int64 {
	for _, object := range sources {
		if object == nil {
			continue
		}
		for _, key := range []string{"errors", "failures", "error_items", "failed_items"} {
			if items, ok := lookup(object, key).([]any); ok {
				count := int64(len(items))
				return &count
			}
		}
	}
	return nil
}
