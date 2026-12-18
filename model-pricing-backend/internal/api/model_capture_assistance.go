package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

type captureAssistEvidence struct {
	ID    string `json:"id"`
	Value string `json:"value"`
	Scope string `json:"scope,omitempty"`
	Quote string `json:"quote,omitempty"`
}

type captureAssistInput struct {
	Field    string                  `json:"field"`
	Kind     string                  `json:"kind"`
	Reason   string                  `json:"reason,omitempty"`
	NativeID string                  `json:"nativeId,omitempty"`
	Evidence []captureAssistEvidence `json:"evidence"`
}

type captureAssistReference struct {
	ID        string `json:"id"`
	Quote     string `json:"quote"`
	SourceURL string `json:"sourceUrl"`
}

type captureAssistNote struct {
	FieldID    string                   `json:"fieldId"`
	Condition  string                   `json:"condition"`
	Questions  []string                 `json:"questions"`
	References []captureAssistReference `json:"references"`
}

type captureAssistant struct {
	endpoint string
	token    string
	client   *http.Client
}

func configuredCaptureAssistant(origin, token string) *captureAssistant {
	if !captureFlag("MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED") {
		return nil
	}
	return configuredCaptureAgent(origin, token, "/internal/bss/model-capture/assist")
}

func configuredCaptureAgent(origin, token, path string) *captureAssistant {
	if len(token) < 32 {
		return nil
	}
	target, err := url.Parse(origin)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Host == "" || target.User != nil || (target.Path != "/" && target.Path != "") ||
		target.RawQuery != "" || target.Fragment != "" {
		return nil
	}
	target.Path = path
	var transport http.RoundTripper
	// The original test listener moved to 443. Never rewrite other hosts or ports.
	if target.Scheme == "https" && target.Host == captureTestHost+":8443" {
		target.Host = captureTestHost
	}
	if target.Scheme == "https" && (target.Host == captureTestHost || target.Host == captureTestHost+":443") {
		transport = sharedCaptureTransport()
	}
	return &captureAssistant{endpoint: target.String(), token: token, client: &http.Client{
		Transport: transport,
		Timeout:   24 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func assistSnippet(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func assistSource(rawURL string) string {
	link, err := url.Parse(rawURL)
	if err != nil || link.Scheme != "https" || link.Hostname() == "" || link.User != nil {
		return ""
	}
	link.RawQuery, link.ForceQuery = "", false
	return link.String()
}

func captureAssistanceInput(field captureField) (captureAssistInput, map[string]string, bool) {
	group, _, _ := strings.Cut(field.Path, ".")
	identity := captureIdentityField(field.Path)
	// Only pass fields that contain model facts. API configuration, employee
	// corrections and the full candidate or formal record stay in BSS.
	price := group == "price_items" || strings.HasPrefix(field.Path, "agent.price.")
	allowed := identity || price || group == "abilities" || group == "capacity" || group == "lifecycle"
	dimensions := field.Candidate.Dimensions
	complexPrice := price && (field.Kind == "added" || field.Kind == "changed") &&
		(len(dimensions) > 1 || dimensions["region"] != "" || dimensions["period"] != "" || dimensions["context_tier"] != "" || dimensions["cache_type"] != "")
	uncertain := field.Kind == "conflict" || ((identity || price) &&
		(field.Kind == "evidence" || field.Kind == "incompatible")) || complexPrice
	if !allowed || !uncertain || (field.Status != "pending" && field.Status != "reference") {
		return captureAssistInput{}, nil, false
	}
	input := captureAssistInput{Field: assistSnippet(field.Label, 150), Kind: field.Kind, Reason: assistSnippet(field.Reason, 240)}
	links := map[string]string{}
	for _, item := range []struct {
		id string
		e  *captureEvidence
	}{{"current", field.Current}, {"candidate", &field.Candidate}} {
		if item.e == nil {
			continue
		}
		link := assistSource(item.e.SourceURL)
		quote := ""
		if link != "" {
			quote = assistSnippet(item.e.Quote, 2000)
		}
		if quote != "" {
			links[item.id] = link
		}
		input.Evidence = append(input.Evidence, captureAssistEvidence{
			ID: item.id, Value: assistSnippet(item.e.Value, 400), Scope: assistSnippet(item.e.Scope, 700), Quote: quote,
		})
	}
	return input, links, len(links) > 0
}

func (a *captureAssistant) analyze(ctx context.Context, input captureAssistInput, links map[string]string, fieldID string) (captureAssistNote, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, strings.NewReader(captureJSON(input)))
	if err != nil {
		return captureAssistNote{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := a.client.Do(req)
	if err != nil {
		return captureAssistNote{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, (16<<10)+1))
	if res.StatusCode != http.StatusOK || err != nil || len(raw) > 16<<10 {
		return captureAssistNote{}, errCaptureUnavailable
	}
	var note captureAssistNote
	if json.Unmarshal(raw, &note) != nil || strings.TrimSpace(note.Condition) == "" ||
		len([]rune(note.Condition)) > 400 || len(note.Questions) > 4 || len(note.References) == 0 || len(note.References) > 4 {
		return captureAssistNote{}, errCaptureUnavailable
	}
	note.FieldID = fieldID
	if note.Questions == nil {
		note.Questions = []string{}
	}
	for _, q := range note.Questions {
		if strings.TrimSpace(q) == "" || len([]rune(q)) > 220 {
			return captureAssistNote{}, errCaptureUnavailable
		}
	}
	for i, ref := range note.References {
		link := links[ref.ID]
		verified := false
		for _, item := range input.Evidence {
			verified = verified || (item.ID == ref.ID && strings.Contains(item.Quote, ref.Quote))
		}
		if link == "" || strings.TrimSpace(ref.Quote) == "" || len([]rune(ref.Quote)) > 250 || !verified {
			return captureAssistNote{}, errCaptureUnavailable
		}
		note.References[i].SourceURL = link
	}
	return note, nil
}

func (s captureStore) checkAssistanceBaseline(ctx context.Context, row captureCandidateRow) error {
	if row.Profile.BssID == "" {
		return nil
	}
	if s.deps == nil || s.deps.Reader == nil {
		return errCaptureUnavailable
	}
	current, err := s.deps.Reader.Get(ctx, row.Profile.BssID)
	if errors.Is(err, supply.ErrNotFound) || (err == nil && (current == nil || current.Revision != row.Profile.Revision)) {
		return errCaptureStale
	}
	return err
}

func (s captureStore) assistance(ctx context.Context, row captureCandidateRow) ([]captureAssistNote, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT note FROM model_catalog.capture_assistance
		WHERE candidate_id=$1 AND candidate_version=$2 AND baseline_revision=$3`, row.ID, row.Version, row.Profile.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notes := []captureAssistNote{}
	for rows.Next() {
		var raw []byte
		var note captureAssistNote
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &note); err != nil {
			return nil, err
		}
		notes = append(notes, note)
	}
	return notes, rows.Err()
}

func (s captureStore) httpAssist(a *captureAssistant) gin.HandlerFunc {
	return func(c *gin.Context) {
		if a == nil {
			captureError(c, errCaptureUnavailable, false)
			return
		}
		var input struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			FieldID string `json:"fieldId"`
		}
		if captureDecode(c, &input, 4<<10) != nil || !captureUUID(input.ID) || !catalogQueueKey(input.FieldID) {
			captureError(c, errCaptureInvalid, false)
			return
		}
		ctx := c.Request.Context()
		row, err := s.candidate(ctx, s.db, input.ID, false)
		if err != nil || strconv.FormatInt(row.Version, 10) != input.Version {
			if err == nil {
				err = errCaptureStale
			}
			captureError(c, err, false)
			return
		}
		if err := s.checkAssistanceBaseline(ctx, row); err != nil {
			captureError(c, err, false)
			return
		}
		for _, fields := range [][]captureField{row.Profile.Fields, row.Profile.ContextFields} {
			for _, field := range fields {
				if field.ID == input.FieldID {
					s.assistField(c, a, row, field)
					return
				}
			}
		}
		captureError(c, errCaptureNotFound, false)
	}
}

func (s captureStore) assistField(c *gin.Context, a *captureAssistant, row captureCandidateRow, field captureField) {
	input, links, eligible := captureAssistanceInput(field)
	if !eligible {
		captureError(c, errCaptureInvalid, false)
		return
	}
	input.NativeID = assistSnippet(row.NativeID, 250)
	ctx := c.Request.Context()
	notes, err := s.assistance(ctx, row)
	if err != nil {
		captureError(c, err, false)
		return
	}
	for _, note := range notes {
		if note.FieldID == field.ID {
			response.Success(c, note)
			return
		}
	}
	note, err := a.analyze(ctx, input, links, field.ID)
	if err != nil {
		response.Error(c, apperr.New(56003, "DSH 辅助核对暂不可用，可继续手动审核", http.StatusServiceUnavailable))
		return
	}
	if err := s.checkAssistanceBaseline(ctx, row); err != nil {
		captureError(c, err, false)
		return
	}
	staffID := middleware.OperatorFrom(c).StaffID
	note, err = captureTransaction(ctx, s.db, func(tx *sql.Tx) (captureAssistNote, error) {
		fresh, err := s.candidate(ctx, tx, row.ID, true)
		if err != nil {
			return captureAssistNote{}, err
		}
		if fresh.Version != row.Version || fresh.Profile.Revision != row.Profile.Revision {
			return captureAssistNote{}, errCaptureStale
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_catalog.capture_assistance
			(candidate_id,candidate_version,baseline_revision,field_id,requested_by,note)
			VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,
			row.ID, row.Version, row.Profile.Revision, field.ID, staffID, captureJSON(note)); err != nil {
			return captureAssistNote{}, err
		}
		var raw []byte
		err = tx.QueryRowContext(ctx, `SELECT note FROM model_catalog.capture_assistance
			WHERE candidate_id=$1 AND candidate_version=$2 AND baseline_revision=$3 AND field_id=$4`,
			row.ID, row.Version, row.Profile.Revision, field.ID).Scan(&raw)
		if err != nil {
			return captureAssistNote{}, err
		}
		var saved captureAssistNote
		err = json.Unmarshal(raw, &saved)
		return saved, err
	})
	if err != nil {
		captureError(c, err, false)
		return
	}
	response.Success(c, note)
}
