package testplatform

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	tpdomain "model_bss/internal/domain/testplatform"
)

// protocolCatalogHandler 是一次成功的目录响应（2 项，够判"来自平台还是内置"）。
func protocolCatalogHandler(hits *int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if r.URL.Path != "/open-api/api/v1/protocolprobe/protocols" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer cons-test" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[
			{"id":"openai-chat","name":"OpenAI Chat Completions","kind":"chat","path":"/v1/chat/completions"},
			{"id":"anthropic-messages","name":"Anthropic Messages","kind":"anthropic","path":"/v1/messages"}
		]}}`))
	}
}

// TestProtocolCatalogFetchesFromPlatform 验正常路径：真的打平台、带 token、标 PLATFORM。
func TestProtocolCatalogFetchesFromPlatform(t *testing.T) {
	var hits int32
	client, _ := newTestClient(t, protocolCatalogHandler(&hits))
	catalog := NewProtocolCatalog(client, DefaultProtocolCacheTTL)

	items, stale := catalog.List(context.Background())
	if stale {
		t.Fatal("平台可达时不该标 stale")
	}
	if len(items) != 2 || items[0].ID != "openai-chat" {
		t.Fatalf("目录应来自平台，实际 %#v", items)
	}
	if items[0].Source != tpdomain.ProtocolSourcePlatform {
		t.Fatalf("来源应为 PLATFORM，实际 %q", items[0].Source)
	}
	if hits != 1 {
		t.Fatalf("应恰好请求平台 1 次，实际 %d", hits)
	}
}

// TestProtocolCatalogCachesWithinTTL 验 10 分钟缓存：TTL 内只打一次平台。
//
// 不 sleep：注入时钟把时间往前推。为了验证「过期后会重取」也顺带验了缓存边界。
func TestProtocolCatalogCachesWithinTTL(t *testing.T) {
	var hits int32
	client, _ := newTestClient(t, protocolCatalogHandler(&hits))
	now := time.Now()
	catalog := NewProtocolCatalog(client, 10*time.Minute).WithClock(func() time.Time { return now })

	if _, stale := catalog.List(context.Background()); stale {
		t.Fatal("首次应成功")
	}
	now = now.Add(9 * time.Minute)
	if _, stale := catalog.List(context.Background()); stale {
		t.Fatal("TTL 内应命中缓存且不标 stale")
	}
	if hits != 1 {
		t.Fatalf("TTL 内不该重复请求平台，实际 %d 次", hits)
	}
	now = now.Add(2 * time.Minute) // 越过 10 分钟
	if _, stale := catalog.List(context.Background()); stale {
		t.Fatal("过期后重取成功，仍不该标 stale")
	}
	if hits != 2 {
		t.Fatalf("过期后应重新请求平台，实际 %d 次", hits)
	}
}

// TestProtocolCatalogFallsBackWhenPlatformUnreachable 是 V6 的单元级依据：
// 平台不可达 → 内置 12 项 + stale=true，**不返回错误**（接口层因此不可能 500）。
func TestProtocolCatalogFallsBackWhenPlatformUnreachable(t *testing.T) {
	client, srv := newTestClient(t, protocolCatalogHandler(new(int32)))
	srv.Close() // 立刻关掉：后续请求一律连接失败
	catalog := NewProtocolCatalog(client, DefaultProtocolCacheTTL)

	items, stale := catalog.List(context.Background())
	if !stale {
		t.Fatal("平台不可达时必须标 stale")
	}
	if len(items) != tpdomain.ProtocolMaxCount {
		t.Fatalf("降级应返回内置 %d 项，实际 %d", tpdomain.ProtocolMaxCount, len(items))
	}
	if items[0].Source != tpdomain.ProtocolSourceBuiltin {
		t.Fatalf("降级来源应为 BUILTIN，实际 %q", items[0].Source)
	}
}

// TestProtocolCatalogFallsBackOnBusinessError 平台回了非 0 code（如 token 过期）也算不可用。
func TestProtocolCatalogFallsBackOnBusinessError(t *testing.T) {
	var hits int32
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":403,"message":"契约面外"}`))
	})
	catalog := NewProtocolCatalog(client, DefaultProtocolCacheTTL)
	items, stale := catalog.List(context.Background())
	if !stale || len(items) != tpdomain.ProtocolMaxCount {
		t.Fatalf("业务错误也应降级到内置清单，实际 stale=%v len=%d", stale, len(items))
	}
	if hits != 1 {
		t.Fatalf("应请求 1 次，实际 %d", hits)
	}
}

// TestProtocolCatalogWithoutClientReturnsBuiltin 未配置平台时的形态。
func TestProtocolCatalogWithoutClientReturnsBuiltin(t *testing.T) {
	items, stale := NewProtocolCatalog(nil, 0).List(context.Background())
	if !stale || len(items) != tpdomain.ProtocolMaxCount {
		t.Fatalf("未配置平台应返回内置清单 + stale，实际 stale=%v len=%d", stale, len(items))
	}
}
