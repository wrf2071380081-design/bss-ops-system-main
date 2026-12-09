package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

const opsBindingSheet = "用户运营归属"
const opsBindingMaxRows = 1000

var opsBindingHeaders = []string{"客户名称", "告警受影响用户名", "归属平台", "负责运营", "客户标签", "备注"}
var opsBindingLegacyHeaders = []string{"平台标识", "平台UID", "运营员工ID", "运营姓名（核对）", "BSS客户ID（可选）", "客户名称（核对）", "版本号", "平台用户名"}

type opsBindingImportRow struct {
	ID          string   `json:"id,omitempty"`
	Row         int      `json:"row_no"`
	Platform    string   `json:"platform_id"`
	UID         string   `json:"external_user_id"`
	Username    *string  `json:"username,omitempty" gorm:"-"`
	Staff       string   `json:"ops_staff_id"`
	Owner       string   `json:"owner_name"`
	Customer    *string  `json:"customer_profile_id"`
	Name        string   `json:"customer_name"`
	CustomerTag string   `json:"customer_tag"`
	Remark      string   `json:"remark"`
	Simple      bool     `json:"simple,omitempty"`
	Revision    int      `json:"expected_revision"`
	Action      string   `json:"action"`
	Errors      []string `json:"errors" gorm:"-"`
}

type opsBindingPreview struct {
	Rows      []opsBindingImportRow `json:"rows"`
	Total     int                   `json:"total"`
	Valid     int                   `json:"valid_count"`
	Errors    int                   `json:"error_count"`
	Creates   int                   `json:"create_count"`
	Updates   int                   `json:"update_count"`
	Unchanged int                   `json:"unchanged_count"`
	Applied   bool                  `json:"applied"`
}

func opsBindingWorkbook(database *gorm.DB, bindings []opsBindingImportRow) (*excelize.File, error) {
	book := excelize.NewFile()
	fail := func(err error) (*excelize.File, error) { _ = book.Close(); return nil, err }
	if err := book.SetSheetName("Sheet1", opsBindingSheet); err != nil {
		return fail(err)
	}
	sheets := []string{opsBindingSheet, "填写说明", "运营员工参考", "平台参考"}
	for _, sheet := range sheets[1:] {
		if _, err := book.NewSheet(sheet); err != nil {
			return fail(err)
		}
	}
	textStyle, err := book.NewStyle(&excelize.Style{NumFmt: 49, Font: &excelize.Font{Family: "Microsoft YaHei", Size: 11}})
	if err != nil {
		return fail(err)
	}
	headerStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Family: "Microsoft YaHei", Bold: true, Color: "FFFFFF"}, Fill: excelize.Fill{Type: "pattern", Color: []string{"3344AA"}, Pattern: 1}})
	if err != nil {
		return fail(err)
	}
	write := func(sheet string, row int, values []string) error {
		for index, value := range values {
			cell, err := excelize.CoordinatesToCellName(index+1, row)
			if err != nil {
				return err
			}
			if err := book.SetCellStr(sheet, cell, value); err != nil {
				return err
			}
		}
		return nil
	}
	legacy := false
	for _, row := range bindings {
		if row.UID != "" && opsBindingUsername(row.UID) == nil {
			legacy = true
		}
	}
	headers := opsBindingHeaders
	if legacy {
		headers = opsBindingLegacyHeaders
	}
	if err := write(opsBindingSheet, 1, headers); err != nil {
		return fail(err)
	}
	for index, row := range bindings {
		customer := ""
		if row.Customer != nil {
			customer = *row.Customer
		}
		uid, username := row.UID, ""
		if value := opsBindingUsername(uid); value != nil {
			uid, username = "", *value
		} else if uid == "" && row.Username != nil {
			username = *row.Username
		}
		values := []string{row.Name, username, row.Platform, row.Owner, row.CustomerTag, row.Remark}
		if legacy {
			values = []string{row.Platform, uid, row.Staff, row.Owner, customer, row.Name, strconv.Itoa(row.Revision), username}
		}
		if err := write(opsBindingSheet, index+2, values); err != nil {
			return fail(err)
		}
	}
	instructions := [][]string{
		{"说明", "填写要求"},
		{"必填项", "告警受影响用户名、归属平台、负责运营；客户名称、客户标签、备注为可选自由文本"},
		{"用户名", "填写告警中的准确中文或英文用户名，区分大小写；保持文本格式以保留前导零；禁止公式"},
		{"负责运营", "填写运营员工参考页中的在用员工准确姓名；重名无法导入，请联系管理员处理，不能随意选择"},
		{"归属平台", "填写平台参考页中的稳定标识，或唯一的平台名称；同名平台请使用稳定标识"},
		{"增量维护", "相同平台、用户名、运营为同一归属；重复导入不新增，元数据变化仅更新该归属；新增其他运营不覆盖已有归属，文件省略记录不会删除"},
		{"兼容旧格式", "含旧UID记录时导出旧7/8列表头格式；UID不是用户名，不会自动互认。旧格式修改需保留版本号；纯用户名导出及新模板使用六列，无需版本号"},
		{"导入", "仅支持.xlsx，每次最多1000条；先预览，校验全部通过后确认保存，不会部分导入"},
		{"分派", "用户名区分大小写，与旧UID分别匹配，不会自动互认；全部受影响用户对应同一在用运营才自动分派，不覆盖已有负责人"},
		{"示例（非数据）", "客户甲 / 中文用户AbC / platform-a / 张三 / 重点客户 / 跟进说明"},
	}
	for index, values := range instructions {
		if err := write("填写说明", index+1, values); err != nil {
			return fail(err)
		}
	}
	var staff []struct{ ID, Name string }
	if err := database.Raw("SELECT id::text AS id,name FROM internal_staff WHERE status='ACTIVE' ORDER BY name,id").Scan(&staff).Error; err != nil {
		return fail(err)
	}
	if err := write("运营员工参考", 1, []string{"负责运营"}); err != nil {
		return fail(err)
	}
	for index, row := range staff {
		if err := write("运营员工参考", index+2, []string{row.Name}); err != nil {
			return fail(err)
		}
	}
	platforms, err := opsBindingPlatforms(database)
	if err != nil {
		return fail(err)
	}
	if err := write("平台参考", 1, []string{"平台标识", "平台名称"}); err != nil {
		return fail(err)
	}
	for index, row := range platforms {
		if err := write("平台参考", index+2, []string{row.ID, row.Name}); err != nil {
			return fail(err)
		}
	}
	for _, sheet := range sheets {
		if err := book.SetColStyle(sheet, "A:H", textStyle); err != nil {
			return fail(err)
		}
		if err := book.SetCellStyle(sheet, "A1", "H1", headerStyle); err != nil {
			return fail(err)
		}
		if err := book.SetColWidth(sheet, "A", "H", 24); err != nil {
			return fail(err)
		}
	}
	if err := book.SetColWidth("填写说明", "B", "B", 110); err != nil {
		return fail(err)
	}
	return book, nil
}

