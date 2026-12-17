package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"model_bss/internal/domain/supplier"
	"model_bss/internal/domain/supply"
)

var _ supplier.AgentAssignmentReader = (*ApproveRepo)(nil)

// CanReadAgentAssignment 在会话权限之外复核在职状态和供应商审批资格。
func (r *ApproveRepo) CanReadAgentAssignment(ctx context.Context, staffID int64) (bool, error) {
	var ok bool
	err := r.txOf(ctx).Statement.ConnPool.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM public.internal_staff
			WHERE id = $1 AND status = 'ACTIVE' AND can_approve_supplier
		)`, staffID).Scan(&ok)
	return ok, err
}

// LoadAgentAssignment 通过 000043 的唯一主体关联定位合同、授信和开通流程。
// supplier_profile.id 与 supplier.id 分属不同的编号空间，缺少映射时不能免指派。
func (r *ApproveRepo) LoadAgentAssignment(ctx context.Context, quoteID int64) (int, string, error) {
	db := r.txOf(ctx).Statement.ConnPool
	var version int
	var status string
	var nativeID sql.NullInt64
	err := db.QueryRowContext(ctx, `
		SELECT qs.version_no, qs.status, s.id
		FROM public.quote_sheet qs
		JOIN public.supplier_profile sp ON sp.id = qs.supplier_id
		LEFT JOIN public.supplier s ON s.subject_id = sp.subject_id
		WHERE qs.id = $1`, quoteID).Scan(&version, &status, &nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", supplier.ErrQuoteNotFound
	}
	if err != nil {
		return 0, "", fmt.Errorf("read quote subject: %w", err)
	}
	if status != supplier.QuoteStatusApproving {
		return 0, "", supplier.ErrQuoteNotApprovable
	}
	if !nativeID.Valid {
		return version, "", nil
	}
	var kind, ignoredName string
	if err := db.QueryRowContext(ctx, supply.SubjectBusinessCoverageSQL, "SUPPLIER", nativeID.Int64, "SUPPLIER").
		Scan(&kind, &ignoredName); err != nil {
		return 0, "", fmt.Errorf("read quote business coverage: %w", err)
	}
	return version, kind, nil
}
