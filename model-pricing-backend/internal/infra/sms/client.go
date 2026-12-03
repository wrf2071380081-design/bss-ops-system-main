// Package sms 是短信平台（api.sms.caih.com）的出站客户端。
//
// 平台接口契约（《短信平台 Http 接入协议 v2_1.6》）：
//
//	POST https://{domain}/sms-partner/pau/v2/{子账号}/sendsms
//	包体：clientid / timestamp / signature / mobile / content / uid
//	签名：MD5(password + clientid + timestamp + body{})
//	      body{} 是除 signature 外其余参数按参数名升序拼成 k1=v1&k2=v2，空值不参与
//
// 短信平台只是通道：它负责把文字发到手机，**不参与验证码校验**。
// 校验由 BSS 自己的 OTP 服务完成（见 internal/domain/auth/otp.go）。
package sms

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Sender 是发送能力的最小端口。未配置凭据时返回 ErrNotConfigured。
type Sender interface {
	Send(ctx context.Context, mobile, content, uid string) (sid string, err error)
	Enabled() bool
}

// ErrNotConfigured 表示未配置短信凭据（或显式关闭）。
var ErrNotConfigured = errors.New("sms: not configured")

// PlatformError 是平台返回的业务错误（code != 0）。
type PlatformError struct {
	Code int
	Msg  string
}

func (e *PlatformError) Error() string {
	return fmt.Sprintf("sms platform code=%d msg=%s", e.Code, e.Msg)
}

// 签名拼法。文档字面上 clientid/timestamp 会重复出现一次（它们也是"其他参数"），
// 但常见实现只对业务字段签名。两种都实现，由配置切换，联调时按平台返回的
// -2 signature 校验失败 来定。
const (
	SignModeWithCommon  = "with_common"
	SignModePayloadOnly = "payload_only"
)

// Config 是客户端配置。
type Config struct {
	// Domain 例如 api.sms.caih.com（不带 scheme）。
	Domain string
	// ClientID 是子账号（d 开头 6 位）。
	ClientID string
	// Password 是密钥，只在服务端配置里出现。
	Password string
	// Timeout 单次请求超时。
	Timeout time.Duration
	// ResolveIP 非空时强制把 Domain 解析到该 IP（不依赖 /etc/hosts）。
	ResolveIP string
	// SignMode 见 SignModeWithCommon / SignModePayloadOnly。
	SignMode string
}

// Client 是短信平台 HTTP 客户端。
type Client struct {
	cfg  Config
	http *http.Client
}

// New 构造客户端。缺 domain/clientid/password 时返回 ErrNotConfigured。
func New(cfg Config) (*Client, error) {
	cfg.Domain = strings.TrimSpace(cfg.Domain)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.Password = strings.TrimSpace(cfg.Password)
	if cfg.Domain == "" || cfg.ClientID == "" || cfg.Password == "" {
		return nil, ErrNotConfigured
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.SignMode == "" {
		cfg.SignMode = SignModeWithCommon
	}
	transport := &http.Transport{
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}
	// 可选 DNS 覆盖：只改拨号目标，URL host 与 TLS SNI 仍是域名，证书校验照常。
	if ip := strings.TrimSpace(cfg.ResolveIP); ip != "" {
		dialer := &net.Dialer{Timeout: cfg.Timeout}
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if host, _, err := net.SplitHostPort(addr); err == nil && host == cfg.Domain {
				addr = net.JoinHostPort(ip, "443")
			}
			return dialer.DialContext(ctx, network, addr)
		}
	}
	return &Client{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout, Transport: transport}}, nil
}

// Enabled 恒为 true：构造成功即视为可用（未配置时构造返回错误，调用方拿 nil）。
func (c *Client) Enabled() bool { return c != nil }

// Send 提交一条短信，返回平台 sid（用于对账与状态回执匹配）。
func (c *Client) Send(ctx context.Context, mobile, content, uid string) (string, error) {
	if c == nil {
		return "", ErrNotConfigured
	}
	mobile = strings.TrimSpace(mobile)
	content = strings.TrimSpace(content)
	if mobile == "" || content == "" {
		return "", errors.New("sms: empty mobile or content")
	}
	timestamp := time.Now().Unix()
	fields := map[string]string{
		"mobile":  mobile,
		"content": content,
		"uid":     uid,
	}
	if c.cfg.SignMode == SignModeWithCommon {
		fields["clientid"] = c.cfg.ClientID
		fields["timestamp"] = strconv.FormatInt(timestamp, 10)
	}
	signature := Sign(c.cfg.Password, c.cfg.ClientID, timestamp, fields)

	payload := map[string]any{
		"clientid":  c.cfg.ClientID,
		"timestamp": timestamp,
		"signature": signature,
		"mobile":    mobile,
		"content":   content,
	}
	if uid != "" {
		payload["uid"] = uid
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	endpoint := "https://" + c.cfg.Domain + "/sms-partner/pau/v2/" + url.PathEscape(c.cfg.ClientID) + "/sendsms"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("sms: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("sms: read response: %w", err)
	}
	var out struct {
		Code *int   `json:"code"`
		Msg  string `json:"msg"`
		SID  string `json:"sid"`
		UID  string `json:"uid"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("sms: decode response: %w (status=%d)", err, resp.StatusCode)
	}
	if out.Code == nil {
		return "", fmt.Errorf("sms: response missing code (status=%d)", resp.StatusCode)
	}
	if *out.Code != 0 {
		return out.SID, &PlatformError{Code: *out.Code, Msg: out.Msg}
	}
	return out.SID, nil
}

// Sign 计算签名：MD5(password + clientid + timestamp + body{})，32 位小写。
//
// fields 必须已经按"该模式是否包含 clientid/timestamp"准备好；
// 这里只负责剔除空值、按参数名升序拼接，避免把签名规则散落到调用点。
func Sign(password, clientID string, timestamp int64, fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for key, value := range fields {
		if strings.TrimSpace(value) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+fields[key])
	}
	raw := password + clientID + strconv.FormatInt(timestamp, 10) + strings.Join(parts, "&")
	sum := md5.Sum([]byte(raw))
	return hex.EncodeToString(sum[:])
}
