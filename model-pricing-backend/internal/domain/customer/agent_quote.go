package customer

import (
	"context"
	"strings"
)

// AgentQuoteRegion 每页重新校验客户数据范围，地区只能由客户档案决定。
func (s *Service) AgentQuoteRegion(ctx context.Context, id int64, scope OwnerScope) (string, error) {
	found, allowed, err := s.store.CheckCustomerScope(ctx, id, scope)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrCustomerNotFound
	}
	if !allowed {
		return "", ErrCustomerOutOfScope
	}
	region, err := s.store.LoadCustomerRegion(ctx, id)
	if err != nil {
		return "", err
	}
	region = strings.TrimSpace(region)
	if region == "" {
		return "", ErrResourceRegionMismatch
	}
	return region, nil
}
