package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type opsWindowUser struct {
	ID   string `json:"external_user_id"`
	Name string `json:"username"`
}
type opsWindowMetrics struct {
	Total     *int64   `json:"total_requests"`
	Errors    *int64   `json:"error_requests"`
	RPM       *float64 `json:"rpm"`
	TPM       *float64 `json:"tpm"`
	Threshold *float64 `json:"threshold_percent,omitempty"`
}
type opsWindowThresholds struct {
	Error *float64 `json:"error_rate_percent"`
	RPM   *float64 `json:"rpm"`
	TPM   *float64 `json:"tpm"`
}
type opsWindowInput struct {
	SchemaVersion    string              `json:"schema_version"`
	SourceID         string              `json:"source_id"`
	EventID          string              `json:"source_event_id"`
	SourceIncidentID string              `json:"source_incident_id,omitempty"`
	Revision         int                 `json:"source_revision"`
	Kind             string              `json:"kind"`
	Signal           string              `json:"signal"`
	Severity         string              `json:"severity"`
	PlatformID       string              `json:"platform_id"`
	PlatformName     string              `json:"platform_name"`
	ChannelID        string              `json:"channel_id"`
	ChannelName      string              `json:"channel_name"`
	SupplierName     string              `json:"supplier_name,omitempty"`
	ModelID          string              `json:"model_id"`
	ModelName        string              `json:"model_name"`
	ModelNames       []string            `json:"model_names,omitempty"`
	ErrorTypeCode    string              `json:"error_type_code"`
	ErrorTypeName    string              `json:"error_type_name"`
	WindowType       string              `json:"window_type"`
	WindowSeconds    int                 `json:"window_seconds"`
	WindowStart      time.Time           `json:"window_start_at"`
	WindowEnd        time.Time           `json:"window_end_at"`
	FirstTriggered   time.Time           `json:"first_triggered_at"`
	ObservedAt       time.Time           `json:"observed_at"`
	EmittedAt        time.Time           `json:"emitted_at"`
	Users            []opsWindowUser     `json:"affected_users"`
	Metrics          opsWindowMetrics    `json:"metrics"`
	Thresholds       opsWindowThresholds `json:"thresholds"`
	RequestID        string              `json:"request_id"`
	Preview          string              `json:"error_preview"`
	IncidentID       string              `json:"incident_id,omitempty"`
}

func (input *opsWindowInput) UnmarshalJSON(body []byte) error {
	type windowAlias opsWindowInput
	var decoded struct {
		*windowAlias
		Models json.RawMessage `json:"model_name"`
	}
	*input = opsWindowInput{}
	decoded.windowAlias = (*windowAlias)(input)
	if err := json.Unmarshal(body, &decoded); err != nil {
		return err
	}
	input.ModelNames = nil
	if len(decoded.Models) == 0 {
		return nil
	}
	if decoded.Models[0] == '[' {
		var models []json.RawMessage
		if err := json.Unmarshal(decoded.Models, &models); err != nil {
			return err
		}
		for _, model := range models {
			if len(model) == 0 || model[0] != '"' {
				return apperr.ErrInvalidParams
			}
			var name string
			if err := json.Unmarshal(model, &name); err != nil {
				return err
			}
			input.ModelNames = append(input.ModelNames, name)
		}
		return nil
	}
	return json.Unmarshal(decoded.Models, &input.ModelName)
}

