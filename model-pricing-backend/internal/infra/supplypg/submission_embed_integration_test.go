package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"model_bss/internal/domain/supply"
)

func TestSubmissionExternalJobID(t *testing.T) {
	db, err := sql.Open("pgx", integrationTestDSN(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TEMP TABLE submission(id bigint, supplier_id bigint, kind text, status text, submitted_at timestamptz);
CREATE TEMP TABLE submission_row_with_config(id bigint, submission_id bigint, supplier_id bigint,
    standard_model_id bigint, resource_id bigint, test_job_id bigint, stress_job_id bigint);
CREATE TEMP TABLE test_job(id bigint, resource_id bigint, category text, external_job_id text);
CREATE TEMP TABLE resource(id bigint, supplier_id bigint, standard_model_id bigint);
INSERT INTO submission VALUES (31,7,'MODEL_NEW','PENDING_APPROVAL',now()),(32,7,'MODEL_NEW','DRAFT',now());
INSERT INTO resource VALUES (11,7,5),(12,8,5),(13,7,6);
INSERT INTO test_job VALUES (21,11,'protocolprobe','j_probe'),(22,11,'stress','j_stress'),
    (23,12,'protocolprobe','j_other'),(24,13,'protocolprobe','j_other_model');
INSERT INTO submission_row_with_config VALUES (41,31,7,5,NULL,21,22),(42,32,7,5,NULL,21,NULL),
    (43,31,7,5,NULL,23,NULL),(44,31,7,5,NULL,24,NULL),(45,31,7,5,12,21,NULL),
    (46,31,7,5,NULL,22,NULL),(47,31,7,5,11,21,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewPerformanceReportService(db, "pg_temp", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ submission, row, job, want string }{
		{"31", "41", "21", "j_probe"}, {"31", "41", "22", "j_stress"}, {"31", "47", "21", "j_probe"},
		{"31", "41", "23", ""}, {"32", "41", "21", ""}, {"32", "42", "21", ""},
		{"31", "43", "23", ""}, {"31", "44", "24", ""}, {"31", "45", "21", ""}, {"31", "46", "22", ""},
	} {
		got, err := service.SubmissionExternalJobID(context.Background(), "7", test.submission, test.row, test.job)
		if got != test.want || (test.want == "" && !errors.Is(err, supply.ErrNotFound)) || (test.want != "" && err != nil) {
			t.Errorf("%+v got %q err %v", test, got, err)
		}
	}
}
