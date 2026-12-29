package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/fieldmask"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

type agentCandidateKey struct {
	account, staff, customerID int64
	region, keyword            string
	size                       int
}

type agentCandidateSnapshot struct {
	key     agentCandidateKey
	expires time.Time
	rows    []customer.ResourceQuoteCandidate
}

type agentCandidates struct {
	svc    *customer.Service
	reader *supply.ResourceReader
	slots  chan struct{}
	mu     sync.Mutex
	pages  map[string]agentCandidateSnapshot
}

func newAgentCandidates(svc *customer.Service, deps *SupplyDeps) gin.HandlerFunc {
	h := &agentCandidates{svc: svc, slots: make(chan struct{}, 2), pages: make(map[string]agentCandidateSnapshot)}
	if deps != nil {
		h.reader = deps.Resources
	}
	return h.list
}

// 只在一次分页读取期间保留结果。令牌不代替权限，每次响应按当前登录快照裁剪。
func (h *agentCandidates) remember(key agentCandidateKey, rows []customer.ResourceQuoteCandidate) string {
	var buf [16]byte
	rand.Read(buf[:])
	token := hex.EncodeToString(buf[:])
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	var oldest string
	for id, s := range h.pages {
		if !now.Before(s.expires) {
			delete(h.pages, id)
			continue
		}
		if oldest == "" || s.expires.Before(h.pages[oldest].expires) {
			oldest = id
		}
	}
	if len(h.pages) >= 8 {
		delete(h.pages, oldest)
	}
	h.pages[token] = agentCandidateSnapshot{key, now.Add(15 * time.Second), rows}
	return token
}

func (h *agentCandidates) read(ctx context.Context, key agentCandidateKey, token string) ([]customer.ResourceQuoteCandidate, error) {
	if token != "" {
		h.mu.Lock()
		s, ok := h.pages[token]
		h.mu.Unlock()
		if !ok || s.key != key || !time.Now().Before(s.expires) {
			return nil, supply.ErrAgentQuoteRange
		}
		return s.rows, nil
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		return nil, supply.ErrDependencyUnavailable
	}
	resources, err := h.reader.AgentQuoteResources(ctx, key.keyword, key.region)
	if err != nil {
		return nil, err
	}
	rows := make([]customer.ResourceQuoteCandidate, 0, len(resources))
	var last int64
	for _, r := range resources {
		if r == nil || !r.QuoteReadiness.Eligible {
			continue
		}
		row, err := resourceQuoteCandidate(r)
		if errors.Is(err, customer.ErrResourceNotQuotable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.ResourceID <= last || row.Region != key.region {
			return nil, supply.ErrReadContract
		}
		last = row.ResourceID
		rows = append(rows, row)
	}
	return rows, nil
}

func agentCandidateMask(op *middleware.Operator) []string {
	mask := slices.Clone(op.FieldMask)
	for i, k := range mask {
		mask[i] = strings.TrimSpace(k)
	}
	supplyView := slices.Contains(op.Perms, perm.M3View)
	if !supplyView || slices.Contains(mask, "supplier_id") || slices.Contains(mask, "supplier_name") {
		mask = append(mask, "supplier_id", "supplier_name", "supplier_model_id")
	}
	if !supplyView || !slices.Contains(op.Perms, perm.M1View) || !slices.Contains(op.Perms, perm.M5View) || slices.ContainsFunc(mask, func(k string) bool {
		switch k {
		case "cost", "supplier_cost", "unit_cost", "coefficient", "amount", "price_items":
			return true
		}
		return false
	}) {
		mask = append(mask, "unit_cost", "coefficient")
	}
	for _, k := range []string{"connection_ms", "rps", "tps", "cache_hit_rate", "cache_status"} {
		if !supplyView || slices.Contains(mask, "test") || slices.Contains(mask, "metrics") || slices.Contains(mask, k) {
			mask = append(mask, "test_"+k)
		}
	}
	if slices.Contains(mask, "cache_stats") {
		mask = append(mask, "test_cache_status", "test_cache_hit_rate")
	}
	if slices.Contains(mask, "hit_rate") || slices.Contains(mask, "hit_percent") {
		mask = append(mask, "test_cache_hit_rate")
	}
	return mask
}

// @Summary Agent 客户报价候选，按客户区域过滤后分页
// @Tags Agent
// @Security BearerAuth
// @Param id path int64 true "客户 ID"
// @Param keyword query string false "资源关键词"
// @Param page query int false "页码"
// @Param size query int false "每页 1 至 200 条"
// @Param snapshot query string false "连续翻页的短期快照"
// @Success 200 {object} api.APIResponse
// @Router /api/internal/agent/customers/{id}/quote-candidates [get]
func (h *agentCandidates) list(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	op := middleware.OperatorFrom(c)
	if op == nil || op.PortalType != "INTERNAL" || op.OperatorType != "STAFF" || op.StaffID <= 0 {
		response.Error(c, apperr.ErrForbidden)
		return
	}
	id, e := strconv.ParseInt(c.Param("id"), 10, 64)
	keyword := strings.TrimSpace(c.Query("keyword"))
	page, pe := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, se := strconv.Atoi(c.DefaultQuery("size", "20"))
	token := c.Query("snapshot")
	if e != nil || id <= 0 || pe != nil || page < 1 || page > 10000 || se != nil || size < 1 || size > 200 || utf8.RuneCountInString(keyword) > 200 || strings.ContainsRune(keyword, 0) || (token != "" && len(token) != 32) {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	region, err := h.svc.AgentQuoteRegion(ctx, id, scopeOf(op))
	if err != nil {
		response.Error(c, customerErrToAppErr(err))
		return
	}
	key := agentCandidateKey{op.AccountID, op.StaffID, id, region, keyword, size}
	rows, err := h.read(ctx, key, token)
	if errors.Is(err, supply.ErrAgentQuoteRange) {
		response.Success(c, gin.H{"list": []customer.ResourceQuoteCandidate{}, "total": 0, "page": page, "size": size, "complete": false})
		return
	}
	if err != nil || ctx.Err() != nil {
		response.Error(c, apperr.New(10000, "报价候选查询暂不可用，请缩小范围后重试", 503))
		return
	}
	start := min((page-1)*size, len(rows))
	end := min(start+size, len(rows))
	data := gin.H{"list": rows[start:end], "total": len(rows), "page": page, "size": size, "complete": true}
	if end < len(rows) {
		if token == "" {
			token = h.remember(key, rows)
		}
		data["snapshot"] = token
	}
	response.Success(c, fieldmask.Apply(data, agentCandidateMask(op)))
}
