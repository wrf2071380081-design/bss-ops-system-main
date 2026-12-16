package api

import (
	"encoding/json"
	"time"

	"model_bss/internal/domain/supply"
)

const captureProtocol = "catalog-update-v1"

type captureEvidence struct {
	SHA256     string            `json:"sha256,omitempty"`
	ObservedAt string            `json:"observedAt,omitempty"`
	Value      string            `json:"value"`
	Scope      string            `json:"scope,omitempty"`
	SourceURL  string            `json:"sourceUrl,omitempty"`
	Quote      string            `json:"quote,omitempty"`
	Currency   string            `json:"currency,omitempty"`
	Dimensions map[string]string `json:"dimensions,omitempty"`
	SourceType string            `json:"sourceType,omitempty"`
}

type captureEditor struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type captureField struct {
	ID                   string           `json:"id"`
	Path                 string           `json:"path"`
	Label                string           `json:"label"`
	Group                string           `json:"group"`
	Kind                 string           `json:"kind"`
	Current              *captureEvidence `json:"current,omitempty"`
	Candidate            captureEvidence  `json:"candidate"`
	CanAdopt             bool             `json:"canAdopt"`
	RequiresConfirmation bool             `json:"requiresConfirmation,omitempty"`
	WarningConfirmed     bool             `json:"warningConfirmed,omitempty"`
	Reason               string           `json:"reason,omitempty"`
	Status               string           `json:"status"`
	Reviewer             string           `json:"reviewer,omitempty"`
	Note                 string           `json:"note,omitempty"`
	ReviewedAt           *time.Time       `json:"reviewedAt,omitempty"`
	Correction           string           `json:"correction,omitempty"`
	Editor               *captureEditor   `json:"editor,omitempty"`
	Raw                  json.RawMessage  `json:"raw,omitempty"`
}

type captureObservedModel struct {
	FetchedAt string           `json:"fetchedAt,omitempty"`
	NativeID  string           `json:"nativeId"`
	ModelName string           `json:"modelName"`
	Data      supply.ModelData `json:"data"`
	Fields    []captureField   `json:"fields"`
}

type captureProfile struct {
	ReviewHash           string                `json:"reviewHash,omitempty"`
	ReviewOf             string                `json:"reviewOf,omitempty"`
	BssID                string                `json:"bssId,omitempty"`
	DisplayName          string                `json:"displayName,omitempty"`
	Revision             uint64                `json:"revision,omitempty"`
	Fields               []captureField        `json:"fields"`
	ContextFields        []captureField        `json:"contextFields"`
	Observation          *captureObservedModel `json:"observation,omitempty"`
	LegacyRevision       json.RawMessage       `json:"legacyRevision,omitempty"`
	LegacySyncedID       json.RawMessage       `json:"legacySyncedID,omitempty"`
	LegacySyncedRevision json.RawMessage       `json:"legacySyncedRevision,omitempty"`
	LegacyBatchIDs       []string              `json:"legacyBatchIDs,omitempty"`
}