func opsHash(value any) string {
	body, _ := json.Marshal(value)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
func opsID(id int64) string { return strconv.FormatInt(id, 10) }
func (input opsWindowInput) groupDefinition() any {
	ids := map[string]bool{}
	for _, user := range input.Users {
		ids[user.ID] = true
	}
	users := make([]string, 0, len(ids))
	for id := range ids {
		users = append(users, id)
	}
	sort.Strings(users)
	var model any = input.ModelID
	if len(input.ModelNames) > 1 {
		model = input.ModelNames
	}
	return []any{input.Kind, input.Severity, input.PlatformID, input.ChannelID, model, input.ErrorTypeCode, input.WindowType, input.WindowSeconds, users}
}
func (input opsWindowInput) groupKey() string { return opsHash(input.groupDefinition()) }
func (input *opsWindowInput) normalize() error {
	if input.SchemaVersion == "" {
		input.SchemaVersion = "1"
	}
	if input.Kind == "" {
		input.Kind = "CHANNEL_ERROR"
	}
	if input.Revision == 0 {
		input.Revision = 1
	}
	if input.Signal == "ALERT" && input.Kind == "CHANNEL_ERROR" {
		if len(input.ModelNames) > 0 {
			models := make(map[string]bool)
			for _, value := range input.ModelNames {
				name := strings.TrimSpace(value)
				if name == "" {
					return apperr.ErrInvalidParams
				}
				models[name] = true
			}
			input.ModelNames = make([]string, 0, len(models))
			for name := range models {
				input.ModelNames = append(input.ModelNames, name)
			}
			sort.Strings(input.ModelNames)
			input.ModelName = strings.Join(input.ModelNames, "、")
			if len(input.ModelNames) == 1 {
				input.ModelNames = nil
			}
		}
		if input.ModelID == "" {
			input.ModelID = input.ModelName
			if len(input.ModelNames) > 1 {
				input.ModelID = "models:" + opsHash(input.ModelNames)
			}
		}
		if input.ErrorTypeCode == "" {
			input.ErrorTypeCode = input.ErrorTypeName
		}
	}
	if input.Signal == "ALERT" && input.ObservedAt.IsZero() {
		input.ObservedAt = input.WindowEnd
	}
	if input.Signal == "ALERT" && input.WindowStart.IsZero() && !input.WindowEnd.IsZero() && input.WindowSeconds > 0 && input.WindowSeconds <= 9223372036 {
		input.WindowStart = input.WindowEnd.Add(-time.Duration(input.WindowSeconds) * time.Second)
	}
	if input.SchemaVersion != "1" || input.SourceID == "" || input.EventID == "" || input.Revision < 1 {
		return apperr.ErrInvalidParams
	}
	if input.Signal == "RECOVERY" {
		if input.Kind != "CHANNEL_ERROR" || input.ObservedAt.IsZero() || (input.SourceIncidentID != "" && input.IncidentID != "") {
			return apperr.ErrInvalidParams
		}
		if input.SourceIncidentID == "" {
			if _, err := opsNumber(input.IncidentID); err != nil {
				return apperr.ErrInvalidParams
			}
		}
		input.ObservedAt = input.ObservedAt.UTC().Truncate(time.Microsecond)
		input.EmittedAt = input.EmittedAt.UTC().Truncate(time.Microsecond)
		return nil
	}
	if input.Signal != "ALERT" || input.IncidentID != "" || (input.Kind != "CHANNEL_ERROR" && input.Kind != "CUSTOMER_SURGE") || (input.Severity != "HIGH" && input.Severity != "LOW" && !(input.Kind == "CHANNEL_ERROR" && input.Severity == "MEDIUM")) || (input.WindowType != "ROLLING" && input.WindowType != "FIXED") {
		return apperr.ErrInvalidParams
	}
	if input.Metrics.Threshold != nil {
		if input.Thresholds.Error != nil && *input.Thresholds.Error != *input.Metrics.Threshold {
			return apperr.ErrInvalidParams
		}
		input.Thresholds.Error = input.Metrics.Threshold
		input.Metrics.Threshold = nil
	}
	if input.PlatformID == "" || input.PlatformName == "" || input.ChannelID == "" || input.ChannelName == "" || input.ModelID == "" || input.ModelName == "" || len(input.Users) == 0 {
		return apperr.ErrInvalidParams
	}
	if input.WindowSeconds <= 0 || input.WindowSeconds > 9223372036 || input.WindowStart.IsZero() || input.WindowEnd.IsZero() || input.FirstTriggered.IsZero() || !input.ObservedAt.Equal(input.WindowEnd) || input.FirstTriggered.After(input.ObservedAt) || input.WindowEnd.Sub(input.WindowStart) != time.Duration(input.WindowSeconds)*time.Second {
		return apperr.ErrInvalidParams
	}
	for _, value := range []*float64{input.Metrics.RPM, input.Metrics.TPM, input.Thresholds.Error, input.Thresholds.RPM, input.Thresholds.TPM} {
		if value != nil && *value < 0 {
			return apperr.ErrInvalidParams
		}
	}
	if input.Thresholds.Error != nil && *input.Thresholds.Error > 100 {
		return apperr.ErrInvalidParams
	}
	if input.Kind == "CHANNEL_ERROR" {
		if input.ErrorTypeCode == "" || input.ErrorTypeName == "" || input.Metrics.Total == nil || input.Metrics.Errors == nil || *input.Metrics.Total < 0 || *input.Metrics.Errors < 0 || *input.Metrics.Errors > *input.Metrics.Total {
			return apperr.ErrInvalidParams
		}
	} else if input.Metrics.RPM == nil && input.Metrics.TPM == nil {
		return apperr.ErrInvalidParams
	}
	users := map[string]string{}
	for _, user := range input.Users {
		if user.ID == "" {
			user.Name = strings.TrimSpace(user.Name)
			identity, err := opsBindingIdentity("", &user.Name)
			if err != nil {
				return err
			}
			user.ID = identity
		}
		if name, ok := users[user.ID]; ok && name != user.Name {
			return apperr.ErrInvalidParams
		}
		users[user.ID] = user.Name
	}
	input.Users = []opsWindowUser{}
	for id, name := range users {
		input.Users = append(input.Users, opsWindowUser{ID: id, Name: name})
	}
	sort.Slice(input.Users, func(first, second int) bool { return input.Users[first].ID < input.Users[second].ID })
	input.WindowStart = input.WindowStart.UTC().Truncate(time.Microsecond)
	input.WindowEnd = input.WindowEnd.UTC().Truncate(time.Microsecond)
	input.FirstTriggered = input.FirstTriggered.UTC().Truncate(time.Microsecond)
	input.ObservedAt = input.ObservedAt.UTC().Truncate(time.Microsecond)
	input.EmittedAt = input.EmittedAt.UTC().Truncate(time.Microsecond)
	return nil
}
func registerOpsAlertIngress(router *gin.Engine, store *OpsAlertStore, source, secret string) {
	if store == nil {
		return
	}
	router.POST("/api/integration/ops-alert-windows", func(c *gin.Context) {
		if source == "" || len(secret) < 32 {
			response.Error(c, apperr.New(10000, "监控接收尚未配置", 503))
			return
		}
		header := c.GetHeader("Authorization")
		provided := strings.TrimPrefix(header, "Bearer ")
		expectedHash, providedHash := sha256.Sum256([]byte(secret)), sha256.Sum256([]byte(provided))
		if !strings.HasPrefix(header, "Bearer ") || subtle.ConstantTimeCompare(expectedHash[:], providedHash[:]) != 1 {
			response.Error(c, apperr.ErrUnauthorized)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		var input opsWindowInput
		if c.ShouldBindJSON(&input) != nil {
			opsError(c, apperr.ErrInvalidParams)
			return
		}
		if input.SourceID == "" {
			input.SourceID = source
		}
		if input.SourceID != source {
			opsError(c, apperr.ErrForbidden)
			return
		}
		if err := input.normalize(); err != nil {
			opsError(c, err)
			return
		}
		result, err := store.ingest(c, input)
		if err != nil {
			opsError(c, err)
			return
		}
		response.Success(c, result)
	})
}
func opsSystemTimeline(tx *gorm.DB, id int64, action string) error {
	return tx.Exec("INSERT INTO ops_alert_timeline(incident_id,actor_name,action) VALUES (?,'监控来源',?)", id, action).Error
}
func opsSnapshot(input opsWindowInput) string {
	users := make([]string, 0, len(input.Users))
	for _, user := range input.Users {
		if user.Name != "" {
			users = append(users, user.Name)
		} else {
			users = append(users, user.ID)
		}
	}
	var uid any
	if input.Kind == "CUSTOMER_SURGE" && len(input.Users) == 1 {
		uid = input.Users[0].ID
	}
	snapshot := map[string]any{"channel": input.ChannelName, "model": input.ModelName, "error_type": input.ErrorTypeName, "window_seconds": input.WindowSeconds, "users": users, "uid": uid, "platform_id": input.PlatformID, "channel_id": input.ChannelID, "model_id": input.ModelID, "affected_users": input.Users, "window_type": input.WindowType, "error_threshold": input.Thresholds.Error, "rpm_threshold": input.Thresholds.RPM, "tpm_threshold": input.Thresholds.TPM}
	if supplier := opsSupplierName(input.SupplierName, input.ChannelName); supplier != "" {
		snapshot["supplier_name"] = supplier
	}
	if len(input.ModelNames) > 1 {
		snapshot["models"] = input.ModelNames
	}
	body, _ := json.Marshal(snapshot)
	return string(body)
}
func opsMetrics(input opsWindowInput) string {
	body, _ := json.Marshal(map[string]any{"total": input.Metrics.Total, "errors": input.Metrics.Errors, "rpm": input.Metrics.RPM, "tpm": input.Metrics.TPM, "request_id": input.RequestID, "preview": input.Preview})
	return string(body)
}
func (store *OpsAlertStore) saveReceipt(tx *gorm.DB, input opsWindowInput, digest string, result map[string]any) error {
	if input.Signal == "ALERT" && input.SourceIncidentID != "" && result["incident_id"] != nil {
		if err := tx.Exec("INSERT INTO ops_alert_source_incident(source_id,source_incident_id,incident_id) VALUES (?,?,?) ON CONFLICT DO NOTHING", input.SourceID, input.SourceIncidentID, result["incident_id"]).Error; err != nil {
			return err
		}
	}
	body, _ := json.Marshal(result)
	return tx.Exec("INSERT INTO ops_alert_receipt(source_id,source_event_id,digest,result) VALUES (?,?,?,?::jsonb)", input.SourceID, input.EventID, digest, string(body)).Error
}
func (store *OpsAlertStore) ingest(c *gin.Context, input opsWindowInput) (map[string]any, error) {
	result := map[string]any{"source_event_id": input.EventID, "incident_id": nil, "observation_id": nil, "outcome": "stale"}
	if input.SourceIncidentID != "" {
		result["source_incident_id"] = input.SourceIncidentID
	}
	digest, key := opsHash(input), input.groupKey()
	err := store.database(c).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", input.SourceID+":"+input.EventID).Error; err != nil {
			return err
		}
		var receipt struct {
			Digest string
			Result string
		}
		found := tx.Raw("SELECT digest,result::text AS result FROM ops_alert_receipt WHERE source_id=? AND source_event_id=?", input.SourceID, input.EventID).Scan(&receipt)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected > 0 {
			if receipt.Digest != digest {
				return apperr.New(10008, "同一来源消息 ID 的内容不一致", 409)
			}
			if err := json.Unmarshal([]byte(receipt.Result), &result); err != nil {
				return err
			}
			result["original_outcome"] = result["outcome"]
			result["outcome"] = "duplicate"
			return nil
		}
		if input.SourceIncidentID != "" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", "ops-source-incident:"+input.SourceID+":"+input.SourceIncidentID).Error; err != nil {
				return err
			}
		}
		if input.Signal == "RECOVERY" {
			if input.SourceIncidentID != "" {
				return store.recoverSourceIncident(tx, input, digest, result)
			}
			if err := store.recoverIncident(tx, input, result); err != nil {
				return err
			}
			return store.saveReceipt(tx, input, digest, result)
		}
		definition, _ := json.Marshal(input.groupDefinition())
		if err := tx.Exec("INSERT INTO ops_alert_group(key,definition) VALUES (?,?::jsonb) ON CONFLICT DO NOTHING", key, string(definition)).Error; err != nil {
			return err
		}
		var locked string
		if err := tx.Raw("SELECT key FROM ops_alert_group WHERE key=? FOR UPDATE", key).Row().Scan(&locked); err != nil {
			return err
		}
		var existing struct {
			ID, IncidentID int64
			SourceRevision int
			Status         string
		}
		found = tx.Raw(`SELECT o.id,o.incident_id,o.source_revision,i.status FROM ops_alert_observation o JOIN ops_alert_incident i ON i.id=o.incident_id WHERE i.group_key=? AND o.observed_at=?`, key, input.WindowEnd).Scan(&existing)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected > 0 {
			result["incident_id"] = opsID(existing.IncidentID)
			result["observation_id"] = opsID(existing.ID)
			if input.Revision < existing.SourceRevision {
				return store.saveReceipt(tx, input, digest, result)
			}
			if input.Revision == existing.SourceRevision {
				var current string
				if err := tx.Raw("SELECT jsonb_build_array(payload,source_snapshot)::text FROM ops_alert_observation WHERE id=?", existing.ID).Row().Scan(&current); err != nil {
					return err
				}
				var actual, wanted, metrics, snapshot any
				json.Unmarshal([]byte(current), &actual)
				json.Unmarshal([]byte(opsMetrics(input)), &metrics)
				json.Unmarshal([]byte(opsSnapshot(input)), &snapshot)
				wanted = []any{metrics, snapshot}
				if opsHash(actual) != opsHash(wanted) {
					return apperr.New(10008, "同一窗口修订号的指标不一致", 409)
				}
				result["outcome"] = "duplicate"
				return store.saveReceipt(tx, input, digest, result)
			}
			if err := tx.Exec("UPDATE ops_alert_observation SET payload=?::jsonb,source_snapshot=?::jsonb,source_revision=? WHERE id=?", opsMetrics(input), opsSnapshot(input), input.Revision, existing.ID).Error; err != nil {
				return err
			}
			if err := tx.Exec(`UPDATE ops_alert_incident SET snapshot=snapshot||?::jsonb,platform=? WHERE id=? AND NOT EXISTS(SELECT 1 FROM ops_alert_observation WHERE incident_id=? AND observed_at>?)`, opsSnapshot(input), input.PlatformName, existing.IncidentID, existing.IncidentID, input.WindowEnd).Error; err != nil {
				return err
			}
			if err := opsSystemTimeline(tx, existing.IncidentID, "监控窗口修订"); err != nil {
				return err
			}
			result["outcome"] = "updated"
			return store.saveReceipt(tx, input, digest, result)
		}
		var incident struct {
			ID     int64
			Status string
		}
		found = tx.Raw("SELECT i.id,i.status FROM ops_alert_incident i WHERE i.group_key=? AND "+opsActiveRound+" FOR UPDATE", key).Scan(&incident)
		if found.Error != nil {
			return found.Error
		}
		var closed sql.NullTime
		if err := tx.Raw(`SELECT greatest(g.closed_through,(SELECT max(greatest(o.observed_at,CASE WHEN i.kind='CHANNEL_ERROR' AND i.severity='HIGH' THEN i.recovered_at ELSE NULL END)) FROM ops_alert_observation o JOIN ops_alert_incident i ON i.id=o.incident_id WHERE i.group_key=g.key AND NOT(`+opsActiveRound+`))) FROM ops_alert_group g WHERE key=?`, key).Row().Scan(&closed); err != nil {
			return err
		}
		if closed.Valid && !input.WindowEnd.After(closed.Time) {
			return store.saveReceipt(tx, input, digest, result)
		}
		created := incident.ID == 0
		if created {
			first := input.FirstTriggered
			if closed.Valid {
				first = input.ObservedAt
			}
			if err := tx.Raw(`INSERT INTO ops_alert_incident(kind,severity,platform,snapshot,first_triggered_at,group_key,recovery_status) VALUES (?,?,?,?::jsonb,?,?,CASE WHEN ?='CHANNEL_ERROR' AND ?='HIGH' THEN 'UNRECOVERED' ELSE 'UNKNOWN' END) RETURNING id`, input.Kind, input.Severity, input.PlatformName, opsSnapshot(input), first, key, input.Kind, input.Severity).Row().Scan(&incident.ID); err != nil {
				return err
			}
			result["outcome"] = "created"
		} else {
			var latest time.Time
			if err := tx.Raw("SELECT max(observed_at) FROM ops_alert_observation WHERE incident_id=?", incident.ID).Row().Scan(&latest); err != nil {
				return err
			}
			if input.ObservedAt.Before(latest) {
				result["outcome"] = "stale"
			} else {
				result["outcome"] = "updated"
			}
		}
		var observation int64
		if err := tx.Raw("INSERT INTO ops_alert_observation(incident_id,observed_at,payload,source_snapshot,source_revision) VALUES (?,?,?::jsonb,?::jsonb,?) RETURNING id", incident.ID, input.ObservedAt, opsMetrics(input), opsSnapshot(input), input.Revision).Row().Scan(&observation); err != nil {
			return err
		}
		if err := tx.Exec("UPDATE ops_alert_incident SET pending_count=pending_count+1 WHERE id=? AND ((kind='CHANNEL_ERROR' AND severity='HIGH') OR (kind<>'CHANNEL_ERROR' AND status IN ('OPEN','HANDLING')))", incident.ID).Error; err != nil {
			return err
		}
		if created || result["outcome"] != "stale" {
			if err := tx.Exec("UPDATE ops_alert_incident SET snapshot=snapshot||?::jsonb,platform=? WHERE id=?", opsSnapshot(input), input.PlatformName, incident.ID).Error; err != nil {
				return err
			}
			if err := opsMatchOwner(tx, incident.ID, input, created); err != nil {
				return err
			}
		}
		if err := opsSystemTimeline(tx, incident.ID, "监控窗口接收"); err != nil {
			return err
		}
		result["incident_id"] = opsID(incident.ID)
		result["observation_id"] = opsID(observation)
		return store.saveReceipt(tx, input, digest, result)
	})
	return result, err
}

