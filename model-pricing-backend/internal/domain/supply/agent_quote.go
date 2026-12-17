package supply

import (
	"context"
	"errors"
)

var ErrAgentQuoteRange = errors.New("agent quote resource limit exceeded")

// AgentQuoteResources 独立的批量读取能力，不放开通用 List 的分页限制。
func (r *ResourceReader) AgentQuoteResources(ctx context.Context, keyword, region string) ([]*ResourceSnapshot, error) {
	type agentStore interface {
		AgentQuoteResources(context.Context, ResourceListQuery) ([]*ResourceSnapshot, error)
	}
	if r == nil || region == "" {
		return nil, ErrDependencyUnavailable
	}
	store, ok := r.store.(agentStore)
	if !ok {
		return nil, ErrDependencyUnavailable
	}
	q, err := normalizeResourceQuery(ResourceListQuery{View: "flat", Keyword: keyword, Region: region, Page: 1, Size: 100, SortBy: "id", Order: "asc", NullsLast: true, TieBreakBy: "id"})
	if err != nil {
		return nil, err
	}
	return store.AgentQuoteResources(ctx, q)
}
