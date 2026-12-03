package supply

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrConfigInUse    = errors.New("formal configuration is referenced by resources")
	ErrConfigInactive = errors.New("formal configuration is inactive")
)

// FormalURLPolicy is a local environment policy, not an HTTP connectivity test.
type FormalURLPolicy interface {
	ValidateFormalURL(context.Context, string) error
}

type FormalConfigInput struct {
	Scope             string  `json:"scope"`
	BaseURL           string  `json:"base_url"`
	APIKey            *string `json:"-"`
	ExternalConfirmed bool    `json:"external_confirmed"`
	// Note 是「说明」（任务 19 / D8-a）：给运营/商务留一句人话，
	// 例如「已在供应商自建网关注册，需商务确认计费口径」。表里早就有 note 列，
	// 之前只是没贯通到 API/表单，所以一直是 NULL。
	Note string `json:"note,omitempty"`
	// ConfigGroupID 是所属准入配置组：同组模型共用一条正式配置（2026-11-20）。
	ConfigGroupID *int64 `json:"config_group_id,omitempty"`
	// Region 是配置服务的部署节点。空则沿用供应商主体区域（历史行为）；
	// 明确传入时以资源部署区域为准——同一供应商可同时有国内/海外资源。
	Region string `json:"region,omitempty"`
}

// FormalConfig is a persistence aggregate. Transport and audit use View, never
// the aggregate. APIKey is stored as entered for internal use and must never be
// included in a response or audit log.
type FormalConfig struct {
	ID                string
	SupplierID        string
	Region            string
	Scope             string
	BaseURL           string
	ConfigGroupID     *int64
	Note              string
	APIKey            string `json:"-"`
	LegacyEncrypted   bool   `json:"-"`
	Status            string
	Revision          uint64
	CreatedBy         string
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ConfirmedBy       string
	ConfirmedAt       time.Time
	ConfirmedRevision uint64
}

func (c *FormalConfig) Clone() *FormalConfig {
	if c == nil {
		return nil
	}
	copy := *c
	return &copy
}

type FormalConfigView struct {
	ID                string    `json:"id"`
	SupplierID        string    `json:"supplier_id"`
	Region            string    `json:"region"`
	Scope             string    `json:"scope"`
	BaseURL           string    `json:"base_url"`
	Note              string    `json:"note,omitempty"`
	ConfigGroupID     string    `json:"config_group_id,omitempty"`
	HasAPIKey         bool      `json:"has_api_key"`
	APIKeyMask        string    `json:"api_key_mask"`
	Status            string    `json:"status"`
	Revision          uint64    `json:"revision,string"`
	CreatedBy         string    `json:"created_by"`
	UpdatedBy         string    `json:"updated_by"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	ConfirmedBy       string    `json:"confirmed_by"`
	ConfirmedAt       time.Time `json:"confirmed_at"`
	ConfirmedRevision uint64    `json:"confirmed_revision,string"`
}

func (c *FormalConfig) View() *FormalConfigView {
	if c == nil {
		return nil
	}
	hasKey := c.APIKey != "" && !c.LegacyEncrypted
	mask := ""
	if hasKey {
		mask = "********"
	}
	groupID := ""
	if c.ConfigGroupID != nil {
		groupID = fmt.Sprintf("%d", *c.ConfigGroupID)
	}
	return &FormalConfigView{ID: c.ID, SupplierID: c.SupplierID, Region: c.Region, Scope: c.Scope, BaseURL: c.BaseURL,
		Note:          c.Note,
		ConfigGroupID: groupID,
		HasAPIKey:     hasKey, APIKeyMask: mask, Status: c.Status, Revision: c.Revision,
		CreatedBy: c.CreatedBy, UpdatedBy: c.UpdatedBy, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		ConfirmedBy: c.ConfirmedBy, ConfirmedAt: c.ConfirmedAt, ConfirmedRevision: c.ConfirmedRevision}
}

type FormalConfigSupplier struct{ ID, BuyerID, Region, Status string }
type FormalConfigOperation struct {
	EntityType string
	EntityID   string
	SupplierID string
	Action     string
	ActorID    string
	Reason     string
	RequestID  string
	Before     *FormalConfigView
	After      *FormalConfigView
	OccurredAt time.Time
}
type FormalConfigUnitOfWork interface {
	// Join an existing transaction when present; do not independently commit
	// inside the shared idempotency or B onboarding transaction.
	Within(context.Context, func(FormalConfigTransaction) error) error
}
type FormalConfigTransaction interface {
	// Binding, resource linking and disabling must obey the same lock order.
	SupplierForUpdate(context.Context, string) (FormalConfigSupplier, error)
	// HandlingAssigneeForSupplier 判断此人是否是本供应商「办理中」节点的分派办理人。
	// 技术条线的办理人要在原型里自己登记接口配置（Base URL / API Key），
	// 只认归属采购人会让技术办理人无权办理自己名下的接入任务。
	HandlingAssigneeForSupplier(context.Context, string, string) (bool, error)
	NextID(context.Context) (string, error)
	ConfigForUpdate(context.Context, string, string) (*FormalConfig, error)
	CreateConfig(context.Context, *FormalConfig) error
	UpdateConfig(context.Context, *FormalConfig, uint64) error
	HasResourceReferences(context.Context, string) (bool, error)
	AppendConfigOperation(context.Context, FormalConfigOperation) error
}
