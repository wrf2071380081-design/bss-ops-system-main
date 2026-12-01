package testplatform

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// 接口协议（v2 任务 23，对齐 v0.2.3 原型「接口协议」折叠区）。
//
// 为什么要让供应商选：平台的 protocolprobe 会**按探针逐条真打**，默认探
// openai-chat / openai-responses / anthropic-messages 三种。纯 OpenAI 协议的中转站
// 收到 /v1/messages 会返回 403 permission_error，平台汇总结论就成了「无法判定」，
// 而 verdictOK 只认 pass —— 那一行永远过不了。供应商其实只需要勾前两条。
//
// 三条纪律：
//  1. **存平台 id**（openai-chat / openai-responses / …），不存原型 id
//     （chat / responses / messages …）—— 原型 id 发给平台直接 400；
//  2. `path` 可缺省，缺省时平台按自己的目录补。我们不替平台猜路径，猜错比不填更糟；
//  3. 空数组 ≠ 全选：空数组表示「没选」，发单时不传 probes，沿用平台默认，
//     与本次改造前的行为完全一致（存量配置组因此不受影响）。

// Protocol 是一条接口协议定义。
//
// ID 是唯一标识，也是唯一入库的字段之一；Name / Kind 只用于展示与分组，
// Path 是默认路径（可被供应商覆盖）。
type Protocol struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
	Path string `json:"path,omitempty"`
	// Source 只出现在「协议目录」响应里，标明这条来自平台还是内置兜底。
	// 不参与存储也不参与指纹（入库只写 id/path）。
	Source string `json:"-"`
}

// ProtocolSource 标明协议目录取自哪里（只用于接口响应，不入库）。
const (
	// ProtocolSourcePlatform 平台实时返回的目录。
	ProtocolSourcePlatform = "PLATFORM"
	// ProtocolSourceBuiltin 平台不可达时的内置兜底清单。
	ProtocolSourceBuiltin = "BUILTIN"
)

// builtinProtocols 是平台目录的内置副本，**只作兜底**。
//
// 平台将来加协议要能自动跟上，所以正常路径一定是运行时拉取；
// 这份清单只在平台不可达时让页面还能工作（否则配置组对话框直接空掉，
// 供应商连已有的协议都改不了）。
//
// 顺序与平台一致（文本 → 向量 → 排序 → 语音 → 图片 → 视频），前端按它做初始分组。
var builtinProtocols = []Protocol{
	{ID: "openai-chat", Name: "OpenAI Chat Completions", Kind: "chat", Path: "/v1/chat/completions"},
	{ID: "openai-responses", Name: "OpenAI Responses", Kind: "responses", Path: "/v1/responses"},
	{ID: "openai-responses-compact", Name: "OpenAI Responses Compact", Kind: "responses_compact", Path: "/v1/responses/compact"},
	{ID: "anthropic-messages", Name: "Anthropic Messages", Kind: "anthropic", Path: "/v1/messages"},
	{ID: "gemini-generate", Name: "Gemini generateContent", Kind: "gemini", Path: "/v1beta/models/{model}:generateContent"},
	{ID: "openai-embeddings", Name: "OpenAI Embeddings", Kind: "embeddings", Path: "/v1/embeddings"},
	{ID: "openai-rerank", Name: "Rerank", Kind: "rerank", Path: "/v1/rerank"},
	{ID: "openai-tts", Name: "OpenAI TTS", Kind: "tts", Path: "/v1/audio/speech"},
	{ID: "openai-images", Name: "OpenAI Images 生成", Kind: "images", Path: "/v1/images/generations"},
	{ID: "video-ark", Name: "视频 · 火山方舟", Kind: "video", Path: "/api/v3/contents/generations/tasks"},
	{ID: "video-gateway", Name: "视频 · 网关兼容接口 v1", Kind: "video", Path: "/v1/video/generations"},
	{ID: "video-svc2", Name: "视频 · 网关兼容接口 v2", Kind: "video", Path: "/v2/video/generate"},
}

// ProtocolMaxCount 是单个配置组可选的协议上限（与平台目录条数一致）。
const ProtocolMaxCount = 12

// ProtocolSignatureEmpty 是「未选择协议」的签名取值。
//
// 必须是 "default" 而不是空串：`TargetFingerprint` 把各分量用 \x00 连接，
// 空串会让「没选协议」和「选了但签名算出来是空」两件事撞在一起，
// 而且"default"能让人一眼看出这是「走平台默认」而不是「算出来是空的」。
const ProtocolSignatureEmpty = "default"

// BuiltinProtocols 返回内置兜底目录的副本（调用方可以随意改，不会污染包级状态）。
func BuiltinProtocols() []Protocol {
	out := make([]Protocol, len(builtinProtocols))
	copy(out, builtinProtocols)
	return out
}