type captureVendor struct {
	onboarding *captureVendorSource
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Companies  []string `json:"companies,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
}

type captureScope struct {
	Kind        string   `json:"kind"`
	ModelID     string   `json:"modelId,omitempty"`
	Vendors     []string `json:"vendors,omitempty"`
	VendorName  string   `json:"vendorName,omitempty"`
	OfficialURL string   `json:"officialUrl,omitempty"`
	CatalogURL  string   `json:"catalogUrl,omitempty"`
	PricingURL  string   `json:"pricingUrl,omitempty"`
}

type captureVendorSource struct {
	Name         string          `json:"name"`
	OfficialURL  string          `json:"officialUrl"`
	CatalogURL   string          `json:"catalogUrl,omitempty"`
	PricingURL   string          `json:"pricingUrl,omitempty"`
	Sources      []captureSource `json:"sources,omitempty"`
	PriceRegion  string          `json:"priceRegion,omitempty"`
	ExcludedURLs []string        `json:"excludedUrls,omitempty"`
}

type captureSource struct {
	URL      string   `json:"url"`
	Kind     string   `json:"kind"`
	Verified bool     `json:"verified"`
	Tools    []string `json:"tools,omitempty"`
}

type captureTrialEntry struct {
	captureSource
	IdentityEvidence bool `json:"identityEvidence,omitempty"`
}

type captureSourceProfile struct {
	Sources     []captureTrialEntry `json:"sources"`
	PriceRegion string              `json:"priceRegion"`
}

type captureStart struct {
	Kind        string       `json:"kind"`
	Action      string       `json:"action"`
	Protocol    string       `json:"protocol"`
	RequestID   string       `json:"requestId"`
	Scope       captureScope `json:"scope"`
	PlanID      string       `json:"planId,omitempty"`
	ScheduledAt *time.Time   `json:"scheduledAt,omitempty"`
}

type captureGapHint struct {
	OfficialID    string   `json:"officialId"`
	ModelType     string   `json:"modelType,omitempty"`
	MissingFields []string `json:"missingFields"`
}

type captureJob struct {
	inventory        map[string]string
	SupportsProgress bool                 `json:"supportsProgress,omitempty"`
	GapHints         []captureGapHint     `json:"gapHints,omitempty"`
	BatchID          string               `json:"batchId"`
	Vendor           string               `json:"vendor"`
	Scope            captureScope         `json:"scope"`
	ModelIDs         []string             `json:"modelIds"`
	TargetModel      *captureTargetModel  `json:"targetModel,omitempty"`
	TargetModels     []captureTargetModel `json:"targetModels,omitempty"`
	Attempt          string               `json:"attempt"`
	PreviousModelIDs []string             `json:"previousModelIds,omitempty"`
	FormalModelIDs   *[]string            `json:"formalModelIds,omitempty"`
	VendorSource     *captureVendorSource `json:"vendorSource,omitempty"`
}

type captureTargetModel struct {
	Name       string                `json:"name"`
	Company    string                `json:"company"`
	OfficialID string                `json:"officialId"`
	NativeIDs  []string              `json:"nativeIds,omitempty"`
	ModelType  string                `json:"modelType,omitempty"`
	Sources    []captureTargetSource `json:"sources,omitempty"`
}

type captureTargetSource struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

type captureDelivery struct {
	BatchID  string                 `json:"batchId"`
	Vendor   string                 `json:"vendor"`
	Attempt  string                 `json:"attempt"`
	Status   string                 `json:"status"`
	Summary  string                 `json:"summary"`
	Snapshot json.RawMessage        `json:"snapshot,omitempty"`
	Models   []captureObservedModel `json:"models"`
}

type captureResult struct {
	IdentitySyncVersion string `json:"identitySyncVersion,omitempty"`
	ID                  string `json:"id"`
	OK                  bool   `json:"ok"`
	Message             string `json:"message"`
	SyncVersion         string `json:"syncVersion,omitempty"`
	ModelID             string `json:"modelId,omitempty"`
	Revision            string `json:"revision,omitempty"`
	TaskID              string `json:"taskId,omitempty"`
	AwaitingType        bool   `json:"awaitingType,omitempty"`
}

type catalogFieldEdit struct {
	FieldID string `json:"fieldId"`
	Value   string `json:"value"`
}

type catalogQueueItem struct {
	ID       string             `json:"id"`
	Version  string             `json:"version"`
	FieldIDs []string           `json:"fieldIds"`
	Edits    []catalogFieldEdit `json:"edits,omitempty"`
}

type catalogQueueSync struct {
	RequestID string `json:"requestId"`
	ID        string `json:"id"`
	Version   string `json:"version"`
}

type captureSyncInput struct {
	catalogQueueSync
	IdentityOnly bool `json:"identityOnly,omitempty"`
}

type captureDecisionItem struct {
	catalogQueueItem
	AcknowledgedFieldIDs []string `json:"acknowledgedFieldIds,omitempty"`
}

type captureDecisionInput struct {
	RequestID string                `json:"requestId"`
	Decision  string                `json:"decision"`
	Reason    string                `json:"reason"`
	Items     []captureDecisionItem `json:"items"`
}

type captureCandidateRow struct {
	ID, BatchID, Vendor, NativeID, Name, Source, Status, SyncStatus, SyncMessage string
	PriceOnly                                                                    bool
	Version                                                                      int64
	CreatedAt                                                                    time.Time
	Reviewer                                                                     string
	ReviewedAt                                                                   *time.Time
	Profile                                                                      captureProfile
}
