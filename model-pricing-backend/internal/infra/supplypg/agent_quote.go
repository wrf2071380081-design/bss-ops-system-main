package supplypg

import (
	"context"
	"database/sql"
	"model_bss/internal/domain/supply"
)

// AgentQuoteResources 在加载价格、测试等关联事实之前限制原始资源规模。
// 复用 flat 的过滤、问题行剔除及可报价判定，避免对每页反复重建所有快照。
func (s *ResourceReadStore) AgentQuoteResources(ctx context.Context, q supply.ResourceListQuery) ([]*supply.ResourceSnapshot, error) {
	where, args, err := resourceReadQuery(q, "flat")
	if err != nil {
		return nil, err
	}
	var result []*supply.ResourceSnapshot
	err = s.within(ctx, func(tx *sql.Tx) error {
		const maxResources = 2000
		var count int
		query := "SELECT count(*) FROM (SELECT 1 FROM " + s.table("resource") + " r LEFT JOIN " + s.table("supplier") + " s ON s.id=r.supplier_id LEFT JOIN " + s.table("standard_model") + " m ON m.id=r.standard_model_id WHERE " + where + " LIMIT 2001) bounded"
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
			return err
		}
		if count > maxResources {
			return supply.ErrAgentQuoteRange
		}
		loaded, err := s.load(ctx, tx, where, args)
		if err != nil {
			return err
		}
		if len(loaded) > maxResources {
			return supply.ErrAgentQuoteRange
		}
		// load 按 r.id ASC 返回，过滤不改变顺序。
		for _, entry := range filteredResourceEntries(loaded, q) {
			if entry.view != nil && entry.view.QuoteReadiness.Eligible {
				result = append(result, entry.view)
			}
		}
		return nil
	})
	return result, err
}
