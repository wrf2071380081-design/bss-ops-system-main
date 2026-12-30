package testplatform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEmbedTicket(t *testing.T) {
	const job = "j_20261229_demo"
	const path = "/embed/jobs/" + job + "?ticket=short"
	for _, test := range []struct {
		name, link string
		expired    bool
	}{
		{"valid", path, false},
		{"expired", path, true},
		{"foreign", "//other.invalid" + path, false},
		{"wrong task", "/embed/jobs/j_other?ticket=short", false},
		{"duplicate", path + "&ticket=short", false},
		{"wrong ticket", path + "er", false},
		{"redirect", path, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			expires := time.Now().UTC().Add(time.Minute)
			if test.expired {
				expires = expires.Add(-time.Hour)
			}
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/api/v1/embed/tickets" || req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer local-test" {
					t.Error("unexpected request")
					writer.WriteHeader(400)
					return
				}
				var body map[string]string
				if json.NewDecoder(req.Body).Decode(&body) != nil || len(body) != 1 || body["job_id"] != job {
					t.Error("expected only job_id")
				}
				if test.name == "redirect" {
					http.Redirect(writer, req, "/redirected", http.StatusFound)
					return
				}
				json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{
					"ticket": "short", "embed_url": test.link, "expires_at": expires,
				}})
			}))
			defer server.Close()
			gateway, err := NewGateway(Config{BaseURL: server.URL + "/api/v1", Token: "local-test"})
			if err != nil {
				t.Fatal(err)
			}
			src, until, err := gateway.EmbedTicket(context.Background(), job)
			if test.name == "valid" {
				if err != nil || src != server.URL+path || !until.Equal(expires) {
					t.Fatal("missing or incorrect scoped ticket")
				}
			} else if err == nil || src != "" {
				t.Fatal("unsafe ticket accepted")
			}
		})
	}
}
