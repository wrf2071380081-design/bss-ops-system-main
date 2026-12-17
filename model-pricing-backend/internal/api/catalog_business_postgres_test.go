package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
	"os"
	"strings"
	"testing"
)

func TestCatalogBusinessPostgres(t *testing.T) {
	dsn := os.Getenv("CATALOG_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated catalog DB required")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var name string
	if err = db.QueryRow("SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, "_catalog_test") {
		t.Fatal("refusing non-test database")
	}
	ddl, err := os.ReadFile("../../migrations/000079_catalog_business.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	ddl, err = os.ReadFile("../../migrations/000080_catalog_plan_removal.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	store := NewCatalogBusinessStore(db)
	// Once fixtures exist, PostgreSQL itself must reject any hidden migration,
	// expired-job repair or lazy baseline write from the history read path.
	db.SetMaxOpenConns(1)
	const first = "7b37facf-6099-44c3-b9a5-0dec773bcd01"
	const platform = "7b37facf-6099-44c3-b9a5-0dec773bcd02"
	const stale = "7b37facf-6099-44c3-b9a5-0dec773bcd03"
	if _, err = db.Exec(`
 INSERT INTO model_catalog.runs(id,vendor,trigger,scope,owner_staff_id,origin_key,started_at,finished_at,status,result) VALUES
 ('` + first + `','deepseek','MANUAL','manual',3,'manual:3:first','2025-01-01','2025-01-02','SUCCEEDED','{"models":[{"id":"deepseek-chat","status":"NEW"}]}'),
 ('` + platform + `','deepseek','SCHEDULED','platform',0,'daily:shared','2025-02-01','2025-02-02','SUCCEEDED','{"models":[]}'),
 ('` + stale + `','deepseek','MANUAL','manual',4,'manual:4:late','2025-03-01',NULL,'RUNNING',NULL);
 INSERT INTO model_catalog.review_drafts(run_id,model_id,staff_id,overrides) VALUES ('` + first + `','deepseek-chat',3,'{"name":"saved"}');
 INSERT INTO model_catalog.requests(vendor,request_key,run_id) VALUES ('deepseek','manual:3:first','` + first + `');
 INSERT INTO model_catalog.plans(id,scope,account_id,staff_id,title,created_by,updated_by) VALUES ('7b37facf-6099-44c3-b9a5-0dec773bcd04','personal',5,3,'saved-plan',3,3);
 SET default_transaction_read_only = on;`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec("RESET default_transaction_read_only"); err != nil {
			t.Error(err)
			return
		}
		if _, err := db.Exec(`
   DELETE FROM model_catalog.review_drafts WHERE run_id='` + first + `';
   DELETE FROM model_catalog.requests WHERE run_id='` + first + `';
   DELETE FROM model_catalog.plans WHERE id='7b37facf-6099-44c3-b9a5-0dec773bcd04';
   DELETE FROM model_catalog.runs WHERE id IN ('` + first + `','` + platform + `','` + stale + `');`); err != nil {
			t.Error(err)
		}
	}()
	a, b := catalogActor{staff: 3}, catalogActor{staff: 4}
	read := func(op, id string, actor catalogActor) any {
		t.Helper()
		result, err := store.execute(ctx, catalogCommand{Operation: op, Vendor: "deepseek", RunID: id, Key: "first"}, actor)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return result
	}
	for _, op := range []string{"status", "baseline", "draft-list"} {
		if _, err = store.execute(ctx, catalogCommand{Operation: op, Vendor: "deepseek", RunID: first}, b); !errors.Is(err, errCatalogForbidden) {
			t.Fatalf("%s disclosed a private run: %v", op, err)
		}
	}
	if read("status", first, a).(gin.H)["canReview"] != false || read("status", stale, b).(gin.H)["latestAttempt"].(*catalogRun).Status != "RUNNING" {
		t.Fatal("history query offered edits or repaired a stale job")
	}
	if read("baseline", platform, a).(gin.H)["id"] != first || read("baseline", stale, b).(gin.H)["id"] != platform || read("baseline", platform, b) != nil {
		t.Fatal("incorrect personal or platform history fallback")
	}
	if read("request", "", a).(gin.H)["id"] != first || read("request", "", b).(gin.H)["id"] != nil {
		t.Fatal("historical request ownership changed")
	}
	if !strings.Contains(string(read("draft-list", first, a).(json.RawMessage)), "saved") ||
		!strings.Contains(string(read("plans-list", "", a).(json.RawMessage)), "saved-plan") ||
		strings.Contains(string(read("plans-list", "", b).(json.RawMessage)), "saved-plan") {
		t.Fatal("incorrect visibility of historical drafts or schedules")
	}
}