func (store *OpsAlertStore) recoverSourceIncident(tx *gorm.DB, input opsWindowInput, digest string, result map[string]any) error {
	var targets []struct{ ID int64 }
	if err := tx.Raw(`SELECT i.id FROM ops_alert_source_incident s JOIN ops_alert_incident i ON i.id=s.incident_id
        WHERE s.source_id=? AND s.source_incident_id=? AND i.kind='CHANNEL_ERROR' AND i.severity='HIGH'
        ORDER BY i.group_key,i.id`, input.SourceID, input.SourceIncidentID).Scan(&targets).Error; err != nil {
		return err
	}
	if len(targets) == 0 {
		var count int64
		if err := tx.Raw("SELECT count(*) FROM ops_alert_source_incident WHERE source_id=? AND source_incident_id=?", input.SourceID, input.SourceIncidentID).Scan(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return apperr.ErrNotFound
		}
		return apperr.New(10001, "只有高等级渠道告警接收恢复通知", 400)
	}
	ids := []string{}
	outcome := "stale"
	for _, target := range targets {
		current := input
		current.IncidentID = opsID(target.ID)
		local := map[string]any{"outcome": "stale"}
		if err := store.recoverIncident(tx, current, local); err != nil {
			return err
		}
		if local["outcome"] != "stale" {
			ids = append(ids, current.IncidentID)
			if outcome != "recovered" {
				outcome = local["outcome"].(string)
			}
		}
	}
	result["incident_ids"], result["outcome"] = ids, outcome
	if len(ids) > 0 {
		result["incident_id"] = ids[0]
	}
	return store.saveReceipt(tx, input, digest, result)
}

