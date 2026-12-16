package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/perm"
)

func testCaptureReviewDetails(t *testing.T, store captureStore) {
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("../../migrations/000102_model_commercial_basis.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(`INSERT INTO model_commercial_basis(standard_model_id,version_no,currency,items,basis_source,
		confirmed_by,confirmed_at,official_snapshot,superseded_at) VALUES
		(10,1,'CNY','[{}]','private',7,now(),'[]',now()),
		(10,2,'USD','[{"reason":"private"},{}]','private',7,now(),'[]',null)`)
	model := supplyHTTPModel()
	model.ID, model.Data.CheckedAt = "10", "2026-10-20"
	model.Data.Company, model.Data.OfficialID = "Original Studio", "org/Model+Preview-0813"
	store.deps = &SupplyDeps{Reader: supply.NewModelReader(supplyHTTPReadStore{model})}
	batch, id := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO model_catalog.capture_batches(id,actor,source,scope) VALUES($1,1,'manual','{"kind":"prices"}')`, batch)
	exec(`INSERT INTO model_catalog.capture_jobs(batch_id,vendor) VALUES($1,'newstudio')`, batch)
	profile := captureProfile{BssID: model.ID, Revision: model.Revision, Fields: []captureField{{Path: "price_items.input"}}}
	exec(`INSERT INTO model_catalog.capture_candidates(id,batch_id,vendor,native_id,model_name,status,profile)
		VALUES($1,$2,'newstudio',$3,'Preview','pending',$4)`, id, batch, model.Data.OfficialID, captureJSON(profile))
	detail := func(permissions ...string) gin.H {
		t.Helper()
		res := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(res)
		c.Set("auth.operator", &middleware.Operator{Perms: permissions})
		c.Request = httptest.NewRequest("GET", "/queue?id="+id, nil)
		store.httpQueue(c, false)
		var out struct{ Data struct{ Event gin.H } }
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || out.Data.Event == nil {
			t.Fatalf("queue detail: %s", res.Body)
		}
		return out.Data.Event
	}
	event := detail(perm.M1View)
	if event["priceOnly"] != true || captureJSON(event["internalInfo"]) != `{"checkedAt":"2026-10-20","pricingBasis":"第 2 版 · USD · 2 项","standardModelId":"10"}` {
		t.Fatalf("unexpected detail: %v", event)
	}
	if detail()["internalInfo"] != nil || captureJSON(detail(perm.M1Edit)["internalInfo"]) != `{"checkedAt":"2026-10-20","standardModelId":"10"}` {
		t.Fatal("internal data exceeded review permissions")
	}
	queue, err := store.queue(t.Context(), 1, 10, "all", "", batch, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if rows := queue["rows"].([]gin.H); len(rows) != 1 || rows[0]["priceOnly"] != true || rows[0]["internalInfo"] != nil {
		t.Fatalf("unexpected batch listing: %v", rows)
	}
	model.Revision++
	if event = detail(perm.M1View); event["baseline"] != "changed" || event["internalInfo"] != nil {
		t.Fatalf("stale model disclosed: %v", event)
	}
	model.Revision--
	exec(`UPDATE model_catalog.capture_batches SET scope='{"kind":"model","modelId":"20"}' WHERE id=$1`, batch)
	if event = detail(perm.M1View); event["internalInfo"] != nil || event["priceOnly"] == true {
		t.Fatalf("mismatched target disclosed: %v", event)
	}
	exec(`UPDATE model_catalog.capture_batches SET scope='{"kind":"vendors"}' WHERE id=$1`, batch)
	exec(`INSERT INTO model_catalog.capture_identities(vendor,native_id,standard_model_id) VALUES('newstudio',$1,20)`, model.Data.OfficialID)
	if detail(perm.M1View)["internalInfo"] != nil {
		t.Fatal("official ID match overrode a conflicting confirmed mapping")
	}
	exec(`UPDATE model_catalog.capture_candidates SET native_id='unknown' WHERE id=$1`, id)
	if detail(perm.M1View)["internalInfo"] != nil {
		t.Fatal("unconfirmed mapping disclosed")
	}
	exec(`UPDATE model_catalog.capture_candidates SET native_id='vendor/sub/model:v2' WHERE id=$1`, id)
	exec(`UPDATE model_commercial_basis SET superseded_at=now() WHERE standard_model_id=10`)
	if captureJSON(detail(perm.M1View)["internalInfo"]) != `{"checkedAt":"2026-10-20","standardModelId":"10"}` {
		t.Fatal("expected confirmed alias without superseded basis")
	}
}