// NormalizeProtocols 归一化：去空白、丢空 id、**按 id 升序**。
//
// 排序在这里做，是因为它同时决定两件事：入库顺序稳定（前端回显顺序不会跳），
// 以及指纹稳定（供应商勾选顺序不同不该产生不同指纹，否则「改了下顺序」会被当成
// 「换了协议」，旧证据白失效一次）。
func NormalizeProtocols(protocols []Protocol) []Protocol {
	out := make([]Protocol, 0, len(protocols))
	for _, item := range protocols {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		out = append(out, Protocol{
			ID:   id,
			Path: strings.TrimSpace(item.Path),
			// Name / Kind 只是展示字段，存储时不必重复——目录随时能查回来。
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ProtocolSignature 计算「选了哪些协议」的签名，作为 `TargetFingerprint` 的第 5 个分量。
//
// 规则（任务 23 §4）：按 id 升序，每条拼 `id + "|" + path`，再用 \x00 连接；
// **空数组返回 "default"**。
//
// 为什么用 \x00：id 与 path 都是用户可控文本，用逗号/分号拼会有歧义
// （id 里塞一个 `|` 就能让两个不同选择撞出同一个签名）。\x00 不会出现在
// HTTP 路径里，也不会出现在协议 id 里。
func ProtocolSignature(protocols []Protocol) string {
	items := NormalizeProtocols(protocols)
	if len(items) == 0 {
		return ProtocolSignatureEmpty
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.ID+"|"+item.Path)
	}
	return strings.Join(parts, "\x00")
}

// Probe 是发给平台的 `params.probes` 元素。
//
// ⚠️ 平台契约：probes 必须是**对象数组**。传字符串数组直接
// 400 `cannot unmarshal string into Params.probes.0 of type protocolprobe.Probe`。
type Probe struct {
	ID   string `json:"id"`
	Path string `json:"path,omitempty"`
}

// Probes 把协议选择翻译成平台入参。空选择返回 nil（调用方据此不传 probes）。
//
// path 为空时**不带该键**（`omitempty`），让平台按自己的目录补默认路径——
// 我们这边硬填一份默认值，平台改了路径就会两边打架。
func Probes(protocols []Protocol) []Probe {
	items := NormalizeProtocols(protocols)
	if len(items) == 0 {
		return nil
	}
	out := make([]Probe, 0, len(items))
	for _, item := range items {
		out = append(out, Probe{ID: item.ID, Path: item.Path})
	}
	return out
}

// 协议校验的几类错误。都返回带具体值的可读文案，API 层直接当 400 的 message。
var (
	// ErrProtocolRequired 协议项缺少 id。
	ErrProtocolRequired = errors.New("接口协议 id 不能为空")
)

// ValidateProtocols 校验配置组的协议选择。
//
// catalog 是该供应商可用的协议目录（运行时从平台拉取，不可达时是内置兜底）。
// 校验规则（任务 23 §3.1）：
//  1. id 必须非空，且必须在目录内 —— 否则指出**具体是哪个 id**（只说"参数错误"没法排查）；
//  2. path 若给，必须以 `/` 开头，且不含 `://`、不含空格
//     （避免把整条 URL 填进来，拼出来的探测地址就是两层 URL）；
//  3. 同一组内 id 不得重复（重复探同一条协议纯属浪费，且签名会变得难读）；
//  4. 数量上限 ProtocolMaxCount。
//
// 空数组是合法的：表示"未选择"，发单时不传 probes，走平台默认。
func ValidateProtocols(protocols []Protocol, catalog []Protocol) error {
	if len(protocols) > ProtocolMaxCount {
		return fmt.Errorf("最多只能选择 %d 个接口协议，当前 %d 个", ProtocolMaxCount, len(protocols))
	}
	known := make(map[string]struct{}, len(catalog))
	for _, item := range catalog {
		known[strings.TrimSpace(item.ID)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(protocols))
	for _, item := range protocols {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			return ErrProtocolRequired
		}
		if _, ok := known[id]; !ok {
			return fmt.Errorf("未知的接口协议：%s（请从协议清单里选择）", id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("接口协议重复：%s", id)
		}
		seen[id] = struct{}{}
		if err := validateProtocolPath(id, item.Path); err != nil {
			return err
		}
	}
	return nil
}

// validateProtocolPath 校验覆盖路径。
//
// 只做"形态"校验（以 / 开头、不是整条 URL、没有空格），不校验它是否真实存在：
// 供应商可能就是要探一个平台目录里没有的自定义端点，这是允许的（原型也允许改路径）。
func validateProtocolPath(id, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if strings.Contains(path, "://") {
		return fmt.Errorf("接口协议 %s 的路径只填路径部分，不要带协议与域名：%s", id, path)
	}
	if strings.ContainsAny(path, " \t\r\n") {
		return fmt.Errorf("接口协议 %s 的路径不能包含空格：%s", id, path)
	}
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("接口协议 %s 的路径必须以 / 开头：%s", id, path)
	}
	return nil
}
