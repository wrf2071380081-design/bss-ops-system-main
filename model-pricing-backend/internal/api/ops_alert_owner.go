package api

import (
	"encoding/json"
	"fmt"
	"sort"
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
	UID                 string  `json:"external_user_id"`
	Customer            *string `json:"customer_profile_id"`
	Name                string  `json:"customer_name"`
	Staff               *int64  `json:"-"`
	Owner               string  `json:"owner_name"`
	Status              string  `json:"-"`
	Phone               string  `json:"owner_phone"`
	Wecom               string  `json:"wecom_account"`
	OwnershipCustomerID *string `json:"ownership_customer_id"`
}

func opsMatchOwner(tx *gorm.DB, id int64, input opsWindowInput, created bool) error {
	if input.Kind != "CHANNEL_ERROR" || input.Severity != "HIGH" {
		return nil
	}
	var current struct {
		Owner  *int64
		Reason string
		Owners string
	}
	if err := tx.Raw("SELECT owner_staff_id AS owner,coalesce(snapshot->>'assignment_reason','') AS reason,coalesce(snapshot->'owners','[]'::jsonb)::text AS owners FROM ops_alert_incident WHERE id=?", id).Scan(&current).Error; err != nil {
		return err
	}
	var assigned []json.RawMessage
	if err := json.Unmarshal([]byte(current.Owners), &assigned); err != nil {
		return err
	}
	if current.Owner != nil || len(assigned) > 0 {
		return nil
	}
	uids := make([]string, 0, len(input.Users))
	for _, user := range input.Users {
		uids = append(uids, user.ID)
	}
	links := []opsOwnerLink{}
	if err := tx.Raw(`SELECT DISTINCT b.external_user_id AS uid,b.customer_profile_id::text AS customer,b.customer_name AS name,
 coalesce(r.staff_id,CASE WHEN NOT b.customer_based THEN b.ops_staff_id END) AS staff,s.name AS owner,s.status,
 coalesce(r.phone,b.owner_phone) AS phone,coalesce(r.wecom_account,b.wecom_account) AS wecom,b.ownership_customer_id::text AS ownership_customer_id
 FROM ops_owner_binding b
 LEFT JOIN ops_owner_customer_responsible r ON r.customer_id=b.ownership_customer_id
 LEFT JOIN internal_staff s ON s.id=coalesce(r.staff_id,CASE WHEN NOT b.customer_based THEN b.ops_staff_id END)
 WHERE b.platform_id=? AND b.external_user_id IN ? ORDER BY uid,staff`, input.PlatformID, uids).Scan(&links).Error; err != nil {
		return err
	}
	reason, status := "受影响用户已通过客户归属匹配责任人，自动关联", "AUTO_ASSIGNED"
	var owner *int64
	type matchedOwner struct {
		StaffID string `json:"staff_id"`
		Name    string `json:"name"`
		Phone   string `json:"phone"`
		Wecom   string `json:"wecom_account"`
	}
	matched := map[int64]string{}
	contacts := map[int64]opsOwnerLink{}
	covered := map[string]bool{}
	bound := map[string]bool{}
	for _, link := range links {
		bound[link.UID] = true
		if link.Status == "ACTIVE" && link.Staff != nil {
			covered[link.UID] = true
			matched[*link.Staff] = link.Owner
			contacts[*link.Staff] = link
		}
	}
	for _, uid := range uids {
		if !covered[uid] {
			status = "UNASSIGNED"
			reason = "部分用户尚未关联客户或客户责任人，请补充归属"
			if bound[uid] {
				reason = "客户尚无有效责任人，请调整归属"
			}
			break
		}
	}
	owners := []matchedOwner{}
	staffIDs := []string{}
	if status == "AUTO_ASSIGNED" && len(matched) > 0 {
		ids := make([]int64, 0, len(matched))
		for staff := range matched {
			ids = append(ids, staff)
		}
		sort.Slice(ids, func(first, second int) bool { return ids[first] < ids[second] })
		for _, staff := range ids {
			owners = append(owners, matchedOwner{StaffID: opsID(staff), Name: matched[staff], Phone: contacts[staff].Phone, Wecom: contacts[staff].Wecom})
			staffIDs = append(staffIDs, opsID(staff))
		}
		if len(ids) == 1 {
			owner = &ids[0]
		} else {
			reason = fmt.Sprintf("受影响用户已通过客户归属匹配%d名责任人，自动关联", len(ids))
		}
	} else {
		status = "UNASSIGNED"
	}
	metadata, err := json.Marshal(map[string]any{"assignment_status": status, "assignment_reason": reason, "customer_links": links, "owners": owners, "owner_staff_ids": staffIDs})
	if err != nil {
		return err
	}
	increment := 0
	if !created && len(owners) > 0 {
		increment = 1
	}
	if err := tx.Exec("UPDATE ops_alert_incident SET owner_staff_id=?,snapshot=snapshot||?::jsonb,workflow_revision=workflow_revision+? WHERE id=? AND owner_staff_id IS NULL", owner, string(metadata), increment, id).Error; err != nil {
		return err
	}
	if created || current.Reason != reason || len(owners) > 0 {
		return tx.Exec("INSERT INTO ops_alert_timeline(incident_id,actor_name,action) VALUES (?,'BSS 系统',?)", id, "运营归属匹配："+reason).Error
	}
	return nil
}
