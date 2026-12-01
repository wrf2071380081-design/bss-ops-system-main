package testplatform

import (
	"strings"
	"testing"
)

// TestProtocolSignatureIsOrderIndependent 是任务 23 §9 第 3 条要求的那条：
// 勾选顺序不该产生不同签名。
//
// 为什么这条重要：签名参与 TargetFingerprint，顺序一变指纹就变，旧证据会白失效一次。
// 供应商在界面上先勾 A 后勾 B，或先勾 B 后勾 A，是同一件业务事实。
func TestProtocolSignatureIsOrderIndependent(t *testing.T) {
	ab := ProtocolSignature([]Protocol{
		{ID: "openai-chat", Path: "/v1/chat/completions"},
		{ID: "openai-responses", Path: "/v1/responses"},
	})
	ba := ProtocolSignature([]Protocol{
		{ID: "openai-responses", Path: "/v1/responses"},
		{ID: "openai-chat", Path: "/v1/chat/completions"},
	})
	if ab != ba {
		t.Fatalf("勾选顺序不该影响签名：\n A→B %q\n B→A %q", ab, ba)
	}
	// 顺带确认不是"两边都是空串"这种假相等。
	if ab == "" || ab == ProtocolSignatureEmpty {
		t.Fatalf("选了协议就不该得到空签名或 default，实际 %q", ab)
	}
}

// TestProtocolSignatureEmptyIsDefault 死守"空选择 = default"这条约定。
//
// 传空串会让「没选协议」和「签名算出来是空」在哈希里撞在一起，
// 而它的下游是「改协议要不要让旧证据失效」——撞了就会出现改完协议旧结果仍然有效。
func TestProtocolSignatureEmptyIsDefault(t *testing.T) {
	cases := map[string][]Protocol{
		"nil":    nil,
		"空切片":    {},
		"只有空 id": {{ID: "   ", Path: "/x"}},
	}
	for name, protocols := range cases {
		if got := ProtocolSignature(protocols); got != ProtocolSignatureEmpty {
			t.Fatalf("%s：空选择必须是 %q，实际 %q", name, ProtocolSignatureEmpty, got)
		}
	}
	// TargetFingerprint 也要把空串兜成 default，否则调用方漏传时签名静默变成空串。
	withEmpty := TargetFingerprint(1, "m", "https://a/v1", "k", "")
	withDefault := TargetFingerprint(1, "m", "https://a/v1", "k", ProtocolSignatureEmpty)
	if withEmpty != withDefault {
		t.Fatalf("空签名应等价于 default：%q vs %q", withEmpty, withDefault)
	}
}

// TestProtocolSignatureChangesWithPathOrSelection 验「改协议/改路径 → 指纹变」（V4 的根据）。
func TestProtocolSignatureChangesWithPathOrSelection(t *testing.T) {
	base := ProtocolSignature([]Protocol{{ID: "openai-chat", Path: "/v1/chat/completions"}})
	changedPath := ProtocolSignature([]Protocol{{ID: "openai-chat", Path: "/v1/chat"}})
	added := ProtocolSignature([]Protocol{
		{ID: "openai-chat", Path: "/v1/chat/completions"},
		{ID: "openai-responses", Path: "/v1/responses"},
	})
	if base == changedPath {
		t.Fatal("改路径必须改变签名（否则改路径不会让旧证据失效）")
	}
	if base == added {
		t.Fatal("多选一条协议必须改变签名")
	}
	// 同一份选择算两次必须稳定（不然每次读列表都会判失效）。
	if again := ProtocolSignature([]Protocol{{ID: "openai-chat", Path: "/v1/chat/completions"}}); again != base {
		t.Fatalf("同一选择签名必须稳定：%q vs %q", base, again)
	}
	// path 省略与空串等价（都表示"用平台默认"）。
	if omitted := ProtocolSignature([]Protocol{{ID: "openai-chat"}}); omitted != ProtocolSignature([]Protocol{{ID: "openai-chat", Path: ""}}) {
		t.Fatal("path 缺省与空串必须等价")
	}
}

