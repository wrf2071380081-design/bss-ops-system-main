package testplatform

import (
	"context"
	"strings"
	"sync"
	"time"

	tpdomain "model_bss/internal/domain/testplatform"
)

// DefaultProtocolCacheTTL 是协议目录的缓存时长。
//
// 10 分钟是"平台加了协议能自动跟上"和"别为了一个下拉把平台打爆"之间的折中：
// 协议目录几乎不变（12 项，加一项是平台侧发版），但配置组对话框每打开一次都会取，
// 不缓存就等于把平台目录接口当成高频读接口。
const DefaultProtocolCacheTTL = 10 * time.Minute

// protocolFetchTimeout 是拉取目录的超时。
//
// 比出站请求超时（30s）短得多，且比可达性探测（10s）还短：
// 这个接口是给页面弹窗用的，用户不该为一次"清单刷新"等十秒。
// 拉不到就降级到内置清单（stale=true），功能不受阻。
const protocolFetchTimeout = 6 * time.Second

// ProtocolCatalog 是协议目录的**运行时**来源（任务 23 §3.2）。
//
// 为什么必须运行时拉：内置那 12 项只是兜底，不能成为唯一来源——
// 平台将来加协议（比如新的视频接口）要能自动出现在下拉里，否则供应商只能选到旧清单。
//
// 降级策略：平台不可达时返回内置 12 项 + stale=true，**绝不 500**。
// 这条比"返回最新"更重要：配置组对话框一旦 500，供应商连已有的 URL/Key 都改不了。
type ProtocolCatalog struct {
	client *Client
	ttl    time.Duration
	now    func() time.Time

	mu        sync.Mutex
	cached    []tpdomain.Protocol
	fetchedAt time.Time
	hasCache  bool
}

// NewProtocolCatalog 构造目录。client 为 nil 表示平台未配置，此时永远返回内置清单。
func NewProtocolCatalog(client *Client, ttl time.Duration) *ProtocolCatalog {
	if ttl <= 0 {
		ttl = DefaultProtocolCacheTTL
	}
	return &ProtocolCatalog{client: client, ttl: ttl, now: time.Now}
}

// WithClock 注入时钟（单测用，避免为了验证缓存过期去 sleep）。
func (c *ProtocolCatalog) WithClock(now func() time.Time) *ProtocolCatalog {
	if c == nil || now == nil {
		return c
	}
	c.now = now
	return c
}

// List 返回协议目录与"是否为降级清单"。
//
// stale=true 有两种情况，前端提示文案都一样（"协议清单为内置兜底，可能不是最新"）：
//   - 平台未配置 / 不可达 → 返回内置 12 项；
//   - 有缓存但还没到过期 → 返回缓存，stale=false（这是正常路径，不是降级）。
func (c *ProtocolCatalog) List(ctx context.Context) (items []tpdomain.Protocol, stale bool) {
	if c == nil || c.client == nil {
		return builtinWithSource(), true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.hasCache && now.Sub(c.fetchedAt) < c.ttl {
		return append([]tpdomain.Protocol(nil), c.cached...), false
	}
	fetchCtx, cancel := context.WithTimeout(ctx, protocolFetchTimeout)
	defer cancel()
	items, err := c.client.Protocols(fetchCtx)
	if err != nil || len(items) == 0 {
		// 失败一律回内置，连"上一次成功的结果"也不复用：
		// 这条口径是给 V6 验的（平台不可达 → 内置 12 项 + stale=true），
		// 而"缓存过就返回旧平台清单"会让"到底降级了没有"变得没法从响应上判断。
		// 代价是平台短暂抖动时下拉可能"少一条刚加的协议"，可接受。
		return builtinWithSource(), true
	}
	for i := range items {
		items[i].Source = tpdomain.ProtocolSourcePlatform
	}
	c.cached = append([]tpdomain.Protocol(nil), items...)
	c.fetchedAt = now
	c.hasCache = true
	return items, false
}

// builtinWithSource 给内置清单打上 BUILTIN 来源标记。
func builtinWithSource() []tpdomain.Protocol {
	items := tpdomain.BuiltinProtocols()
	for i := range items {
		items[i].Source = tpdomain.ProtocolSourceBuiltin
	}
	return items
}

// Find 在目录里按 id 查一条（校验时用来判断"这个 id 平台认不认"）。
func (c *ProtocolCatalog) Find(ctx context.Context, id string) (tpdomain.Protocol, bool) {
	items, _ := c.List(ctx)
	id = strings.TrimSpace(id)
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return tpdomain.Protocol{}, false
}