func opsSendBindingWorkbook(c *gin.Context, book *excelize.File, filename string) {
	defer book.Close()
	buffer, err := book.WriteToBuffer()
	if err != nil {
		opsError(c, err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", buffer.Bytes())
}

func (store *OpsAlertStore) bindingTemplate(c *gin.Context) {
	book, err := opsBindingWorkbook(store.database(c), nil)
	if err != nil {
		opsError(c, err)
		return
	}
	opsSendBindingWorkbook(c, book, "ops-owner-binding-template.xlsx")
}

func (store *OpsAlertStore) bindingExport(c *gin.Context) {
	rows := []opsBindingImportRow{}
	from, args, err := opsBindingFilter(c)
	if err != nil {
		opsError(c, err)
		return
	}
	query := `SELECT b.platform_id AS platform,b.external_user_id AS uid,b.ops_staff_id::text AS staff,s.name AS owner,b.customer_profile_id::text AS customer,` + opsBindingCustomerNameSQL + ` AS name,b.customer_tag,b.remark,b.revision`
	if err := store.database(c).Raw(query+from+" ORDER BY b.platform_id,b.external_user_id,b.ops_staff_id", args...).Scan(&rows).Error; err != nil {
		opsError(c, err)
		return
	}
	book, err := opsBindingWorkbook(store.database(c), rows)
	if err != nil {
		opsError(c, err)
		return
	}
	opsSendBindingWorkbook(c, book, "ops-owner-bindings.xlsx")
}

func opsParseBindingWorkbook(data []byte) ([]opsBindingImportRow, error) {
	book, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 8 << 20})
	if err != nil {
		return nil, apperr.New(10001, "无法读取Excel，请使用下载的.xlsx模板", 400)
	}
	defer book.Close()
	iterator, err := book.Rows(opsBindingSheet)
	if err != nil {
		return nil, apperr.New(10001, "缺少用户运营归属工作表，请使用模板", 400)
	}
	defer iterator.Close()
	rows := []opsBindingImportRow{}
	rowNo := 0
	legacy := false
	simple := false
	columns := 8
	for iterator.Next() {
		rowNo++
		if rowNo > opsBindingMaxRows+1 {
			return nil, apperr.New(10001, "每次最多导入1000条，请分批导入", 400)
		}
		cells, err := iterator.Columns()
		if err != nil {
			return nil, err
		}
		values := make([]string, 8)
		copy(values, cells)
		for index := range values {
			values[index] = strings.TrimSpace(values[index])
		}
		if rowNo == 1 {
			simple = len(cells) == 6 && strings.Join(values[:6], "\t") == strings.Join(opsBindingHeaders, "\t")
			legacy = len(cells) == 7 && strings.Join(values[:7], "\t") == strings.Join(opsBindingLegacyHeaders[:7], "\t")
			if !simple && !legacy && (len(cells) != 8 || strings.Join(values, "\t") != strings.Join(opsBindingLegacyHeaders, "\t")) {
				return nil, apperr.New(10001, "Excel表头不匹配，请使用最新模板", 400)
			}
			if simple {
				columns = 6
			} else if legacy {
				columns = 7
			}
			continue
		}
		if strings.Join(values, "") == "" {
			continue
		}
		row := opsBindingImportRow{Row: rowNo, Platform: values[0], UID: values[1], Staff: values[2], Owner: values[3], Name: values[5], Errors: []string{}}
		if simple {
			row = opsBindingImportRow{Row: rowNo, Simple: true, Name: cells[0], Username: &values[1], Platform: values[2], Owner: values[3], CustomerTag: values[4], Remark: values[5], Errors: []string{}}
			row.UID = ""
			if len(cells) > 4 {
				row.CustomerTag = cells[4]
			}
			if len(cells) > 5 {
				row.Remark = cells[5]
			}
		} else if !legacy && values[7] != "" {
			row.Username = &values[7]
		}
		if row.UID != "" && row.Username != nil {
			row.Errors = append(row.Errors, "平台UID和平台用户名只填一项")
		}
		identity, identityErr := opsBindingIdentity(row.UID, row.Username)
		if identityErr != nil {
			row.Errors = append(row.Errors, "平台UID或平台用户名必填且不能包含控制字符")
		} else {
			row.UID = identity
			row.Username = opsBindingUsername(identity)
		}
		if !simple && values[4] != "" {
			row.Customer = &values[4]
		}
		if !simple && values[6] != "" {
			row.Revision, err = strconv.Atoi(values[6])
			if err != nil || row.Revision < 0 {
				row.Errors = append(row.Errors, "版本号必须是非负整数")
			}
		}
		for index := 0; index < columns; index++ {
			cell, _ := excelize.CoordinatesToCellName(index+1, rowNo)
			formula, err := book.GetCellFormula(opsBindingSheet, cell)
			if err != nil {
				return nil, err
			}
			if formula != "" {
				row.Errors = append(row.Errors, "不能使用公式，请填写文本值")
				break
			}
		}
		identityColumn := "B"
		if !simple && values[1] == "" && !legacy {
			identityColumn = "H"
		}
		uidType, err := book.GetCellType(opsBindingSheet, identityColumn+strconv.Itoa(rowNo))
		if err != nil {
			return nil, err
		}
		if uidType != excelize.CellTypeSharedString && uidType != excelize.CellTypeInlineString {
			row.Errors = append(row.Errors, "平台UID或用户名必须为文本格式，避免前导零或长数字丢失")
		}
		rows = append(rows, row)
	}
	if err := iterator.Error(); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, apperr.New(10001, "Excel没有可导入的归属记录", 400)
	}
	return rows, nil
}

