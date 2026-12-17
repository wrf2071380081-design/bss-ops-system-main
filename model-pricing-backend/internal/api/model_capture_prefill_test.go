package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/perm"
)

func TestCapturePrefillResolve(t *testing.T) {
	source := &captureVendorSource{Name: "Studio", OfficialURL: "https://studio.example"}
	vendors := []captureVendor{{ID: "trial-1", Label: "Studio", Companies: []string{"制作室"}, onboarding: source}}
	targets := []captureTarget{{id: "1", company: "Studio", name: "Model", officialID: "stable"}, {id: "2", company: "Other", name: "Model", officialID: "v2"}}
	req := prefillRequest{prefillInput: prefillInput{Name: "Model"}}
	if id := req.resolve(vendors, targets); id != "" || len(req.Choices) != 2 {
		t.Fatalf("same-name choices lost: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{OfficialID: "glm-5.4"}}
	duplicate := []captureTarget{{company: "Studio", name: "GLM-5.4", officialID: "glm-5.4"}, {company: "Other", name: "glm-5.4", officialID: "glm-5.4"}}
	if id := req.resolve(vendors, duplicate); id != "" || len(req.Choices) != 2 || req.Choices[0].Name != "GLM-5.4" || req.Choices[1].Name != "" {
		t.Fatalf("ID-only choices lost the title or offered a placeholder: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{Name: "Model", Company: "制作室"}}
	if id := req.resolve(vendors, targets); id != "1" || req.OfficialID != "" || req.OfficialIDHint != "stable" || req.VendorSource != source {
		t.Fatalf("vendor hints: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{Company: " 制作室 ", Name: " ", OfficialID: " stable "}}
	if req.normalize() != nil || req.resolve(vendors, targets) != "1" || req.Name != "" || req.OfficialID != "stable" ||
		req.OfficialIDHint != "" || req.VendorSource != source {
		t.Fatalf("ID-only lookup should not infer a name: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{OfficialID: "unknown"}}
	if req.normalize() != nil || req.resolve(vendors, targets) != "" || len(req.Vendors) != 1 || req.Name != "" {
		t.Fatalf("ID-only discovery failed: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{Name: "Model", Company: "制作室", OfficialID: "release-v3"}}
	if id := req.resolve(vendors, targets); id != "" || req.OfficialID != "release-v3" || req.VendorSource != source {
		t.Fatalf("unsaved version overridden: %+v", req)
	}
	req = prefillRequest{prefillInput: prefillInput{Name: "  unknown  "}}
	if req.normalize() != nil || req.Name != "unknown" || req.resolve(vendors, targets) != "" || len(req.Vendors) != 1 {
		t.Fatalf("name-only discovery failed: %+v", req)
	}
	for _, bad := range []string{" ", strings.Repeat("字", 257), "model\n2"} {
		if (&prefillInput{Name: bad}).normalize() == nil || (&prefillInput{Company: "Studio", Name: " ", OfficialID: bad}).normalize() == nil {
			t.Fatalf("invalid input accepted")
		}
	}
}

func TestCapturePrefillDoesNotRelaxManualCreation(t *testing.T) {
	writer := &supplyHTTPWriter{}
	router := supplyHTTPRouter(supplyHTTPStaff(), writer, newSupplyHTTPIdemStore())
	for _, key := range []string{"company", "name", "official_id", "model_type"} {
		fields := map[string]string{"company": "Studio", "name": "One", "official_id": "one", "model_type": "TEXT", "reason": "补全后手动保存"}
		fields[key] = " "
		rec := supplyHTTPCall(router, "POST", "/api/internal/standard-models/manual-completion", captureJSON(fields), "missing-"+key, "trace-"+key)
		if rec.Code != 400 || writer.manualCalls != 0 {
			t.Fatalf("manual creation accepted blank %s: %d %s", key, rec.Code, rec.Body.String())
		}
	}
}

func TestCapturePrefillOfficialURLHint(t *testing.T) {
	const hint = "https://docs.studio.example/models/one"
	source := &captureVendorSource{Name: "Studio", OfficialURL: "https://studio.example"}
	req := prefillRequest{prefillInput: prefillInput{Name: "One", Company: "Studio", OfficialURL: " " + hint + " "}}
	if err := req.normalize(); err != nil {
		t.Fatal(err)
	}
	req.resolve([]captureVendor{{ID: "trial-1", Label: "Studio", Companies: []string{"Studio"}, onboarding: source}}, nil)
	if req.OfficialURL != hint || req.VendorSource != source || source.OfficialURL != "https://studio.example" || len(req.Sources) != 0 {
		t.Fatalf("hint changed registered sources: %+v", req)
	}
	for _, raw := range []string{
		"", "invalid", "http://docs.example", "https://user:secret@docs.example",
		"https://docs.example:8443", hint + "?key=abc", hint + "#token=secret",
		"https://127.0.0.1", "https://127.1", "https://[::1]", "https://docs.internal", "https://localhost",
		hint + "\nother", hint + "\\foo", hint + strings.Repeat("x", 1024),
	} {
		in := prefillInput{Name: "One", OfficialURL: raw}
		if in.normalize() != nil || captureJSON(in) != `{"name":"One"}` {
			t.Fatalf("bad hint should be omitted without blocking prefill: %q", raw)
		}
	}
	if (&prefillInput{Name: "One", ModelType: "FILE"}).normalize() == nil {
		t.Fatal("file model type accepted")
	}
}

func TestCapturePrefillDifferences(t *testing.T) {
	prev := supply.ModelData{Company: "Studio", Name: "Custom", OfficialID: "one",
		Capacity:   []supply.OfficialFact{{Key: "context_length", Value: "1M"}},
		APIAccess:  []supply.OfficialFact{{Key: "api_key", Value: "hidden"}},
		PriceItems: []supply.PriceItem{{Label: "Input", TaskType: "TEXT_INPUT", Currency: "CNY", UnitCode: "TOKEN", UnitQuantity: "1000", Amount: "1.500"}}}
	next := prev
	next.Name = "Official"
	next.Capacity = []supply.OfficialFact{{Key: "context_window", Value: "1000000"}, {Key: "max_output", Value: "42"}}
	next.APIAccess = []supply.OfficialFact{{Key: "api_key", Value: "sensitive"}}
	price := prev.PriceItems[0]
	price.Amount = "2"
	next.PriceItems = []supply.PriceItem{price}
	got := prefillDifferences(prev, next)
	if len(got) != 2 || got[0].Before != "1.500 CNY / 1000 TOKEN" || got[0].After != "2 CNY / 1000 TOKEN" || got[1].Label != "max_output" {
		t.Fatalf("differences: %+v", got)
	}
}

func TestCapturePrefillAgentTransport(t *testing.T) {
	taskID := uuid.NewString()
	const hint = "https://docs.studio.example/models/one"
	token := strings.Repeat("t", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/bss/model-capture/prefill" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("bad prefill transport")
		}
		var input prefillRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if input.ActorID != "7" {
			w.WriteHeader(404)
			return
		}
		out := prefillReply{TaskID: taskID, Status: "QUEUED"}
		if input.TaskID != "" {
			out.Status = "SUCCEEDED"
			out.Model = &supply.ModelData{Company: "Original Studio", OfficialID: "new", Name: "Test"}
		} else if input.Name != "Test" || input.OfficialURL != hint || len(input.Sources) != 0 {
			t.Error("missing name or separate hint")
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	agent := configuredCaptureAgent(server.URL, token, "/internal/bss/model-capture/prefill")
	ctx := context.Background()
	out, err := agent.prefill(ctx, prefillRequest{ActorID: "7", prefillInput: prefillInput{Name: "Test", OfficialURL: hint}})
	if err != nil || out.Status != "QUEUED" || out.TaskID != taskID {
		t.Fatal(err, out)
	}
	out, err = agent.prefill(ctx, prefillRequest{ActorID: "7", TaskID: taskID})
	if err != nil || out.Model == nil || out.Model.OfficialID != "new" {
		t.Fatal(err, out)
	}
	if _, err = agent.prefill(ctx, prefillRequest{ActorID: "8", TaskID: taskID}); !errors.Is(err, errCaptureNotFound) {
		t.Fatal(err)
	}
	if _, err = agent.prefill(ctx, prefillRequest{ActorID: "7", TaskID: uuid.NewString()}); !errors.Is(err, errCaptureUnavailable) {
		t.Fatal(err)
	}
}

func TestCapturePrefillReplyIdentity(t *testing.T) {
	taskID := uuid.NewString()
	for _, tc := range []struct {
		status, company, id string
		valid               bool
	}{
		{"SUCCEEDED", "Studio", "one", true},
		{"SUCCEEDED", " ", "one", false},
		{"SUCCEEDED", "Studio", " ", false},
		{"AMBIGUOUS", "Studio", "one", true},
		{"AMBIGUOUS", "Studio", " ", false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reply := prefillReply{TaskID: taskID, Status: tc.status,
				Model: &supply.ModelData{Company: tc.company, OfficialID: tc.id}}
			if tc.status == "AMBIGUOUS" {
				reply.Choices = []prefillInput{{Company: tc.company, OfficialID: tc.id}, {Company: tc.company, OfficialID: "glm-5.4", Name: "GLM-5.4"}}
			}
			json.NewEncoder(w).Encode(reply)
		}))
		agent := configuredCaptureAgent(server.URL, strings.Repeat("t", 32), "/internal/bss/model-capture/prefill")
		out, err := agent.prefill(context.Background(), prefillRequest{ActorID: "7", TaskID: taskID})
		server.Close()
		if !tc.valid {
			if !errors.Is(err, errCaptureUnavailable) {
				t.Fatalf("accepted incomplete identity: %+v", tc)
			}
			continue
		}
		if err != nil || out.Status != tc.status {
			t.Fatal(err, out)
		}
		if out.Status == "SUCCEEDED" && (out.Model == nil || out.Model.Name != "" || out.Model.OfficialID != tc.id) {
			t.Fatalf("missing official name must remain blank: %+v", out)
		}
		if out.Status == "AMBIGUOUS" && (out.Model != nil || len(out.Choices) != 2 || out.Choices[0].Name != "" ||
			out.Choices[0].OfficialID != tc.id || out.Choices[1].Name != "GLM-5.4") {
			t.Fatalf("ambiguous reply exposed a draft or fallback name: %+v", out)
		}
	}
}

func TestCapturePrefillRunningDraftIsActorScoped(t *testing.T) {
	taskID := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in prefillRequest
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.TaskID != taskID || in.OfficialURL != "" {
			t.Error("invalid poll request")
		}
		if in.ActorID != "7" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(gin.H{
			"taskId": taskID, "status": "RUNNING", "revision": 2, "message": "正在核对价格",
			"issues": []string{"未取得价格"}, "model": gin.H{"name": "One", "input_modalities": []string{"TEXT", "FILE"}},
		})
	}))
	defer server.Close()

	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", server.URL)
	t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", strings.Repeat("t", 32))
	r := gin.New()
	var actor int64 = 7
	group := r.Group("/api/internal", func(c *gin.Context) {
		perms := []string{perm.M1Edit}
		if actor == 9 {
			perms = nil
		}
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: actor, Perms: perms})
		c.Set("auth.perms", perms)
	})
	// No database access is needed for a draft, even when it lacks an official ID.
	registerCaptureEmployee(group, NewCatalogBusinessStore(&sql.DB{}), nil)
	poll := func(status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/internal/model-capture/prefill/"+taskID+"?actorId=7", nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("poll: %d %s", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var body struct{ Data prefillResult }
	raw := poll(200)
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	got := body.Data
	if got.Status != "RUNNING" || got.Revision == nil || *got.Revision != 2 || got.Message != "正在核对价格" ||
		!slices.Equal(got.Issues, []string{"未取得价格"}) || got.Model == nil || got.Model.Name != "One" ||
		!slices.Equal(got.Model.InputModalities, []string{"TEXT", "FILE"}) || got.ExistingModelID != "" {
		t.Fatalf("lost running draft: %s", raw)
	}
	actor = 8
	poll(404)
	actor = 9
	poll(403)
}

func TestCapturePriceScopeAndSummary(t *testing.T) {
	current := &supply.StandardModel{}
	var fields []captureField
	for idx, delta := range []struct{ old, now string }{{"1", "2"}, {"3", "1"}, {"", "0.1"}, {"3.96000000", "3.96"}, {"5", ""}} {
		key := string(rune('a' + idx))
		item := supply.PriceItem{ItemKey: key, TaskType: "TEXT_INPUT", Label: key, Currency: "CNY", UnitCode: "TOKEN", UnitQuantity: "1000000", Amount: delta.old}
		if delta.old != "" {
			current.Data.PriceItems = append(current.Data.PriceItems, item)
		}
		if delta.now != "" {
			item.Amount = delta.now
			fields = append(fields, captureTestField("price_items."+key, item))
		}
	}
	fields = append(fields, captureTestField("name", "Display"), captureTestField("model_type", "TEXT"))
	o := captureObservedModel{NativeID: "test", ModelName: "Original", Fields: fields}
	p := captureProfile{BssID: "1", Observation: &o}
	p.Fields, p.ContextFields = compareModelCapture(o, current, "")
	captureKeepPrices(&p)
	if len(p.Fields) != 3 || len(p.ContextFields) != 2 {
		t.Fatal(p)
	}
	var data map[string]json.RawMessage
	raw := capturePriceSnapshot(json.RawMessage(`{"progress":{"count":3}}`), captureVendor{ID: "demo"}, []captureProfile{p}, []captureTarget{{id: "1", company: "demo"}, {id: "2", company: "demo", officialID: "missing"}}, "SUCCEEDED")
	if json.Unmarshal(raw, &data) != nil || data["progress"] == nil {
		t.Fatalf("snapshot: %s", raw)
	}
	var result capturePriceReport
	if result.addVendor("SUCCEEDED", data["priceReport"]) != nil || result.Models != 2 || result.Unpriced != 1 || result.Increased != 1 || result.Decreased != 1 || result.Added != 1 || result.Unchanged != 1 || len(result.Items) != 2 {
		t.Fatalf("summary: %+v", result)
	}
	p = captureProfile{Fields: []captureField{captureTestField("name", "new"), captureTestField("model_type", "TEXT")}}
	captureKeepPrices(&p)
	if len(p.Fields) != 0 {
		t.Fatal("unpriced model generated a pending task")
	}
}

func testCaptureInteractive(t *testing.T, store captureStore, registry []captureVendor) {
	ctx := context.Background()

	taskID := uuid.NewString()
	token := strings.Repeat("t", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input prefillRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if input.ActorID != "7" {
			w.WriteHeader(404)
			return
		}
		out := prefillReply{TaskID: taskID, Status: "RUNNING"}
		if input.TaskID == "" {
			const storedID = "org/Model+Preview-0813"
			byName := input.Name == "Platform Preview 0813" && input.OfficialID == "" && input.OfficialIDHint == storedID
			byID := input.OfficialID == storedID && input.OfficialIDHint == "" && input.Name == ""
			if (!byName && !byID) || input.Vendor != "newstudio" || !slices.Equal(input.NativeIDs, []string{"vendor/sub/model:v2"}) ||
				input.OfficialURL != "https://docs.example/preview" || len(input.Sources) != 1 || input.Sources[0].URL != "https://docs.example/models" {
				t.Errorf("missing hints %+v", input)
			}
		} else {
			out.Status = "SUCCEEDED"
			out.Model = &supply.ModelData{Company: "Original Studio", OfficialID: "vendor/sub/model:v2"}
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	t.Setenv("MODEL_BSS_AGENT_WEB_ORIGIN", server.URL)
	t.Setenv("MODEL_BSS_AGENT_EXECUTION_TOKEN", token)
	r := gin.New()
	var actor int64 = 7
	g := r.Group("/api/internal", func(c *gin.Context) {
		perms := []string{perm.M1Edit}
		if actor == 9 {
			perms = nil
		}
		c.Set("auth.operator", &middleware.Operator{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: actor, OperatorID: actor, Perms: perms})
		c.Set("auth.perms", perms)
		c.Next()
	})
	registerCaptureEmployee(g, NewCatalogBusinessStore(store.db), nil)
	call := func(url, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/internal/model-capture/"+url, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s returned %d %s", url, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	count := func() int {
		var n int
		if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM model_catalog.capture_candidates").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	initial := count()
	call("prefill", `{"name":"Platform Preview 0813","actorId":"8"}`, 400)
	call("prefill", `{"company":"Original Studio","name":"  ","officialId":" "}`, 400)
	call("prefill", `{"name":"Platform Preview 0813","officialIdHint":"forged"}`, 400)
	call("prefill", `{"name":"Platform Preview 0813","officialUrl":"https://docs.example/preview"}`, 200)
	call("prefill", `{"officialId":" org/Model+Preview-0813 ","officialUrl":"https://docs.example/preview"}`, 200)
	if !strings.Contains(call("prefill/"+taskID, "", 200), `"existingModelId":"10"`) {
		t.Fatal("formal record not linked")
	}
	if count() != initial {
		t.Fatal("prefill created a shared review")
	}
	actor = 8
	call("prefill/"+taskID, "", 404)
	actor = 9
	call("prefill/"+taskID, "", 403)
	actor = 7
	batch := uuid.NewString()
	cmd := captureStart{RequestID: batch, Kind: "start", Protocol: captureProtocol, Action: "standard-model-update", Scope: captureScope{Kind: "prices"}}
	session := &auth.Snapshot{PortalType: "INTERNAL", OperatorType: "STAFF", StaffID: actor}
	registerCaptureWorker(r, NewCatalogBusinessStore(store.db), nil, catalogTestSessions{session}, token)
	start := func(employee string, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/agent/model-capture/start", strings.NewReader(captureJSON(cmd)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-BSS-Employee-Token", employee)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || (status == 200 && !strings.Contains(w.Body.String(), batch)) {
			t.Fatalf("DSH price start returned %d %s", w.Code, w.Body.String())
		}
	}
	start("", 400)
	start("employee", 403)
	session.Perms = []string{perm.M1Edit}
	start("employee", 200)
	// An authenticated retry with the same id must resolve to the original batch.
	call("tasks", captureJSON(cmd), 200)
	if !strings.Contains(call("prices/"+batch, "", 200), `"status":"running"`) {
		t.Fatal("price progress missing")
	}
	var failedAttempt string
	for i := 0; i < 10; i++ {
		job, err := store.claimWithVendorSources(ctx, registry, true)
		if err != nil {
			t.Fatal(err)
		}
		if job == nil {
			break
		}
		if job.BatchID != batch {
			continue
		}
		if job.Scope.Kind != "prices" || len(job.ModelIDs) != 0 {
			t.Fatal("price job narrowed to existing models")
		}
		delivery := captureDelivery{BatchID: batch, Vendor: job.Vendor, Attempt: job.Attempt, Status: "SUCCEEDED"}
		if job.Vendor == "beta" && failedAttempt == "" {
			failedAttempt = job.Attempt
			delivery.Status = "FAILED"
		} else if job.Vendor == "beta" {
			if job.Attempt == failedAttempt || !strings.Contains(call("prices/"+batch, "", 200), `"status":"running"`) {
				t.Fatal("price retry must use a new attempt and keep the original report open")
			}
			price := supply.PriceItem{TaskType: "TEXT_INPUT", Label: "input", Currency: "CNY", Amount: "2", UnitCode: "TOKEN", UnitQuantity: "1000000", ItemKey: "input"}
			delivery.Models = []captureObservedModel{{NativeID: "new", ModelName: "New", Fields: []captureField{captureTestField("company", "Beta"), captureTestField("name", "New"), captureTestField("official_id", "new"), captureTestField("model_type", "TEXT"), captureTestField("price_items.input", price)}}}
		}
		if err := store.deliver(ctx, delivery); err != nil {
			t.Fatal(err)
		}
	}
	got := call("prices/"+batch, "", 200)
	if !strings.Contains(got, `"added":1`) || !strings.Contains(got, `"status":"completed"`) {
		t.Fatal(got)
	}
	var pending int
	if err := store.db.QueryRowContext(ctx, `SELECT jsonb_array_length(profile->'fields') FROM model_catalog.capture_candidates WHERE batch_id=$1 AND status='pending'`, batch).Scan(&pending); err != nil || pending != 4 {
		t.Fatal(pending, err)
	}
	actor = 8
	call("prices/"+batch, "", 404)
}
