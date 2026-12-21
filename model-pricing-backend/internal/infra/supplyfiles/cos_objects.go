package supplyfiles

// 通用 COS 对象存储（2026-12-09）：把「用户上传的文件」从服务器磁盘挪到腾讯云 COS。
//
// 与 f12_attachment_cos_store.go 的分工：
//   · 那边是**合同/授信附件**的专用实现（contracts/ 前缀的 path 式 key + 清单 JSON）；
//   · 这里是**按 key 存对象**的通用实现，给「营业执照 / 资质文件 / 报告」这类
//     "数据库里存一个 key、下载时给签名 URL"的场景用。
//
// 约定（与需求一致）：
//   · 数据库只存 key（如 licenses/32/1730000000000.pdf），**不存全 URL**；
//   · 桶是私有的，读一律走临时签名 URL（默认 5 分钟）；
//   · 没配 COS 时调用方退回本地磁盘，并在启动日志里 warn。
//
// 密钥只从环境变量读：COS_SECRET_ID / COS_SECRET_KEY / COS_REGION / COS_BUCKET，不进仓库。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

// COSObjectStore 是 COS 上的一个私有桶。
type COSObjectStore struct {
	client *cos.Client
	bucket string
	// cfg 保留一份密钥：签名 URL 需要明文密钥，而 cos.Client 不对外暴露它。
	cfg COSObjectConfig
}

// COSObjectConfig 是构造参数（全部来自环境变量）。
type COSObjectConfig struct {
	SecretID  string
	SecretKey string
	Region    string
	Bucket    string
}

// COSObjectConfigFromEnv 读环境变量；缺任何一个都返回 error（由调用方决定"退回本地"）。
func COSObjectConfigFromEnv() (COSObjectConfig, error) {
	cfg := COSObjectConfig{
		SecretID:  strings.TrimSpace(os.Getenv("COS_SECRET_ID")),
		SecretKey: strings.TrimSpace(os.Getenv("COS_SECRET_KEY")),
		Region:    strings.TrimSpace(os.Getenv("COS_REGION")),
		Bucket:    strings.TrimSpace(os.Getenv("COS_BUCKET")),
	}
	var missing []string
	if cfg.SecretID == "" {
		missing = append(missing, "COS_SECRET_ID")
	}
	if cfg.SecretKey == "" {
		missing = append(missing, "COS_SECRET_KEY")
	}
	if cfg.Region == "" {
		missing = append(missing, "COS_REGION")
	}
	if cfg.Bucket == "" {
		missing = append(missing, "COS_BUCKET")
	}
	if len(missing) > 0 {
		return cfg, fmt.Errorf("cos not configured: missing %s", strings.Join(missing, ","))
	}
	return cfg, nil
}

// NewCOSObjectStore 按配置构造。bucket 形如 cos-bucket-asset-bss-1254396208。
func NewCOSObjectStore(cfg COSObjectConfig) (*COSObjectStore, error) {
	if cfg.SecretID == "" || cfg.SecretKey == "" || cfg.Region == "" || cfg.Bucket == "" {
		return nil, errors.New("cos object storage requires secret id, secret key, region and bucket")
	}
	bucketURL, err := url.Parse("https://" + cfg.Bucket + ".cos." + cfg.Region + ".myqcloud.com")
	if err != nil {
		return nil, err
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucketURL}, &http.Client{
		Transport: &cos.AuthorizationTransport{SecretID: cfg.SecretID, SecretKey: cfg.SecretKey},
	})
	return &COSObjectStore{client: client, bucket: cfg.Bucket, cfg: cfg}, nil
}

// NewCOSObjectStoreFromEnv 是"一次装配、多处复用"的入口。
func NewCOSObjectStoreFromEnv() (*COSObjectStore, error) {
	cfg, err := COSObjectConfigFromEnv()
	if err != nil {
		return nil, err
	}
	return NewCOSObjectStore(cfg)
}

// Put 写入一个对象。key 必须是不以 / 开头的相对路径（如 licenses/32/a.pdf）。
func (s *COSObjectStore) Put(ctx context.Context, key string, body []byte, contentType string) error {
	if s == nil || s.client == nil {
		return errors.New("cos object storage is unavailable")
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	if key == "" || len(body) == 0 {
		return errors.New("cos object key and body are required")
	}
	opt := &cos.ObjectPutOptions{}
	if strings.TrimSpace(contentType) != "" {
		opt.ObjectPutHeaderOptions = &cos.ObjectPutHeaderOptions{ContentType: contentType}
	}
	if _, err := s.client.Object.Put(ctx, key, bytes.NewReader(body), opt); err != nil {
		return fmt.Errorf("cos put %s: %w", key, err)
	}
	return nil
}

var ErrCOSObjectExists = errors.New("cos object already exists")

// PutNew is reserved for callers that must never overwrite an object.
func (s *COSObjectStore) PutNew(ctx context.Context, key string, body []byte, contentType string) error {
	if s == nil || s.client == nil || key == "" {
		return errors.New("cos object storage or key is unavailable")
	}
	headers := http.Header{}
	headers.Set("x-cos-forbid-overwrite", "true")
	options := &cos.ObjectPutOptions{ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
		ContentType: contentType, XOptionHeader: &headers,
	}}
	_, err := s.client.Object.Put(ctx, key, bytes.NewReader(body), options)
	var rejected *cos.ErrorResponse
	if errors.As(err, &rejected) && rejected.Response != nil && rejected.Response.StatusCode == http.StatusConflict {
		return ErrCOSObjectExists
	}
	return err
}

// Get 读一个对象（下载/校验用；前端走 SignedURL，不走这里）。
func (s *COSObjectStore) Get(ctx context.Context, key string) ([]byte, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("cos object storage is unavailable")
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	resp, err := s.client.Object.Get(ctx, key, nil)
	if err != nil {
		return nil, fmt.Errorf("cos get %s: %w", key, err)
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

// Delete 删除一个对象（补偿失败写入时用；对象不存在不报错）。
func (s *COSObjectStore) Delete(ctx context.Context, key string) error {
	if s == nil || s.client == nil {
		return errors.New("cos object storage is unavailable")
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	if _, err := s.client.Object.Delete(ctx, key); err != nil {
		return fmt.Errorf("cos delete %s: %w", key, err)
	}
	return nil
}

// SignedURL 生成私有读的临时签名 URL（默认 5 分钟，见 SignedURLTTL）。
func (s *COSObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if s == nil || s.client == nil {
		return "", errors.New("cos object storage is unavailable")
	}
	if ttl <= 0 {
		ttl = SignedURLTTL
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	u, err := s.client.Object.GetPresignedURL(ctx, http.MethodGet, key, s.secretID(), s.secretKey(), ttl, nil)
	if err != nil {
		return "", fmt.Errorf("cos presign %s: %w", key, err)
	}
	return u.String(), nil
}

// SignedURLTTL 是下载链接有效期（需求：5 分钟）。
const SignedURLTTL = 5 * time.Minute

// secretID/secretKey 只为拿签名用：cos.Client 没暴露 transport 的密钥，这里自己再存一份。
func (s *COSObjectStore) secretID() string  { return s.cfg.SecretID }
func (s *COSObjectStore) secretKey() string { return s.cfg.SecretKey }