func (store *OpsAlertStore) recoverIncident(tx *gorm.DB, input opsWindowInput, result map[string]any) error {
	id, err := opsNumber(input.IncidentID)
	if err != nil {
		return err
	}
	var group struct{ GroupKey *string }
	found := tx.Raw("SELECT group_key FROM ops_alert_incident WHERE id=?", id).Scan(&group)
	if found.Error != nil {
		return found.Error
	}
	if found.RowsAffected == 0 {
		return apperr.ErrNotFound
	}
	if group.GroupKey != nil {
		var locked string
		if err := tx.Raw("SELECT key FROM ops_alert_group WHERE key=? FOR UPDATE", *group.GroupKey).Row().Scan(&locked); err != nil {
			return err
		}
	}
	var current struct{ Kind, Severity, Status, RecoveryStatus string }
	found = tx.Raw("SELECT kind,severity,status,recovery_status FROM ops_alert_incident WHERE id=? FOR UPDATE", id).Scan(&current)
	if found.Error != nil {
		return found.Error
	}
	if current.Kind != "CHANNEL_ERROR" || current.Severity != "HIGH" {
		return apperr.New(10001, "只有高等级渠道告警接收恢复通知", 400)
	}
	if input.SourceIncidentID != "" {
		var latest time.Time
		if err := tx.Raw("SELECT max(observed_at) FROM ops_alert_observation WHERE incident_id=?", id).Row().Scan(&latest); err != nil {
			return err
		}
		if latest.After(input.ObservedAt) {
			result["outcome"] = "stale"
			return nil
		}
	}
	result["incident_id"] = opsID(id)
	if current.RecoveryStatus == "RECOVERED" {
		result["outcome"] = "duplicate"
		return nil
	}
	if err := tx.Exec("UPDATE ops_alert_incident SET recovery_status='RECOVERED',recovered_at=?,pending_count=CASE WHEN status='RESOLVED' THEN 0 ELSE pending_count END WHERE id=?", input.ObservedAt, id).Error; err != nil {
		return err
	}
	action := "收到恢复通知，已恢复，等待人工处理完"
	if current.Status == "RESOLVED" {
		action = "收到恢复通知，已恢复，双条件闭环"
		if err := opsAdvanceClosedWindow(tx, id); err != nil {
			return err
		}
	}
	if err := opsSystemTimeline(tx, id, action); err != nil {
		return err
	}
	result["outcome"] = "recovered"
	return nil
}