func opsValidateBindingRows(database *gorm.DB, rows []opsBindingImportRow) (opsBindingPreview, error) {
	preview := opsBindingPreview{Rows: rows, Total: len(rows)}
	keys := map[string]int{}
	for index := range preview.Rows {
		row := &preview.Rows[index]
		row.Platform, row.UID, row.Staff = strings.TrimSpace(row.Platform), strings.TrimSpace(row.UID), strings.TrimSpace(row.Staff)
		row.Action = ""
		if row.Errors == nil {
			row.Errors = []string{}
		}
		if row.Simple {
			if err := opsValidateSimpleBindingRow(database, row); err != nil {
				return preview, err
			}
			key := row.Platform + "\x00" + row.UID + "\x00" + row.Staff
			if prior, exists := keys[key]; exists {
				previous := &preview.Rows[prior]
				if previous.Name == row.Name && previous.CustomerTag == row.CustomerTag && previous.Remark == row.Remark {
					row.Action = "UNCHANGED"
				} else {
					row.Errors = append(row.Errors, "文件内同一归属的客户信息不一致")
					previous.Errors = append(previous.Errors, "文件内同一归属的客户信息不一致")
				}
			} else {
				keys[key] = index
			}
			continue
		}
		identity, identityErr := opsBindingIdentity(row.UID, row.Username)
		if row.Platform == "" || identityErr != nil {
			row.Errors = append(row.Errors, "平台标识和平台UID或用户名必填且有效")
		} else {
			row.UID = identity
			row.Username = opsBindingUsername(identity)
		}
		key := row.Platform + "\x00" + row.UID
		if prior, exists := keys[key]; exists {
			row.Errors = append(row.Errors, "文件内平台＋UID重复")
			preview.Rows[prior].Errors = append(preview.Rows[prior].Errors, "文件内平台＋UID重复")
		} else {
			keys[key] = index
		}
		staff, err := opsNumber(row.Staff)
		if err != nil {
			row.Errors = append(row.Errors, "运营员工ID无效")
		} else {
			var value struct{ Name, Status string }
			if err := database.Raw("SELECT name,status FROM internal_staff WHERE id=?", staff).Scan(&value).Error; err != nil {
				return preview, err
			}
			if value.Status != "ACTIVE" {
				row.Errors = append(row.Errors, "运营员工不存在或已停用")
			} else if row.Owner != "" && row.Owner != value.Name {
				row.Errors = append(row.Errors, "运营姓名与员工ID不一致")
			} else {
				row.Owner = value.Name
			}
		}
		if row.Customer != nil && strings.TrimSpace(*row.Customer) != "" {
			customer, err := opsNumber(*row.Customer)
			var value struct{ Name string }
			if err == nil {
				err = database.Raw("SELECT ls.legal_name AS name FROM customer_profile cp JOIN legal_subject ls ON ls.id=cp.subject_id WHERE cp.id=?", customer).Scan(&value).Error
				if err != nil {
					return preview, err
				}
			}
			if err != nil || value.Name == "" {
				row.Errors = append(row.Errors, "BSS客户ID不存在")
			} else if row.Name == "" {
				row.Name = value.Name
			}
		} else {
			row.Customer = nil
		}
		var matches []struct {
			ID                        int64
			Staff                     string
			Customer                  string
			Revision                  int
			Name, CustomerTag, Remark string
		}
		query := "SELECT id,ops_staff_id::text AS staff,coalesce(customer_profile_id::text,'') AS customer,revision,customer_name AS name,customer_tag,remark FROM ops_owner_binding WHERE platform_id=? AND external_user_id=?"
		args := []any{row.Platform, row.UID}
		if row.Revision > 0 {
			query += " AND revision=?"
			args = append(args, row.Revision)
		} else {
			query += " AND ops_staff_id=?"
			args = append(args, staff)
		}
		if err := database.Raw(query, args...).Scan(&matches).Error; err != nil {
			return preview, err
		}
		if len(matches) > 1 {
			row.Errors = append(row.Errors, "归属存在多个运营，旧格式无法唯一修改，请使用六列模板")
			continue
		}
		var existing struct {
			ID                        int64
			Staff, Customer           string
			Revision                  int
			Name, CustomerTag, Remark string
		}
		if len(matches) == 1 {
			existing = matches[0]
		}
		customer := ""
		if row.Customer != nil {
			customer = *row.Customer
		}
		if existing.ID != 0 && existing.Staff == row.Staff && existing.Customer == customer && existing.Name == row.Name && existing.CustomerTag == row.CustomerTag && existing.Remark == row.Remark {
			row.Action = "UNCHANGED"
		} else if existing.Revision != row.Revision || row.Revision < 0 {
			row.Errors = append(row.Errors, "版本已变更，请重新导出后修改")
		} else if existing.ID == 0 {
			row.Action = "CREATE"
		} else {
			row.Action = "UPDATE"
		}
	}
	for _, row := range preview.Rows {
		if len(row.Errors) > 0 {
			preview.Errors++
			continue
		}
		preview.Valid++
		switch row.Action {
		case "CREATE":
			preview.Creates++
		case "UPDATE":
			preview.Updates++
		case "UNCHANGED":
			preview.Unchanged++
		}
	}
	return preview, nil
}

