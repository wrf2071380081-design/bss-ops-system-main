package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/api/middleware"
)

func TestModelCaptureAssistanceUsesOnlyPersistedFieldEvidence(t *testing.T) {
	field := captureField{Path: "price_items.output", Label: "输出费用", Kind: "changed", Status: "pending",
		Correction: "private draft", Candidate: captureEvidence{
			Value: "USD 4", Scope: "peak", Dimensions: map[string]string{"period": "PEAK"},
			SourceURL: "https://example.org/price?token=secret", Quote: "Peak rates apply to output only.",
		}}
	input, links, ok := captureAssistanceInput(field)
	if !ok || links["candidate"] != "https://example.org/price" || strings.Contains(captureJSON(input), "private draft") {
		t.Fatalf("incorrect evidence selection: %+v %v", input, links)
	}
	field.Path = "api_access.api_key"
	field.Kind = "conflict"
	if _, _, ok := captureAssistanceInput(field); ok {
		t.Fatal("API configuration must stay in BSS")
	}
	field.Path = "price_items.output"
	field.Candidate.Quote = ""
	if _, _, ok := captureAssistanceInput(field); ok {
		t.Fatal("an excerpt is required")
	}
}

func TestModelCaptureAssistanceOffersRegionalPriceReview(t *testing.T) {
	field := captureField{Path: "price_items.audio", Kind: "added", Status: "pending", Candidate: captureEvidence{
		SourceURL: "https://example.org/pricing", Quote: "华北2（北京）音频计费", Dimensions: map[string]string{"region": "华北2（北京）"},
	}}
	if _, _, ok := captureAssistanceInput(field); !ok {
		t.Fatal("a regional price with an official excerpt should offer assistance")
	}
	field.Candidate.Dimensions = nil
	if _, _, ok := captureAssistanceInput(field); ok {
		t.Fatal("an ordinary added price without special conditions should remain a normal comparison")
	}
}

func TestModelCaptureAssistancePostgres(t *testing.T) {
	const fixture = "model_bss_a_capture_assist"
	if os.Getenv("MODEL_CAPTURE_ASSIST_TEST_DB") != fixture || os.Getenv("PGDATABASE") != fixture {
		t.Skip("isolated capture assistance database required")
	}
	db, err := sql.Open("pgx", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	var actual string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual); err != nil || actual != fixture {
		t.Fatalf("incorrect fixture database %q: %v", actual, err)
	}
	batch, candidate := uuid.NewString(), uuid.NewString()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO model_catalog.capture_batches(id,actor,source,scope) VALUES($1,1,'manual','{}')`, []any{batch}},
		{`INSERT INTO model_catalog.capture_jobs(batch_id,vendor,status) VALUES($1,'example','SUCCEEDED')`, []any{batch}},
		{`INSERT INTO model_catalog.capture_candidates(id,batch_id,vendor,native_id,model_name,status,profile)
			VALUES($1,$2,'example','native','Example','pending',$3)`, []any{candidate, batch, captureJSON(captureProfile{
			Fields: []captureField{{ID: "price", Path: "price_items.output", Label: "输出计费", Kind: "conflict", Status: "pending",
				Candidate: captureEvidence{Value: "USD 4", SourceURL: "https://example.org/rates", Quote: "Peak rates apply."}}},
		})}},
	} {
		if _, err := db.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(captureAssistNote{Condition: "核实时段", Questions: []string{},
			References: []captureAssistReference{{ID: "candidate", Quote: "Peak rates"}}})
	}))
	defer server.Close()

	t.Setenv("MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED", "true")
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", server.URL)
	t.Setenv("MODEL_BSS_AGENT_CATALOG_TOKEN", "local fixture service token only")
	router := gin.New()
	group := router.Group("/api/internal", func(c *gin.Context) {
		operator := &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: 1}
		if c.GetHeader("Test-Role") == "supplier" {
			operator.PortalType = "SUPPLIER"
		}
		c.Set("auth.operator", operator)
		c.Next()
	})
	registerCaptureEmployee(group, NewCatalogBusinessStore(db), nil)
	call := func(method, path, version, role string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/internal/model-capture/"+path, strings.NewReader(captureJSON(map[string]string{
			"id": candidate, "version": version, "fieldId": "price",
		})))
		req.Header.Set("Test-Role", role)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("unexpected status %d: %s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	call(http.MethodPost, "assist", "1", "supplier", http.StatusForbidden)
	call(http.MethodPost, "assist", "2", "", http.StatusConflict)
	for range 2 {
		if body := call(http.MethodPost, "assist", "1", "", http.StatusOK); !strings.Contains(body, "核实时段") {
			t.Fatalf("no verified explanation: %s", body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one model request, got %d", calls.Load())
	}
	body := call(http.MethodGet, "queue?id="+candidate, "", "", http.StatusOK)
	if !strings.Contains(body, "核实时段") || !strings.Contains(body, `"status":"pending"`) ||
		!strings.Contains(body, `"version":"1"`) {
		t.Fatalf("saved note not shown or mutated the review: %s", body)
	}
	if _, err := db.ExecContext(ctx, `UPDATE model_catalog.capture_candidates SET version=2 WHERE id=$1`, candidate); err != nil {
		t.Fatal(err)
	}
	body = call(http.MethodGet, "queue?id="+candidate, "", "", http.StatusOK)
	if strings.Contains(body, "核实时段") {
		t.Fatal("prior version note attached to refreshed version")
	}
	var retained int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM model_catalog.capture_assistance WHERE candidate_id=$1`, candidate).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("prior explanation must remain in BSS: count %d, %v", retained, err)
	}
}

func TestModelCaptureAssistanceRejectsInventedQuotes(t *testing.T) {
	const token = "local fixture for service authentication"
	t.Setenv("MODEL_BSS_MODEL_CAPTURE_ASSIST_ENABLED", "true")
	for _, quote := range []string{"peak rates", "invented"} {
		t.Run(quote, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/internal/bss/model-capture/assist" || req.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected upstream route or credential")
				}
				_ = json.NewEncoder(w).Encode(captureAssistNote{Condition: "核对时段", Questions: []string{"节假日是否适用？"},
					References: []captureAssistReference{{ID: "candidate", Quote: quote, SourceURL: "https://invalid.example/"}}})
			}))
			defer server.Close()
			a := configuredCaptureAssistant(server.URL, token)
			input := captureAssistInput{Field: "输出费用", Kind: "conflict", Evidence: []captureAssistEvidence{
				{ID: "candidate", Quote: "The peak rates exclude holidays."},
			}}
			out, err := a.analyze(context.Background(), input, map[string]string{"candidate": "https://example.org/rates"}, "one-field")
			if quote == "invented" {
				if err == nil {
					t.Fatal("invented quote accepted")
				}
			} else if err != nil || out.FieldID != "one-field" || out.References[0].SourceURL != "https://example.org/rates" {
				t.Fatalf("expected verified quote and source: %+v %v", out, err)
			}
		})
	}
}
