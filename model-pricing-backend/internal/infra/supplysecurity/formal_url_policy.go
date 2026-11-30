// Package supplysecurity contains environment URL policy for A's formal
// supplier configuration. API keys are stored as entered and are not encrypted.
package supplysecurity

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"

	"model_bss/internal/domain/supply"
)

type IPResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type systemResolver struct{}

func (systemResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

type FormalURLPolicy struct {
	resolver IPResolver
	// demoHosts 是**演示域名白名单**（任务 13 / D8-b）：命中时只跳过「公网可解析」这一项，
	// https、禁 query/fragment/内嵌凭据、禁私网 IP 一律照旧。
	// 默认空 = 严格模式；当前演示环境由配置 formal_config.demo_allowed_hosts 显式打开，
	// **生产必须清空**。
	demoHosts []string
}

// WithDemoHosts 返回带演示域名白名单的副本（"*.example.com" 支持通配一级）。
func (p *FormalURLPolicy) WithDemoHosts(hosts []string) *FormalURLPolicy {
	clean := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if v := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), "."); v != "" {
			clean = append(clean, v)
		}
	}
	if p == nil {
		return &FormalURLPolicy{demoHosts: clean}
	}
	clone := *p
	clone.demoHosts = clean
	return &clone
}

// isDemoHost 判断是否命中演示域名白名单（大小写不敏感，支持 *. 前缀一级通配）。
func (p *FormalURLPolicy) isDemoHost(host string) bool {
	for _, pattern := range p.demoHosts {
		if strings.HasPrefix(pattern, "*.") {
			suffix := pattern[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && strings.Count(host, ".") >= strings.Count(pattern, ".")-1 {
				return true
			}
			continue
		}
		if host == pattern {
			return true
		}
	}
	return false
}

// demoAllowedHosts 是进程级演示域名白名单：装配期由 main 从
// config.formal_config.demo_allowed_hosts 注入（演示环境用，**生产必须为空**）。
// 用包级默认值是为了不改 newSupplyRuntimeDeps 的签名（避免牵动既有测试装配）。
var demoAllowedHosts []string

// SetDemoAllowedHosts 注入演示域名白名单（只应由 main 在启动时调用一次）。
func SetDemoAllowedHosts(hosts []string) {
	clean := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if v := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), "."); v != "" {
			clean = append(clean, v)
		}
	}
	demoAllowedHosts = clean
}

func NewFormalURLPolicy(resolver IPResolver) *FormalURLPolicy {
	if resolver == nil {
		resolver = systemResolver{}
	}
	return &FormalURLPolicy{resolver: resolver, demoHosts: demoAllowedHosts}
}

func (p *FormalURLPolicy) ValidateFormalURL(ctx context.Context, raw string) error {
	if p == nil || p.resolver == nil || ctx == nil || ctx.Err() != nil {
		return supply.ErrDependencyUnavailable
	}
	u, err := url.ParseRequestURI(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Host == "" {
		return supply.ErrForbidden
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return supply.ErrForbidden
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || strings.Contains(host, "%") {
		return supply.ErrForbidden
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicAddress(ip) {
			return supply.ErrForbidden
		}
		return nil
	}
	// D8-b：演示域名只跳过「公网可解析」这一项，其余校验（https/凭据/端口）前面已经做过。
	if p.isDemoHost(host) {
		return nil
	}
	addresses, err := p.resolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return supply.ErrForbidden
	}
	for _, address := range addresses {
		if !isPublicAddress(address.IP) {
			return supply.ErrForbidden
		}
	}
	return nil
}

func isPublicAddress(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	// These ranges are not globally routable even though Go reports some of
	// them as global unicast.
	blocked := []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32"}
	for _, value := range blocked {
		_, network, _ := net.ParseCIDR(value)
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

var _ supply.FormalURLPolicy = (*FormalURLPolicy)(nil)
