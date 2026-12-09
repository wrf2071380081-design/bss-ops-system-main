package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	infradb "model_bss/internal/infra/db"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

type OpsAlertStore struct{ DB *gorm.DB }
type opsPage struct {
	Total int64             `json:"total"`
	Items []json.RawMessage `json:"items"`
	Next  *string           `json:"next_cursor"`
}
type opsJSONRow struct{ Body string }

const opsJoins = ` FROM ops_alert_incident i LEFT JOIN internal_staff s ON s.id=i.owner_staff_id
 LEFT JOIN LATERAL (SELECT id,observed_at,payload FROM ops_alert_observation WHERE incident_id=i.id ORDER BY observed_at DESC,id DESC LIMIT 1) o ON true `
const opsChannelActive = `i.severity='HIGH' AND NOT(i.status='RESOLVED' AND i.recovery_status='RECOVERED')`
const opsChannelClosed = `i.severity='HIGH' AND i.status='RESOLVED' AND i.recovery_status='RECOVERED'`
const opsActiveRound = `((i.kind='CHANNEL_ERROR' AND i.severity='HIGH' AND NOT(i.status='RESOLVED' AND i.recovery_status='RECOVERED')) OR ((i.kind<>'CHANNEL_ERROR' OR i.severity<>'HIGH') AND i.status<>'RESOLVED'))`
const opsBody = `(i.snapshot || jsonb_build_object('id',i.id::text,'kind',i.kind,'severity',i.severity,'platform',i.platform,
 'status',i.status,'first_triggered_at',i.first_triggered_at,'resolved_at',i.resolved_at,'pending_count',i.pending_count,
 'recovery_status',CASE WHEN i.kind='CHANNEL_ERROR' AND i.severity='HIGH' THEN i.recovery_status ELSE NULL END,
 'recovered_at',i.recovered_at,'is_closed',i.kind='CHANNEL_ERROR' AND i.severity='HIGH' AND i.status='RESOLVED' AND i.recovery_status='RECOVERED',
 'observation_count',(SELECT count(*) FROM ops_alert_observation WHERE incident_id=i.id),
 'sms_eligible',i.kind='CHANNEL_ERROR' AND i.severity='HIGH' AND i.status='OPEN' AND i.pending_count>=3,
 'workflow_revision',i.workflow_revision,'owner_staff_id',i.owner_staff_id::text,
 'owner_staff_ids',coalesce(i.snapshot->'owner_staff_ids',CASE WHEN i.owner_staff_id IS NULL THEN '[]'::jsonb ELSE jsonb_build_array(i.owner_staff_id::text) END),
 'owners',coalesce(i.snapshot->'owners',CASE WHEN i.owner_staff_id IS NULL THEN '[]'::jsonb ELSE jsonb_build_array(jsonb_build_object('staff_id',i.owner_staff_id::text,'name',s.name)) END),
 'owner_name',coalesce(s.name,nullif((SELECT string_agg(value->>'name','、') FROM jsonb_array_elements(coalesce(i.snapshot->'owners','[]'::jsonb))),''),'待分派'),
 'owner_color','#0e7490','timeline','[]'::jsonb,'latest',coalesce(o.payload,'{}'::jsonb) || jsonb_build_object('id',o.id::text,'observed_at',o.observed_at)))::text AS body `

func opsAdvanceClosedWindow(tx *gorm.DB, id int64) error {
	return tx.Exec("UPDATE ops_alert_group SET closed_through=greatest(closed_through,(SELECT max(observed_at) FROM ops_alert_observation WHERE incident_id=?),(SELECT recovered_at FROM ops_alert_incident WHERE id=?)) WHERE key=(SELECT group_key FROM ops_alert_incident WHERE id=?)", id, id, id).Error
}

