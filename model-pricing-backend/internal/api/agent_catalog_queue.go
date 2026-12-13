package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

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

type catalogQueueDecision struct {
	RequestID string             `json:"requestId"`
	Decision  string             `json:"decision"`
	Reason    string             `json:"reason"`
	Items     []catalogQueueItem `json:"items"`
}

type catalogQueueSync struct {
	RequestID string `json:"requestId"`
	ID        string `json:"id"`
	Version   string `json:"version"`
}

func catalogQueueKey(value string) bool {
	return value != "" && utf8.RuneCountInString(value) <= 512 && strings.TrimSpace(value) == value &&
		utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validCatalogQueueQuery(c *gin.Context) bool {
	q, err := supplyQuery(c, "id", "page", "size", "status", "source", "batchId")
	if err != nil {
		return false
	}
	if q.Has("id") {
		return len(q) == 1 && catalogQueueKey(q.Get("id"))
	}
	_, size, err := supplyPageParams(q)
	return err == nil && size <= 100 &&
		(!q.Has("status") || q.Get("status") == "pending" || q.Get("status") == "all") &&
		(!q.Has("source") || q.Get("source") == "manual" || q.Get("source") == "scheduled") &&
		(!q.Has("batchId") || catalogQueueKey(q.Get("batchId")))
}

func (d catalogQueueDecision) valid() bool {
	if len(d.RequestID) != 36 || uuid.Validate(d.RequestID) != nil || len(d.Items) == 0 || len(d.Items) > 50 ||
		utf8.RuneCountInString(d.Reason) > 500 {
		return false
	}
	switch d.Decision {
	case "approve", "reject", "recollect":
	default:
		return false
	}
	seen := make(map[string]bool)
	for _, item := range d.Items {
		if !catalogQueueKey(item.ID) || !catalogQueueKey(item.Version) || seen[item.ID] || len(item.FieldIDs) == 0 || len(item.FieldIDs) > 500 {
			return false
		}
		seen[item.ID] = true
		fields := make(map[string]bool)
		for _, field := range item.FieldIDs {
			if !catalogQueueKey(field) || fields[field] {
				return false
			}
			fields[field] = true
		}
		for _, edit := range item.Edits {
			if d.Decision != "approve" || !fields[edit.FieldID] || strings.TrimSpace(edit.Value) == "" ||
				utf8.RuneCountInString(edit.Value) > 500 || strings.IndexFunc(edit.Value, unicode.IsControl) >= 0 {
				return false
			}
			delete(fields, edit.FieldID)
		}
	}
	return true
}

// Edits refer only to selected field IDs. The Agent resolves their type and
// evidence, and official writes still require the separate sync permission.
func catalogQueueRequest(c *gin.Context, name string) (io.Reader, bool) {
	if name == "/queue" {
		return nil, validCatalogQueueQuery(c)
	}
	if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
		return nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
	if err != nil || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var data any
	switch name {
	case "/decisions":
		var d catalogQueueDecision
		if dec.Decode(&d) != nil || !d.valid() {
			return nil, false
		}
		data = d
	case "/sync":
		var s catalogQueueSync
		if dec.Decode(&s) != nil || len(s.RequestID) != 36 || uuid.Validate(s.RequestID) != nil ||
			!catalogQueueKey(s.ID) || !catalogQueueKey(s.Version) {
			return nil, false
		}
		data = s
	default:
		return nil, false
	}
	body, err := json.Marshal(data)
	return bytes.NewReader(body), err == nil
}
