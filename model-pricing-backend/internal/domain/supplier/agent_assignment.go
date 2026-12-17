package supplier

import (
	"context"
	"errors"

	"model_bss/internal/domain/supply"
)

// AgentAssignmentReader 独立扩展，保持原审批存储接口不变。
type AgentAssignmentReader interface {
	CanReadAgentAssignment(ctx context.Context, staffID int64) (bool, error)
	LoadAgentAssignment(ctx context.Context, quoteID int64) (version int, coverage string, err error)
}

// AgentQuoteAssignment 只返回指派决策所需的信息。
type AgentQuoteAssignment struct {
	QuoteID          int64  `json:"quote_id"`
	VersionNo        int    `json:"version_no"`
	TechRequired     bool   `json:"tech_required"`
	BusinessRequired bool   `json:"business_required"`
	CoverageKind     string `json:"coverage_kind"`
}

// AgentAssignmentRequirements 在查询报价前校验员工实时审批资格，避免泄露报价是否存在。
func (s *ApproveService) AgentAssignmentRequirements(ctx context.Context, quoteID int64, scope OwnerScope) (*AgentQuoteAssignment, error) {
	reader, ok := s.store.(AgentAssignmentReader)
	if !ok {
		return nil, errors.New("agent quote assignment reader unavailable")
	}
	qualified, err := reader.CanReadAgentAssignment(ctx, scope.StaffID)
	if err != nil {
		return nil, err
	}
	if !qualified {
		return nil, ErrQuoteScopeForbidden
	}
	if err := s.CheckScope(ctx, quoteID, scope); err != nil {
		return nil, err
	}
	version, kind, err := reader.LoadAgentAssignment(ctx, quoteID)
	if err != nil {
		return nil, err
	}
	if version <= 0 {
		return nil, errors.New("invalid quote version")
	}
	required := supply.BusinessCoverageNeedsAssignee(kind)
	switch kind {
	case "":
		kind = "NONE"
	case "DOCUMENT", "CREDIT", "FLOW":
	default:
		return nil, errors.New("unknown supplier business coverage")
	}
	return &AgentQuoteAssignment{
		QuoteID: quoteID, VersionNo: version, TechRequired: true,
		BusinessRequired: required, CoverageKind: kind,
	}, nil
}