func registerOpsAlertRoutes(group *gin.RouterGroup, store *OpsAlertStore, idem middleware.IdempotencyStore) {
	if store == nil {
		return
	}
	read := group.Group("")
	read.Use(requireSupplyInternalStaff, middleware.RequirePerm(perm.M12View))
	read.GET("/alert-board", store.list)
	read.GET("/ops-alert-receipts", store.receipts)
	read.GET("/ops-alerts/:id", store.detail)
	read.GET("/ops-alerts/:id/observations", store.history)
	read.GET("/ops-alerts/:id/timeline", store.timeline)
	read.POST("/ops-alerts/:id/actions", middleware.Idempotency(idem, middleware.ClientKeyBizKey), store.action)
	bindings := group.Group("")
	bindings.Use(requireSupplyInternalStaff)
	bindings.GET("/ops-owner-bindings", store.bindings)
	bindings.GET("/ops-alert-owner-options", store.owners)
	bindings.GET("/ops-owner-bindings/template", store.bindingTemplate)
	bindings.GET("/ops-owner-bindings/export", store.bindingExport)
	bindings.POST("/ops-owner-bindings/import/preview", store.bindingImportPreview)
	bindings.POST("/ops-owner-bindings/import/confirm", middleware.Idempotency(idem, middleware.ClientKeyBizKey), store.bindingImportConfirm)
	bindings.POST("/ops-owner-bindings", middleware.Idempotency(idem, middleware.ClientKeyBizKey), store.saveBinding)
	bindings.DELETE("/ops-owner-bindings/:id", middleware.Idempotency(idem, middleware.ClientKeyBizKey), store.deleteBinding)
	read.POST("/ops-alerts/:id/reassign", middleware.Idempotency(idem, middleware.ClientKeyBizKey), store.reassign)
}
func (store *OpsAlertStore) database(c *gin.Context) *gorm.DB {
	if tx := infradb.FromContext(c.Request.Context()); tx != nil {
		return tx
	}
	return store.DB.WithContext(c.Request.Context())
}
func opsError(c *gin.Context, err error) {
	var business apperr.Error
	if errors.As(err, &business) {
		response.Error(c, business)
	} else {
		response.Error(c, apperr.ErrSystem)
	}
}
func opsNumber(value string) (int64, error) {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number <= 0 {
		return 0, apperr.ErrInvalidParams
	}
	return number, nil
}
func opsPaging(c *gin.Context, cursor string) (int, int, error) {
	size := 20
	if raw := c.Query("size"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			return 0, 0, apperr.ErrInvalidParams
		}
		size = value
	}
	offset := 0
	if cursor != "" {
		value, err := strconv.Atoi(cursor)
		if err != nil || value < 0 {
			return 0, 0, apperr.ErrInvalidParams
		}
		offset = value
	}
	return size, offset, nil
}
func opsRowsPage(database *gorm.DB, selection, from, order string, args []any, size, offset int) (opsPage, error) {
	result := opsPage{Items: []json.RawMessage{}}
	if err := database.Raw("SELECT count(*) "+from, args...).Scan(&result.Total).Error; err != nil {
		return result, err
	}
	var rows []opsJSONRow
	values := append(append([]any{}, args...), size, offset)
	if err := database.Raw("SELECT "+selection+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", values...).Scan(&rows).Error; err != nil {
		return result, err
	}
	for _, row := range rows {
		result.Items = append(result.Items, json.RawMessage(row.Body))
	}
	if int64(offset+len(rows)) < result.Total {
		next := strconv.Itoa(offset + len(rows))
		result.Next = &next
	}
	return result, nil
}
func opsFilter(c *gin.Context) (string, []any, error) {
	kind := c.Query("kind")
	if kind != "CHANNEL_ERROR" && kind != "CUSTOMER_SURGE" {
		return "", nil, apperr.ErrInvalidParams
	}
	where := " WHERE i.kind=?"
	args := []any{kind}
	if platform := c.Query("platform"); platform != "" {
		where += " AND i.platform=?"
		args = append(args, platform)
	}
	if keyword := strings.TrimSpace(c.Query("q")); keyword != "" {
		where += " AND (i.snapshot::text || ' ' || i.platform || ' ' || coalesce(s.name,'') || ' ' || coalesce(o.payload::text,'')) ILIKE ?"
		args = append(args, "%"+keyword+"%")
	}
	return where, args, nil
}
func (store *OpsAlertStore) list(c *gin.Context) {
	where, args, err := opsFilter(c)
	if err != nil {
		opsError(c, err)
		return
	}
	severity, status := c.Query("severity"), c.Query("status")
	if (severity != "" && severity != "HIGH" && severity != "LOW" && !(c.Query("kind") == "CHANNEL_ERROR" && severity == "MEDIUM")) || (status != "" && status != "OPEN" && status != "HANDLING" && status != "RESOLVED") {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	order := "o.observed_at DESC NULLS LAST,i.id DESC"
	sorts := map[string]string{"total": "(o.payload->>'total')::numeric", "errors": "(o.payload->>'errors')::numeric", "rpm": "(o.payload->>'rpm')::numeric", "tpm": "(o.payload->>'tpm')::numeric", "rate": "(o.payload->>'errors')::numeric/nullif((o.payload->>'total')::numeric,0)"}
	if sort := c.Query("sort"); sort != "" {
		column, ok := sorts[sort]
		if !ok {
			opsError(c, apperr.ErrInvalidParams)
			return
		}
		direction := "DESC"
		if c.Query("ascending") == "true" {
			direction = "ASC"
		}
		order = column + " " + direction + " NULLS LAST,i.id DESC"
	}
	result := map[string]any{}
	err = store.database(c).Transaction(func(tx *gorm.DB) error {
		var stats struct{ High, Low, Open, Handling, Resolved int64 }
		if err := tx.Raw(`SELECT count(*) FILTER(WHERE i.severity='HIGH') AS high,count(*) FILTER(WHERE i.severity IN ('MEDIUM','LOW')) AS low,
   count(*) FILTER(WHERE i.status='OPEN') AS open,count(*) FILTER(WHERE i.status='HANDLING') AS handling,count(*) FILTER(WHERE i.status='RESOLVED') AS resolved`+opsJoins+where, args...).Scan(&stats).Error; err != nil {
			return err
		}
		result["stats"] = map[string]int64{"high": stats.High, "low": stats.Low, "open": stats.Open, "handling": stats.Handling, "resolved": stats.Resolved}
		if c.Query("kind") == "CHANNEL_ERROR" {
			var channel struct{ ActiveHigh, MediumLow, Closed, Open, Handling, WaitingRecovery int64 }
			if err := tx.Raw(`SELECT count(*) FILTER(WHERE `+opsChannelActive+`) AS active_high,
 count(*) FILTER(WHERE i.severity IN ('MEDIUM','LOW')) AS medium_low,count(*) FILTER(WHERE `+opsChannelClosed+`) AS closed,
 count(*) FILTER(WHERE i.severity='HIGH' AND i.status='OPEN') AS open,
 count(*) FILTER(WHERE i.severity='HIGH' AND i.status='HANDLING') AS handling,
 count(*) FILTER(WHERE i.severity='HIGH' AND i.status='RESOLVED' AND i.recovery_status<>'RECOVERED') AS waiting_recovery`+opsJoins+where, args...).Scan(&channel).Error; err != nil {
				return err
			}
			result["channel_stats"] = map[string]int64{"active_high": channel.ActiveHigh, "medium_low": channel.MediumLow, "closed": channel.Closed, "open": channel.Open, "handling": channel.Handling, "waiting_recovery": channel.WaitingRecovery}
		}
		var watermark *time.Time
		if err := tx.Raw("SELECT max(o.observed_at)"+opsJoins+where, args...).Row().Scan(&watermark); err != nil {
			return err
		}
		result["as_of"] = time.Now().UTC()
		result["source_watermark"] = watermark
		result["data_status"] = "available"
		if watermark == nil {
			result["data_status"] = "empty"
		}
		var platforms []string
		if err := tx.Raw("SELECT DISTINCT platform FROM ops_alert_incident WHERE kind=? ORDER BY platform", c.Query("kind")).Scan(&platforms).Error; err != nil {
			return err
		}
		if platforms == nil {
			platforms = []string{}
		}
		result["platform_options"] = platforms
		filtered, values := where, append([]any{}, args...)
		if severity != "" {
			filtered += " AND i.severity=?"
			values = append(values, severity)
		}
		sections := []struct{ key, cursor, condition, order string }{
			{"pinned", "pinned_cursor", "i.severity='HIGH' AND i.status<>'RESOLVED'", "i.first_triggered_at DESC,i.id DESC"},
			{"others", "other_cursor", "i.severity='LOW' AND i.status<>'RESOLVED'", order},
			{"resolved", "resolved_cursor", "i.status='RESOLVED'", order},
		}
		if c.Query("kind") == "CHANNEL_ERROR" {
			sections[0].condition = opsChannelActive
			sections[1].condition = "i.severity IN ('MEDIUM','LOW')"
			sections[2].condition = opsChannelClosed
		}
		for _, section := range sections {
			size, offset, err := opsPaging(c, c.Query(section.cursor))
			if err != nil {
				return err
			}
			sectionFilter, sectionValues := filtered, append([]any{}, values...)
			if status != "" && (c.Query("kind") != "CHANNEL_ERROR" || section.key == "pinned") {
				sectionFilter += " AND i.status=?"
				sectionValues = append(sectionValues, status)
			}
			page, err := opsRowsPage(tx, opsBody, opsJoins+sectionFilter+" AND "+section.condition, section.order, sectionValues, size, offset)
			if err != nil {
				return err
			}
			result[section.key] = page
		}
		return nil
	})
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
func opsDetail(database *gorm.DB, id int64) (json.RawMessage, error) {
	var row opsJSONRow
	query := database.Raw("SELECT "+opsBody+opsJoins+" WHERE i.id=?", id).Scan(&row)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected == 0 {
		return nil, apperr.ErrNotFound
	}
	return json.RawMessage(row.Body), nil
}
func (store *OpsAlertStore) detail(c *gin.Context) {
	id, err := opsNumber(c.Param("id"))
	if err != nil {
		opsError(c, err)
		return
	}
	result, err := opsDetail(store.database(c), id)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
func (store *OpsAlertStore) history(c *gin.Context) {
	id, err := opsNumber(c.Param("id"))
	if err != nil {
		opsError(c, err)
		return
	}
	anchor, err := opsNumber(c.Query("latest_observation_id"))
	if err != nil {
		opsError(c, err)
		return
	}
	database := store.database(c)
	if _, err := opsDetail(database, id); err != nil {
		opsError(c, err)
		return
	}
	var at time.Time
	row := database.Raw("SELECT observed_at FROM ops_alert_observation WHERE id=? AND incident_id=?", anchor, id).Row()
	if err := row.Scan(&at); err != nil {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	size, offset, err := opsPaging(c, c.Query("cursor"))
	if err != nil {
		opsError(c, err)
		return
	}
	result, err := opsRowsPage(database, `(payload || jsonb_build_object('id',id::text,'observed_at',observed_at))::text AS body `, " FROM ops_alert_observation WHERE incident_id=? AND observed_at<?", "observed_at DESC,id DESC", []any{id, at}, size, offset)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
func opsTimeline(database *gorm.DB, id int64, size, offset int) (opsPage, error) {
	return opsRowsPage(database, `jsonb_build_object('id',id::text,'at',at,'actor',actor_name,'action',action)::text AS body `, " FROM ops_alert_timeline WHERE incident_id=?", "id", []any{id}, size, offset)
}
func (store *OpsAlertStore) timeline(c *gin.Context) {
	id, err := opsNumber(c.Param("id"))
	if err != nil {
		opsError(c, err)
		return
	}
	database := store.database(c)
	if _, err := opsDetail(database, id); err != nil {
		opsError(c, err)
		return
	}
	size, offset, err := opsPaging(c, c.Query("cursor"))
	if err != nil {
		opsError(c, err)
		return
	}
	result, err := opsTimeline(database, id, size, offset)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
func opsActor(database *gorm.DB, staff int64) (string, error) {
	var name string
	err := database.Raw("SELECT name FROM internal_staff WHERE id=? AND status='ACTIVE'", staff).Row().Scan(&name)
	if err != nil {
		return "", apperr.ErrInvalidParams
	}
	return name, nil
}
func (store *OpsAlertStore) mutate(c *gin.Context, change func(*gorm.DB, int64, string, int) (string, error)) {
	id, err := opsNumber(c.Param("id"))
	if err != nil {
		opsError(c, err)
		return
	}
	var result map[string]any
	err = store.database(c).Transaction(func(tx *gorm.DB) error {
		var group struct{ GroupKey *string }
		lookup := tx.Raw("SELECT group_key FROM ops_alert_incident WHERE id=?", id).Scan(&group)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return apperr.ErrNotFound
		}
		if group.GroupKey != nil {
			var key string
			if err := tx.Raw("SELECT key FROM ops_alert_group WHERE key=? FOR UPDATE", *group.GroupKey).Row().Scan(&key); err != nil {
				return err
			}
		}
		var current struct {
			Status           string
			WorkflowRevision int
		}
		found := tx.Raw("SELECT status,workflow_revision FROM ops_alert_incident WHERE id=? FOR UPDATE", id).Scan(&current)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return apperr.ErrNotFound
		}
		action, err := change(tx, id, current.Status, current.WorkflowRevision)
		if err != nil {
			return err
		}
		if action != "" {
			actor, err := opsActor(tx, middleware.OperatorFrom(c).StaffID)
			if err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO ops_alert_timeline(incident_id,actor_staff_id,actor_name,action) VALUES (?,?,?,?)", id, middleware.OperatorFrom(c).StaffID, actor, action).Error; err != nil {
				return err
			}
		}
		body, err := opsDetail(tx, id)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(body, &result); err != nil {
			return err
		}
		timeline, err := opsTimeline(tx, id, 100, 0)
		if err != nil {
			return err
		}
		result["timeline"] = timeline.Items
		return nil
	})
	if err != nil {
		opsError(c, err)
		return
	}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}
func (store *OpsAlertStore) action(c *gin.Context) {
	var input struct {
		Action   string `json:"action"`
		Revision int    `json:"expected_revision"`
	}
	if c.ShouldBindJSON(&input) != nil {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	states := map[string]string{"ACCEPT": "HANDLING", "RETURN_TO_OPEN": "OPEN", "RESOLVE": "RESOLVED"}
	target, ok := states[input.Action]
	if !ok {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	store.mutate(c, func(tx *gorm.DB, id int64, status string, revision int) (string, error) {
		var incident struct{ Kind, Severity, RecoveryStatus string }
		if err := tx.Raw("SELECT kind,severity,recovery_status FROM ops_alert_incident WHERE id=?", id).Scan(&incident).Error; err != nil {
			return "", err
		}
		if incident.Kind == "CHANNEL_ERROR" && incident.Severity != "HIGH" {
			return "", apperr.New(10001, "中低等级渠道告警仅展示，不进入人工处置流程", 400)
		}
		if input.Revision != revision {
			return "", apperr.New(10005, "记录已更新，请刷新后重试", 409)
		}
		if status == target {
			return "", nil
		}
		if target != "RESOLVED" {
			var active int64
			if err := tx.Raw("SELECT count(*) FROM ops_alert_incident i WHERE i.group_key=(SELECT group_key FROM ops_alert_incident WHERE id=?) AND i.id<>? AND "+opsActiveRound, id, id).Scan(&active).Error; err != nil {
				return "", err
			}
			if active > 0 {
				return "", apperr.New(10005, "同组已有新的未办结事件，不能重新打开旧事件", 409)
			}
		}
		err := tx.Exec(`UPDATE ops_alert_incident SET status=?,workflow_revision=workflow_revision+1,
   resolved_at=CASE WHEN ?='RESOLVED' THEN now() ELSE NULL END,pending_count=CASE WHEN ?='RESOLVED' AND (kind<>'CHANNEL_ERROR' OR severity<>'HIGH' OR recovery_status='RECOVERED') THEN 0 ELSE pending_count END WHERE id=?`, target, target, target, id).Error
		ended := target == "RESOLVED" && (incident.Kind != "CHANNEL_ERROR" || incident.Severity != "HIGH" || incident.RecoveryStatus == "RECOVERED")
		if err == nil && ended {
			err = opsAdvanceClosedWindow(tx, id)
		}
		action := map[string]string{"OPEN": "改回待受理", "HANDLING": "受理告警", "RESOLVED": "处理完，积压清零"}[target]
		if target == "RESOLVED" && incident.Kind == "CHANNEL_ERROR" && incident.Severity == "HIGH" {
			if ended {
				action = "处理完且已恢复，双条件闭环，积压清零"
			} else {
				action = "处理完，等待恢复，报错组继续悬挂"
			}
		}
		return action, err
	})
}
func (store *OpsAlertStore) owners(c *gin.Context) {
	var rows []struct {
		ID   string `json:"staff_id"`
		Name string `json:"name"`
	}
	err := store.database(c).Raw("SELECT id::text AS id,name FROM internal_staff WHERE status='ACTIVE' ORDER BY name,id").Scan(&rows).Error
	if err != nil {
		opsError(c, err)
		return
	}
	if rows == nil {
		rows = []struct {
			ID   string `json:"staff_id"`
			Name string `json:"name"`
		}{}
	}
	customers, err := opsCustomerOptions(store.database(c))
	if err != nil {
		opsError(c, err)
		return
	}
	platforms, err := opsBindingPlatforms(store.database(c))
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, gin.H{"list": rows, "customers": customers, "platforms": platforms})
}
func (store *OpsAlertStore) bindings(c *gin.Context) {
	size, offset, err := opsPaging(c, c.Query("cursor"))
	if err != nil {
		opsError(c, err)
		return
	}
	where, args, err := opsBindingFilter(c)
	if err != nil {
		opsError(c, err)
		return
	}
	result, err := opsRowsPage(store.database(c), opsBindingBody, where, "b.id DESC", args, size, offset)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
func (store *OpsAlertStore) saveBinding(c *gin.Context) {
	var input struct {
		ID                  string  `json:"id"`
		Platform            string  `json:"platform_id"`
		UID                 string  `json:"external_user_id"`
		Username            *string `json:"username"`
		Staff               string  `json:"ops_staff_id"`
		Customer            *string `json:"customer_profile_id"`
		Revision            int     `json:"expected_revision"`
		Name                *string `json:"customer_name"`
		Tag                 *string `json:"customer_tag"`
		Remark              *string `json:"remark"`
		OwnershipCustomerID string  `json:"ownership_customer_id"`
		Phone               *string `json:"owner_phone"`
		Wecom               *string `json:"wecom_account"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Revision < 0 {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	uid, err := opsOptionalBindingIdentity(input.UID, input.Username)
	if err != nil {
		opsError(c, err)
		return
	}
	var staff any
	if input.Staff != "" {
		value, numberErr := opsNumber(input.Staff)
		if numberErr != nil {
			opsError(c, numberErr)
			return
		}
		staff = value
	}
	var customer any
	if input.Customer != nil && *input.Customer != "" {
		value, err := opsNumber(*input.Customer)
		if err != nil {
			opsError(c, err)
			return
		}
		customer = value
	}
	var saved opsJSONRow
	err = store.database(c).Transaction(func(tx *gorm.DB) error {
		if staff != nil {
			if _, err := opsActor(tx, staff.(int64)); err != nil {
				return err
			}
		}
		if customer != nil {
			var count int64
			if err := tx.Raw("SELECT count(*) FROM customer_profile WHERE id=?", customer).Scan(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return apperr.ErrInvalidParams
			}
		}
		platform := strings.TrimSpace(input.Platform)
		if platform != "" {
			var err error
			platform, err = opsResolveBindingPlatform(tx, platform)
			if err != nil {
				return err
			}
		}
		row := opsBindingImportRow{ID: input.ID, Platform: platform, UID: uid, Staff: input.Staff, Customer: input.Customer, Revision: input.Revision, Simple: input.ID != "" || input.Revision == 0, OwnershipCustomerID: input.OwnershipCustomerID}
		var existing struct{ Name, Tag, Remark, Phone, Wecom string }
		query := tx.Raw("SELECT customer_name AS name,customer_tag AS tag,remark,owner_phone AS phone,wecom_account AS wecom FROM ops_owner_binding WHERE platform_id=? AND external_user_id=? AND ops_staff_id IS NOT DISTINCT FROM ?::bigint AND customer_name=?", platform, uid, staff, input.Name)
		if (platform == "" || uid == "") && (input.Name == nil || strings.TrimSpace(*input.Name) == "" || staff == nil) {
			query = tx.Raw("SELECT customer_name AS name,customer_tag AS tag,remark,owner_phone AS phone,wecom_account AS wecom FROM ops_owner_binding WHERE false")
		}
		if input.ID != "" {
			id, err := opsNumber(input.ID)
			if err != nil {
				return err
			}
			query = tx.Raw("SELECT customer_name AS name,customer_tag AS tag,remark,owner_phone AS phone,wecom_account AS wecom FROM ops_owner_binding WHERE id=?", id)
		} else if input.Revision > 0 {
			query = tx.Raw("SELECT customer_name AS name,customer_tag AS tag,remark,owner_phone AS phone,wecom_account AS wecom FROM ops_owner_binding WHERE platform_id=? AND external_user_id=? AND revision=?", platform, uid, input.Revision)
		}
		if err := query.Scan(&existing).Error; err != nil {
			return err
		}
		row.Name, row.CustomerTag, row.Remark = existing.Name, existing.Tag, existing.Remark
		row.Phone, row.Wecom = existing.Phone, existing.Wecom
		if input.Name != nil {
			row.Name = strings.TrimSpace(*input.Name)
		}
		if input.Tag != nil {
			row.CustomerTag = strings.TrimSpace(*input.Tag)
		}
		if input.Remark != nil {
			row.Remark = strings.TrimSpace(*input.Remark)
		}
		if input.Phone != nil {
			row.Phone = strings.TrimSpace(*input.Phone)
		}
		if input.Wecom != nil {
			row.Wecom = strings.TrimSpace(*input.Wecom)
		}
		id, err := opsPersistBindingRecord(tx, row, middleware.OperatorFrom(c).StaffID)
		if err != nil {
			return err
		}
		return tx.Raw("SELECT "+opsBindingBody+" FROM ops_owner_binding b LEFT JOIN internal_staff s ON s.id=b.ops_staff_id LEFT JOIN customer_profile cp ON cp.id=b.customer_profile_id LEFT JOIN legal_subject ls ON ls.id=cp.subject_id WHERE b.id=?", id).Scan(&saved).Error
	})
	if err != nil {
		opsError(c, err)
		return
	}
	body := json.RawMessage(saved.Body)
	middleware.SetIdempotencyResult(c, body)
	response.Success(c, body)
}
func (store *OpsAlertStore) reassign(c *gin.Context) {
	var input struct {
		Staff    string `json:"owner_staff_id"`
		Reason   string `json:"reason"`
		Revision int    `json:"expected_revision"`
	}
	if c.ShouldBindJSON(&input) != nil || strings.TrimSpace(input.Reason) == "" {
		opsError(c, apperr.ErrInvalidParams)
		return
	}
	staff, err := opsNumber(input.Staff)
	if err != nil {
		opsError(c, err)
		return
	}
	store.mutate(c, func(tx *gorm.DB, id int64, status string, revision int) (string, error) {
		if revision != input.Revision {
			return "", apperr.New(10005, "记录已更新，请刷新后重试", 409)
		}
		name, err := opsActor(tx, staff)
		if err != nil {
			return "", err
		}
		metadata, err := json.Marshal(gin.H{"assignment_status": "MANUAL", "assignment_reason": "员工指定负责人：" + strings.TrimSpace(input.Reason), "owners": []gin.H{{"staff_id": opsID(staff), "name": name}}, "owner_staff_ids": []string{opsID(staff)}})
		if err != nil {
			return "", err
		}
		err = tx.Exec("UPDATE ops_alert_incident SET owner_staff_id=?,snapshot=snapshot||?::jsonb,workflow_revision=workflow_revision+1 WHERE id=?", staff, string(metadata), id).Error
		return fmt.Sprintf("负责人变更为 %s：%s", name, strings.TrimSpace(input.Reason)), err
	})
}
