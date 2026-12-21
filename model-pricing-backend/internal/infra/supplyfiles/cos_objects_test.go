package supplyfiles

import (
	"context"
	"errors"
	"hash/crc64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/tencentyun/cos-go-sdk-v5"
)

func TestCOSPutNewDoesNotChangeOrdinaryPut(t *testing.T) {
	const reportKey = "supplier-performance-reports/test/3/7/report"
	var existing []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPut {
			t.Errorf("unexpected HTTP method %s", r.Method)
		}
		switch r.URL.Path {
		case "/" + reportKey:
			if r.Header.Get("x-cos-forbid-overwrite") != "true" {
				t.Error("report upload did not request write-once behavior")
			}
			if existing != nil {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, "<Error><Code>ObjectAlreadyExists</Code></Error>")
				return
			}
			existing = body
		case "/licenses/existing":
			if r.Header.Get("x-cos-forbid-overwrite") != "" {
				t.Error("ordinary put unexpectedly changed semantics")
			}
		default:
			t.Errorf("unexpected object key %s", r.URL.Path)
		}
		w.Header().Set("x-cos-hash-crc64ecma", strconv.FormatUint(crc64.Checksum(body, crc64.MakeTable(crc64.ECMA)), 10))
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	store := &COSObjectStore{client: cos.NewClient(&cos.BaseURL{BucketURL: endpoint}, server.Client())}
	ctx := context.Background()
	if err := store.PutNew(ctx, reportKey, []byte("original"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if err := store.PutNew(ctx, reportKey, []byte("replacement"), "application/octet-stream"); !errors.Is(err, ErrCOSObjectExists) {
		t.Fatalf("expected a write-once conflict, got %v", err)
	}
	if err := store.Put(ctx, "licenses/existing", []byte("ordinary"), "application/pdf"); err != nil {
		t.Fatal(err)
	}
}
