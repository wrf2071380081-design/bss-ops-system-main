package api

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/pkg/apperr"
)

const opsBindingUsernameSQL = "CASE WHEN b.external_user_id LIKE 'username:%' THEN substring(b.external_user_id from 10) ELSE NULL END"

func opsBindingIdentity(uid string, username *string) (string, error) {
	uid = strings.TrimSpace(uid)
	if username != nil {
		value := strings.TrimSpace(*username)
		if value == "" || strings.ContainsFunc(value, unicode.IsControl) {
			return "", apperr.ErrInvalidParams
		}
		if uid == "" {
			uid = "username:" + value
		}
	}
	if uid == "" || uid == "username:" || strings.ContainsFunc(uid, unicode.IsControl) {
		return "", apperr.ErrInvalidParams
	}
	return uid, nil
}

func opsBindingUsername(uid string) *string {
	if !strings.HasPrefix(uid, "username:") {
		return nil
	}
	value := strings.TrimPrefix(uid, "username:")
	return &value
}

func opsBindingQueryIdentity(c *gin.Context) (string, error) {
	uid := c.Query("external_user_id")
	if values, exists := c.Request.URL.Query()["username"]; exists {
		username := ""
		if len(values) > 0 {
			username = values[0]
		}
		return opsBindingIdentity(uid, &username)
	}
	if uid == "" {
		return "", nil
	}
	return opsBindingIdentity(uid, nil)
}

type opsCustomerOption struct {
	ID   string `json:"customer_profile_id"`
	Name string `json:"name"`
}

func opsCustomerOptions(database *gorm.DB) ([]opsCustomerOption, error) {
	rows := []opsCustomerOption{}
	err := database.Raw("SELECT cp.id::text AS id,ls.legal_name AS name FROM customer_profile cp JOIN legal_subject ls ON ls.id=cp.subject_id ORDER BY ls.legal_name,cp.id").Scan(&rows).Error
	return rows, err
}

type opsOwnerLink struct {
	UID      string  `json:"external_user_id"`
	Customer *string `json:"customer_profile_id"`
	Name     string  `json:"customer_name"`
	Staff    *int64  `json:"-"`
	Owner    string  `json:"owner_name"`
	Status   string  `json:"-"`
}

func opsMatchOwner(tx *gorm.DB, id int64, input opsWindowInput, created bool) error {
	if input.Kind != "CHANNEL_ERROR" || input.Severity != "HIGH" {
		return nil
	}
	var current struct {
		Owner  *int64
		Reason string
	}
	if err := tx.Raw("SELECT owner_staff_id AS owner,coalesce(snapshot->>'assignment_reason','') AS reason FROM ops_alert_incident WHERE id=?", id).Scan(&current).Error; err != nil {
		return err
	}
	if current.Owner != nil {
		return nil
	}
	uids := make([]string, 0, len(input.Users))
	for _, user := range input.Users {
		uids = append(uids, user.ID)
	}
	links := []opsOwnerLink{}
	if err := tx.Raw(`SELECT b.external_user_id AS uid,b.customer_profile_id::text AS customer,coalesce(ls.legal_name,'') AS name,b.ops_staff_id AS staff,s.name AS owner,s.status
		FROM ops_owner_binding b JOIN internal_staff s ON s.id=b.ops_staff_id
		LEFT JOIN customer_profile cp ON cp.id=b.customer_profile_id LEFT JOIN legal_subject ls ON ls.id=cp.subject_id
		WHERE b.platform_id=? AND b.external_user_id IN ? ORDER BY b.external_user_id`, input.PlatformID, uids).Scan(&links).Error; err != nil {
		return err
	}
	reason, status := "全部受影响用户对应同一有效运营，自动分派", "AUTO_ASSIGNED"
	var owner *int64
	if len(links) != len(uids) || len(links) == 0 {
		reason = "部分平台用户尚未登记运营归属，请补充归属"
	} else {
		owner = links[0].Staff
		for _, link := range links {
			if link.Status != "ACTIVE" {
				reason = "归属运营已停用，请调整归属"
				owner = nil
				break
			}
			if owner == nil || link.Staff == nil || *owner != *link.Staff {
				reason = "受影响用户分属不同运营，请指定唯一负责人"
				owner = nil
				break
			}
		}
	}
	if owner == nil {
		status = "UNASSIGNED"
	}
	metadata, err := json.Marshal(map[string]any{"assignment_status": status, "assignment_reason": reason, "customer_links": links})
	if err != nil {
		return err
	}
	increment := 0
	if !created && owner != nil {
		increment = 1
	}
	if err := tx.Exec("UPDATE ops_alert_incident SET owner_staff_id=?,snapshot=snapshot||?::jsonb,workflow_revision=workflow_revision+? WHERE id=? AND owner_staff_id IS NULL", owner, string(metadata), increment, id).Error; err != nil {
		return err
	}
	if created || current.Reason != reason || owner != nil {
		return tx.Exec("INSERT INTO ops_alert_timeline(incident_id,actor_name,action) VALUES (?,'BSS 系统',?)", id, "运营归属匹配："+reason).Error
	}
	return nil
}