// TestValidateProtocols 覆盖任务 23 §3.1 的四条校验。
func TestValidateProtocols(t *testing.T) {
	catalog := BuiltinProtocols()
	cases := []struct {
		name      string
		protocols []Protocol
		wantErr   string // 空 = 期望通过
	}{
		{name: "合法两条", protocols: []Protocol{
			{ID: "openai-chat", Path: "/v1/chat/completions"},
			{ID: "openai-responses"},
		}},
		{name: "空选择合法（走平台默认）"},
		{name: "未知 id", protocols: []Protocol{{ID: "chat"}}, wantErr: "chat"},
		{name: "原型 id 不被接受", protocols: []Protocol{{ID: "messages"}}, wantErr: "messages"},
		{name: "重复 id", protocols: []Protocol{{ID: "openai-chat"}, {ID: "openai-chat"}}, wantErr: "重复"},
		{name: "path 不带前导斜杠", protocols: []Protocol{{ID: "openai-chat", Path: "v1/chat"}}, wantErr: "必须以 / 开头"},
		{name: "path 填了整条 URL", protocols: []Protocol{{ID: "openai-chat", Path: "https://x/v1/chat"}}, wantErr: "不要带协议与域名"},
		{name: "path 含空格", protocols: []Protocol{{ID: "openai-chat", Path: "/v1/ chat"}}, wantErr: "空格"},
		{name: "id 为空", protocols: []Protocol{{ID: ""}}, wantErr: "id 不能为空"},
	}
	for _, tc := range cases {
		err := ValidateProtocols(tc.protocols, catalog)
		if tc.wantErr == "" {
			if err != nil {
				t.Fatalf("%s：不该报错，实际 %v", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%s：应报错（含 %q），实际通过", tc.name, tc.wantErr)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s：错误文案应含 %q，实际 %q", tc.name, tc.wantErr, err.Error())
		}
	}
}

// TestValidateProtocolsRejectsTooMany 校验数量上限（12）。
func TestValidateProtocolsRejectsTooMany(t *testing.T) {
	catalog := BuiltinProtocols()
	protocols := append([]Protocol{}, catalog...)
	protocols = append(protocols, Protocol{ID: "openai-chat"}) // 第 13 个（重复也算超限优先）
	if err := ValidateProtocols(protocols, catalog); err == nil {
		t.Fatal("超过 12 条应被拒")
	}
	if err := ValidateProtocols(catalog[:ProtocolMaxCount], catalog); err != nil {
		t.Fatalf("恰好 12 条应通过，实际 %v", err)
	}
}

// TestProbesShape 死守平台契约：probes 必须是对象数组、path 为空时不带该键。
//
// 这一点在任务 23 §1.2 是**真打**确认过的：字符串数组平台直接 400
// `cannot unmarshal string into Params.probes.0 of type protocolprobe.Probe`。
func TestProbesShape(t *testing.T) {
	if got := Probes(nil); got != nil {
		t.Fatalf("空选择必须返回 nil（调用方据此不传 probes），实际 %#v", got)
	}
	got := Probes([]Protocol{{ID: "openai-responses"}, {ID: "openai-chat", Path: "/v1/chat/completions"}})
	if len(got) != 2 {
		t.Fatalf("应有 2 条，实际 %d", len(got))
	}
	// 按 id 升序 → openai-chat 在前。
	if got[0].ID != "openai-chat" || got[0].Path != "/v1/chat/completions" {
		t.Fatalf("应按 id 升序且保留自定义 path，实际 %#v", got[0])
	}
	if got[1].ID != "openai-responses" || got[1].Path != "" {
		t.Fatalf("未填 path 时应为空（JSON 里不带该键），实际 %#v", got[1])
	}
}

// TestBuiltinProtocolsMatchesPlatformContract 守住建清单与任务书 §1.1 一致。
//
// 平台不可达时这份清单就是供应商看到的全部内容；写错一个 id 就会出现
// 「能选、但发单 400」——那是最难查的一类故障。
func TestBuiltinProtocolsMatchesPlatformContract(t *testing.T) {
	want := []string{
		"openai-chat", "openai-responses", "openai-responses-compact", "anthropic-messages",
		"gemini-generate", "openai-embeddings", "openai-rerank", "openai-tts",
		"openai-images", "video-ark", "video-gateway", "video-svc2",
	}
	items := BuiltinProtocols()
	if len(items) != len(want) {
		t.Fatalf("内置协议应为 %d 项，实际 %d", len(want), len(items))
	}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("第 %d 项应为 %s，实际 %s", i+1, id, items[i].ID)
		}
		if items[i].Path == "" || !strings.HasPrefix(items[i].Path, "/") {
			t.Fatalf("%s 的默认 path 不合法：%q", id, items[i].Path)
		}
	}
	// 返回的是副本：改它不能污染包级状态（否则一次误改会跨请求传染）。
	items[0].ID = "tampered"
	if BuiltinProtocols()[0].ID != "openai-chat" {
		t.Fatal("BuiltinProtocols 必须返回副本")
	}
}
