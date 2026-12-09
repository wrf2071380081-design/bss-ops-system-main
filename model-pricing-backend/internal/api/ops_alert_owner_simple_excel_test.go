package api

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
)

func TestOpsOwnerSimplePlatformNamesPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	tx := database.Begin()
	defer tx.Rollback()
	var owner string
	if err := tx.Raw("SELECT name FROM internal_staff WHERE status='ACTIVE' GROUP BY name HAVING count(*)=1 ORDER BY name LIMIT 1").Scan(&owner).Error; err != nil || owner == "" {
		t.Fatal("unique active employee required", err)
	}
	store := &OpsAlertStore{DB: tx}
	seed := func(platform string) {
		t.Helper()
		input := opsChannelTestWindow()
		input.PlatformID, input.PlatformName, input.EventID = platform, "六列平台显示名称", platform
		if err := input.normalize(); err != nil {
			t.Fatal(err)
		}
		context, _ := gin.CreateTestContext(nil)
		context.Request = httptest.NewRequest("POST", "/", nil)
		if _, err := store.ingest(context, input); err != nil {
			t.Fatal(err)
		}
	}
	seed("simple-platform-one")
	username := "中文用户"
	row := opsBindingImportRow{Simple: true, Platform: "六列平台显示名称", Username: &username, Owner: owner}
	preview, err := opsValidateBindingRows(tx, []opsBindingImportRow{row})
	if err != nil || preview.Errors != 0 || preview.Rows[0].Platform != "simple-platform-one" {
		t.Fatal("unique display name must resolve to stable ID", preview, err)
	}
	seed("simple-platform-two")
	preview, err = opsValidateBindingRows(tx, []opsBindingImportRow{row})
	if err != nil || preview.Errors != 1 {
		t.Fatal("ambiguous platform display name must fail", preview, err)
	}
	row.Platform = "simple-platform-one"
	preview, err = opsValidateBindingRows(tx, []opsBindingImportRow{row})
	if err != nil || preview.Errors != 0 {
		t.Fatal("stable platform IDs must remain usable", preview, err)
	}
}

func TestOpsOwnerSimpleIncrementalPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	tx := database.Begin()
	defer tx.Rollback()
	var staff []struct {
		ID   int64
		Name string
	}
	if err := tx.Raw("SELECT id,name FROM internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 2").Scan(&staff).Error; err != nil || len(staff) != 2 {
		t.Fatal("two active employees required", err)
	}
	for index := range staff {
		staff[index].Name = fmt.Sprintf("六列测试运营%d", index)
		if err := tx.Exec("UPDATE internal_staff SET name=? WHERE id=?", staff[index].Name, staff[index].ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	username := "中文AbC"
	row := opsBindingImportRow{Simple: true, Platform: "simple-platform", Username: &username, Owner: staff[0].Name, Name: "独立客户", CustomerTag: "重点", Remark: "备注"}
	validate := func(rows ...opsBindingImportRow) opsBindingPreview {
		t.Helper()
		preview, err := opsValidateBindingRows(tx, rows)
		if err != nil || preview.Errors != 0 {
			t.Fatal(preview, err)
		}
		return preview
	}
	preview := validate(row, row)
	if preview.Creates != 1 || preview.Unchanged != 1 || preview.Rows[0].Staff != fmt.Sprint(staff[0].ID) {
		t.Fatal("exact names resolve and duplicate rows do not fail", preview)
	}
	first, err := opsPersistBindingRecord(tx, preview.Rows[0], staff[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	preview = validate(row)
	if preview.Unchanged != 1 {
		t.Fatal("identical reimport must be unchanged", preview)
	}
	again, err := opsPersistBindingRecord(tx, preview.Rows[0], staff[0].ID)
	if err != nil || again != first {
		t.Fatal("same triple must be idempotent", again, err)
	}
	row.Owner, row.Name, row.CustomerTag, row.Remark = staff[1].Name, "", "", ""
	preview = validate(row)
	if preview.Creates != 1 {
		t.Fatal("another employee must create a second mapping", preview)
	}
	if _, err := opsPersistBindingRecord(tx, preview.Rows[0], staff[0].ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := tx.Raw("SELECT count(*) FROM ops_owner_binding WHERE platform_id='simple-platform' AND external_user_id='username:中文AbC'").Scan(&count).Error; err != nil || count != 2 {
		t.Fatal("adding mapping must retain others", count, err)
	}
	row.Owner, row.Name = staff[0].Name, "修改后的自由客户"
	preview = validate(row)
	if preview.Updates != 1 {
		t.Fatal("raw customer metadata is independent of customer profile", preview)
	}
	if _, err := opsPersistBindingRecord(tx, preview.Rows[0], staff[0].ID); err != nil {
		t.Fatal(err)
	}
	preview = validate(row)
	if preview.Unchanged != 1 {
		t.Fatal("metadata update must roundtrip", preview)
	}
	caseUsername := "中文abc"
	caseRow := row
	caseRow.UID, caseRow.Username = "", &caseUsername
	if validate(caseRow).Creates != 1 {
		t.Fatal("ASCII username case must remain distinct")
	}
	customers, err := opsCustomerOptions(tx)
	if err != nil || len(customers) == 0 {
		t.Fatal("customer fixture required", err)
	}
	if err := tx.Exec("UPDATE ops_owner_binding SET customer_profile_id=? WHERE id=?", customers[0].ID, first).Error; err != nil {
		t.Fatal(err)
	}
	row.Remark = "保留旧客户关联"
	preview = validate(row)
	if _, err := opsPersistBindingRecord(tx, preview.Rows[0], staff[0].ID); err != nil {
		t.Fatal(err)
	}
	var customer string
	if err := tx.Raw("SELECT customer_profile_id::text FROM ops_owner_binding WHERE id=?", first).Scan(&customer).Error; err != nil || customer != customers[0].ID {
		t.Fatal("simple metadata updates must preserve legacy FK", customer, err)
	}
	edit := preview.Rows[0]
	edit.ID, edit.Staff = fmt.Sprint(first), fmt.Sprint(staff[1].ID)
	if _, err := opsPersistBindingRecord(tx, edit, staff[0].ID); err == nil {
		t.Fatal("editing into another employee's existing triple must conflict")
	}
	edit.Staff, edit.Platform, edit.UID = fmt.Sprint(staff[0].ID), "edited-platform", "username:修改用户名"
	edit.Revision = 999
	if _, err := opsPersistBindingRecord(tx, edit, staff[0].ID); err == nil {
		t.Fatal("explicit stale revision must conflict")
	}
	edit.Revision = 0
	if id, err := opsPersistBindingRecord(tx, edit, staff[0].ID); err != nil || id != first {
		t.Fatal("ID edit with no revision must allow changing identity", id, err)
	}
	legacyRow := opsBindingImportRow{Platform: "legacy-platform", UID: "中文AbC", Staff: fmt.Sprint(staff[0].ID)}
	legacyID, err := opsPersistBindingRecord(tx, legacyRow, staff[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	legacyRow.Revision = 1
	if id, err := opsPersistBindingRecord(tx, legacyRow, staff[0].ID); err != nil || id != legacyID {
		t.Fatal("legacy explicit revision writes must succeed even without metadata changes", id, err)
	}
	var revision int
	if err := tx.Raw("SELECT revision FROM ops_owner_binding WHERE id=?", legacyID).Scan(&revision).Error; err != nil || revision != 2 {
		t.Fatal("legacy writes must increment revision", revision, err)
	}
	if _, err := opsPersistBindingRecord(tx, legacyRow, staff[0].ID); err == nil {
		t.Fatal("legacy stale revisions must fail after an identical update")
	}
	for _, owner := range []string{"", "不存在的运营"} {
		invalid := row
		invalid.Owner = owner
		preview, err := opsValidateBindingRows(tx, []opsBindingImportRow{invalid})
		if err != nil || preview.Errors != 1 {
			t.Fatal("missing employee must fail", preview, err)
		}
	}
	if err := tx.Exec("UPDATE internal_staff SET name=? WHERE id=?", staff[0].Name, staff[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	preview, err = opsValidateBindingRows(tx, []opsBindingImportRow{row})
	if err != nil || preview.Errors != 1 {
		t.Fatal("ambiguous active employee name must fail, even after preview", preview, err)
	}
}

func TestOpsOwnerSimpleWorkbookExportPostgres(t *testing.T) {
	database := opsOwnerTestDatabase(t)
	username := "中文AbC"
	row := opsBindingImportRow{UID: "username:中文AbC", Username: &username, Platform: "platform", Owner: "张三", Name: "自由客户", CustomerTag: "标签", Remark: "备注"}
	book, err := opsBindingWorkbook(database, []opsBindingImportRow{row})
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	values, err := book.GetRows(opsBindingSheet)
	if err != nil || len(values) != 2 || !reflect.DeepEqual(values[0], []string{"客户名称", "告警受影响用户名", "归属平台", "负责运营", "客户标签", "备注"}) || !reflect.DeepEqual(values[1], []string{"自由客户", "中文AbC", "platform", "张三", "标签", "备注"}) {
		t.Fatal(values, err)
	}
	for _, sheet := range []string{"填写说明", "运营员工参考", "平台参考"} {
		values, err := book.GetRows(sheet)
		if err != nil || len(values) == 0 {
			t.Fatal("useful references required", sheet, err)
		}
	}
	row.UID, row.Username = "中文AbC", nil
	legacy, err := opsBindingWorkbook(database, []opsBindingImportRow{row})
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	buffer, err := legacy.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := opsParseBindingWorkbook(buffer.Bytes())
	if err != nil || len(parsed) != 1 || parsed[0].UID != "中文AbC" || parsed[0].Username != nil || parsed[0].Simple {
		t.Fatal("legacy export must preserve UID identity", parsed, err)
	}
}

func opsSimpleWorkbookBytes(t *testing.T, headers []string, rows ...[]string) []byte {
	t.Helper()
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetSheetName("Sheet1", opsBindingSheet); err != nil {
		t.Fatal(err)
	}
	for index, values := range append([][]string{headers}, rows...) {
		for column, value := range values {
			cell, _ := excelize.CoordinatesToCellName(column+1, index+1)
			if err := book.SetCellStr(opsBindingSheet, cell, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestOpsOwnerSimpleWorkbookParsing(t *testing.T) {
	headers := []string{"客户名称", "告警受影响用户名", "归属平台", "负责运营", "客户标签", "备注"}
	data := opsSimpleWorkbookBytes(t, headers, []string{"自由客户", "中文用户AbC", "平台甲", "张三", "重要", "原始备注"})
	rows, err := opsParseBindingWorkbook(data)
	if err != nil || len(rows) != 1 {
		t.Fatal("six-column workbook must parse", rows, err)
	}
	if rows[0].Username == nil || *rows[0].Username != "中文用户AbC" || rows[0].UID != "username:中文用户AbC" || rows[0].Owner != "张三" || rows[0].Name != "自由客户" {
		t.Fatal("exact username, owner name and raw customer name must survive", rows)
	}
	for _, invalid := range [][]string{
		{"客户名称", "用户名", "归属平台", "负责运营", "客户标签", "备注"},
		{"客户名称", "告警受影响用户名", "归属平台", "负责运营", "客户标签", "备注", "员工ID"},
	} {
		if _, err := opsParseBindingWorkbook(opsSimpleWorkbookBytes(t, invalid, []string{"", "甲", "平台", "张三"})); err == nil {
			t.Fatal("unexpected headers must not be accepted", invalid)
		}
	}
}

func TestOpsOwnerSimpleLegacyUIDDistinction(t *testing.T) {
	headers := []string{"平台标识", "平台UID", "运营员工ID", "运营姓名（核对）", "BSS客户ID（可选）", "客户名称（核对）", "版本号", "平台用户名"}
	for _, columns := range []int{7, 8} {
		rows, err := opsParseBindingWorkbook(opsSimpleWorkbookBytes(t, headers[:columns], []string{"platform", "中文AbC", "1", "", "", "", "0"}))
		if err != nil || len(rows) != 1 || rows[0].UID != "中文AbC" || rows[0].Username != nil {
			t.Fatal("legacy UID must not become a username", rows, err)
		}
	}
}

func TestOpsOwnerSimpleHeaders(t *testing.T) {
	if !reflect.DeepEqual(opsBindingHeaders, []string{"客户名称", "告警受影响用户名", "归属平台", "负责运营", "客户标签", "备注"}) {
		t.Fatal("new template must expose only the six business columns", opsBindingHeaders)
	}
}
