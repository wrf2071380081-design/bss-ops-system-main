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
	ID         string           `json:"id"`
	Path       string           `json:"path"`
	Label      string           `json:"label"`
	Group      string           `json:"group"`
	Kind       string           `json:"kind"`
	Current    *captureEvidence `json:"current,omitempty"`
	Candidate  captureEvidence  `json:"candidate"`
	CanAdopt   bool             `json:"canAdopt"`
	Reason     string           `json:"reason,omitempty"`
	Status     string           `json:"status"`
	Reviewer   string           `json:"reviewer,omitempty"`
	Note       string           `json:"note,omitempty"`
	ReviewedAt *time.Time       `json:"reviewedAt,omitempty"`
	Correction string           `json:"correction,omitempty"`
	Editor     *captureEditor   `json:"editor,omitempty"`
	Raw        json.RawMessage  `json:"raw,omitempty"`
}

type captureObservedModel struct {
	FetchedAt string           `json:"fetchedAt,omitempty"`
	NativeID  string           `json:"nativeId"`
	ModelName string           `json:"modelName"`
	Data      supply.ModelData `json:"data"`
	Fields    []captureField   `json:"fields"`
}

type captureProfile struct {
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
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Companies  []string `json:"companies,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
}

type captureScope struct {
	Kind    string   `json:"kind"`
	ModelID string   `json:"modelId,omitempty"`
	Vendors []string `json:"vendors,omitempty"`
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

type captureJob struct {
	BatchID  string       `json:"batchId"`
	Vendor   string       `json:"vendor"`
	Scope    captureScope `json:"scope"`
	ModelIDs []string     `json:"modelIds"`
	Attempt  string       `json:"attempt"`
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
	ID          string `json:"id"`
	OK          bool   `json:"ok"`
	Message     string `json:"message"`
	SyncVersion string `json:"syncVersion,omitempty"`
	ModelID     string `json:"modelId,omitempty"`
	Revision    string `json:"revision,omitempty"`
	TaskID      string `json:"taskId,omitempty"`
}

type captureCandidateRow struct {
	ID, BatchID, Vendor, NativeID, Name, Source, Status, SyncStatus, SyncMessage string
	Version                                                                      int64
	CreatedAt                                                                    time.Time
	Reviewer                                                                     string
	ReviewedAt                                                                   *time.Time
	Profile                                                                      captureProfile
}