func (store *OpsAlertStore) bindingImportPreview(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 6<<20)
	file, err := c.FormFile("file")
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil || file.Size > 5<<20 || !strings.EqualFold(filepath.Ext(file.Filename), ".xlsx") {
		opsError(c, apperr.New(10001, "请选择不超过5MB的.xlsx文件", 400))
		return
	}
	stream, err := file.Open()
	if err != nil {
		opsError(c, err)
		return
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, (5<<20)+1))
	if err != nil || len(data) > 5<<20 {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	rows, err := opsParseBindingWorkbook(data)
	if err != nil {
		opsError(c, err)
		return
	}
	preview, err := opsValidateBindingRows(store.database(c), rows)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, preview)
}

func (store *OpsAlertStore) bindingImportConfirm(c *gin.Context) {
	var input struct {
		Rows []opsBindingImportRow `json:"rows"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if c.ShouldBindJSON(&input) != nil || len(input.Rows) == 0 || len(input.Rows) > opsBindingMaxRows {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	var preview opsBindingPreview
	err := store.database(c).Transaction(func(tx *gorm.DB) error {
		var err error
		preview, err = opsValidateBindingRows(tx, input.Rows)
		if err != nil || preview.Errors != 0 {
			return err
		}
		for _, row := range preview.Rows {
			if row.Action == "UNCHANGED" {
				continue
			}
			staff, err := opsNumber(row.Staff)
			if err != nil {
				return err
			}
			if _, err := opsActor(tx, staff); err != nil {
				return err
			}
			if _, err := opsPersistBindingRecord(tx, row, middleware.OperatorFrom(c).StaffID); err != nil {
				return err
			}
		}
		preview.Applied = true
		return nil
	})
	if err != nil {
		opsError(c, err)
		return
	}
	if preview.Applied {
		middleware.SetIdempotencyResult(c, preview)
	}
	response.Success(c, preview)
}

func opsPersistBinding(tx *gorm.DB, platform, uid string, staff int64, customer any, revision int, actor int64) (int64, error) {
	row := opsBindingImportRow{Platform: platform, UID: uid, Staff: strconv.FormatInt(staff, 10), Revision: revision}
	switch value := customer.(type) {
	case *string:
		row.Customer = value
	case string:
		row.Customer = &value
	case int64:
		text := strconv.FormatInt(value, 10)
		row.Customer = &text
	case *int64:
		if value != nil {
			text := strconv.FormatInt(*value, 10)
			row.Customer = &text
		}
	case nil:
	default:
		return 0, apperr.ErrInvalidParams
	}
	return opsPersistBindingRecord(tx, row, actor)
}

func opsValidateSimpleBindingRow(database *gorm.DB, row *opsBindingImportRow) error {
	row.ID = ""
	platform, err := opsResolveBindingPlatform(database, row.Platform)
	if err != nil {
		row.Errors = append(row.Errors, "归属平台无效或名称不唯一")
	} else {
		row.Platform = platform
	}
	identity, err := opsBindingIdentity("", row.Username)
	if row.Username == nil || err != nil || (row.UID != "" && row.UID != identity) {
		row.Errors = append(row.Errors, "告警受影响用户名必填且必须准确，不能包含控制字符")
	} else {
		row.UID = identity
		row.Username = opsBindingUsername(identity)
	}
	var staff []struct{ ID string }
	if err := database.Raw("SELECT id::text AS id FROM internal_staff WHERE status='ACTIVE' AND name=? ORDER BY id", row.Owner).Scan(&staff).Error; err != nil {
		return err
	}
	row.Staff = ""
	if row.Owner == "" || len(staff) == 0 {
		row.Errors = append(row.Errors, "负责运营必须为在用员工的准确姓名")
	} else if len(staff) != 1 {
		row.Errors = append(row.Errors, "负责运营姓名对应多个在用员工，无法唯一确定")
	} else {
		row.Staff = staff[0].ID
	}
	row.Customer = nil
	row.Revision = 0
	var existing struct {
		ID                        int64
		Name, CustomerTag, Remark string
	}
	if row.Staff != "" {
		if err := database.Raw("SELECT id,customer_name AS name,customer_tag,remark FROM ops_owner_binding WHERE platform_id=? AND external_user_id=? AND ops_staff_id=?", row.Platform, row.UID, row.Staff).Scan(&existing).Error; err != nil {
			return err
		}
	}
	row.Action = "CREATE"
	if existing.ID != 0 {
		row.Action = "UPDATE"
		if existing.Name == row.Name && existing.CustomerTag == row.CustomerTag && existing.Remark == row.Remark {
			row.Action = "UNCHANGED"
		}
	}
	return nil
}

type opsBindingStoredRecord struct {
	ID                        int64
	Platform, UID, Staff      string
	Customer                  *string
	Name, CustomerTag, Remark string
	Revision                  int
}

func opsPersistBindingRecord(tx *gorm.DB, row opsBindingImportRow, actor int64) (int64, error) {
	conflict := func() (int64, error) {
		return 0, apperr.New(10005, "归属已变更或目标归属已存在，请刷新后重试", 409)
	}
	staff, err := opsNumber(row.Staff)
	if err != nil {
		return 0, err
	}
	row.Platform = strings.TrimSpace(row.Platform)
	row.UID = strings.TrimSpace(row.UID)
	if row.Platform == "" || row.UID == "" || row.Revision < 0 {
		return 0, apperr.ErrInvalidParams
	}
	var existing []opsBindingStoredRecord
	query := `SELECT id,platform_id AS platform,external_user_id AS uid,ops_staff_id::text AS staff,customer_profile_id::text AS customer,customer_name AS name,customer_tag,remark,revision FROM ops_owner_binding WHERE `
	args := []any{}
	if row.ID != "" {
		id, err := opsNumber(row.ID)
		if err != nil {
			return 0, err
		}
		query += "id=?"
		args = append(args, id)
	} else if row.Simple || row.Revision == 0 {
		var id int64
		result := tx.Raw(`INSERT INTO ops_owner_binding(platform_id,external_user_id,ops_staff_id,customer_profile_id,customer_name,customer_tag,remark,updated_by) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(platform_id,external_user_id,ops_staff_id) DO NOTHING RETURNING id`, row.Platform, row.UID, staff, row.Customer, row.Name, row.CustomerTag, row.Remark, actor).Scan(&id)
		if result.Error != nil {
			return 0, result.Error
		}
		if id != 0 {
			return id, nil
		}
		if !row.Simple {
			return conflict()
		}
		query += "platform_id=? AND external_user_id=? AND ops_staff_id=?"
		args = append(args, row.Platform, row.UID, staff)
	} else {
		query += "platform_id=? AND external_user_id=? AND revision=?"
		args = append(args, row.Platform, row.UID, row.Revision)
	}
	if err := tx.Raw(query+" FOR UPDATE", args...).Scan(&existing).Error; err != nil {
		return 0, err
	}
	if len(existing) != 1 {
		return conflict()
	}
	current := existing[0]
	if row.Revision > 0 && (row.ID != "" || !row.Simple) && current.Revision != row.Revision {
		return conflict()
	}
	if row.Simple && row.Customer == nil {
		row.Customer = current.Customer
	}
	sameCustomer := row.Customer == nil && current.Customer == nil || row.Customer != nil && current.Customer != nil && *row.Customer == *current.Customer
	if row.Simple && current.Platform == row.Platform && current.UID == row.UID && current.Staff == row.Staff && sameCustomer && current.Name == row.Name && current.CustomerTag == row.CustomerTag && current.Remark == row.Remark {
		return current.ID, nil
	}
	var target int64
	if err := tx.Raw("SELECT id FROM ops_owner_binding WHERE platform_id=? AND external_user_id=? AND ops_staff_id=? AND id<>?", row.Platform, row.UID, staff, current.ID).Scan(&target).Error; err != nil {
		return 0, err
	}
	if target != 0 {
		return conflict()
	}
	result := tx.Exec(`UPDATE ops_owner_binding SET platform_id=?,external_user_id=?,ops_staff_id=?,customer_profile_id=?,customer_name=?,customer_tag=?,remark=?,updated_by=?,updated_at=now(),revision=revision+1 WHERE id=? AND revision=?`, row.Platform, row.UID, staff, row.Customer, row.Name, row.CustomerTag, row.Remark, actor, current.ID, current.Revision)
	if result.Error != nil {
		if strings.Contains(result.Error.Error(), "23505") || strings.Contains(result.Error.Error(), "duplicate key") {
			return conflict()
		}
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return conflict()
	}
	return current.ID, nil
}
