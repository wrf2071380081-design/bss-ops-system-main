package api

import (
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

const opsBindingCustomerNameSQL = "b.customer_name"
const opsBindingBody = `(to_jsonb(b) || jsonb_build_object('username',` + opsBindingUsernameSQL + `,'id',b.id::text,'ops_staff_id',b.ops_staff_id::text,'customer_profile_id',b.customer_profile_id::text,'ownership_customer_id',b.ownership_customer_id::text,'owner_name',coalesce(s.name,''),'customer_responsibles',` + opsCustomerResponsiblesSQL + `,'customer_name',` + opsBindingCustomerNameSQL + `))::text AS body `

type opsBindingPlatform struct {
	ID   string `json:"platform_id"`
	Name string `json:"platform_name"`
}

func opsBindingPlatforms(database *gorm.DB) ([]opsBindingPlatform, error) {
	rows := []opsBindingPlatform{}
	err := database.Raw(`SELECT p.platform_id AS id,coalesce((SELECT i.platform FROM ops_alert_incident i WHERE i.snapshot->>'platform_id'=p.platform_id ORDER BY i.id DESC LIMIT 1),p.platform_id) AS name
 FROM (SELECT snapshot->>'platform_id' AS platform_id FROM ops_alert_incident UNION SELECT platform_id FROM ops_owner_binding) p
 WHERE coalesce(trim(p.platform_id),'')<>'' ORDER BY name,id`).Scan(&rows).Error
	return rows, err
}

func opsResolveBindingPlatform(database *gorm.DB, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsFunc(value, unicode.IsControl) {
		return "", apperr.ErrInvalidParams
	}
	platforms, err := opsBindingPlatforms(database)
	if err != nil {
		return "", err
	}
	for _, platform := range platforms {
		if platform.ID == value {
			return value, nil
		}
	}
	matched := ""
	for _, platform := range platforms {
		if platform.Name == value {
			if matched != "" && matched != platform.ID {
				return "", apperr.New(10001, "平台名称对应多个标识，请选择准确的平台", 400)
			}
			matched = platform.ID
		}
	}
	if matched != "" {
		return matched, nil
	}
	return value, nil
}

func opsBindingFilter(c *gin.Context) (string, []any, error) {
	where := " FROM ops_owner_binding b LEFT JOIN internal_staff s ON s.id=b.ops_staff_id LEFT JOIN customer_profile cp ON cp.id=b.customer_profile_id LEFT JOIN legal_subject ls ON ls.id=cp.subject_id WHERE true"
	args := []any{}
	if platform := strings.TrimSpace(c.Query("platform_id")); platform != "" {
		where += " AND b.platform_id=?"
		args = append(args, platform)
	}
	uid, err := opsBindingQueryIdentity(c)
	if err != nil {
		return "", nil, err
	}
	if uid != "" {
		where += " AND b.external_user_id=?"
		args = append(args, uid)
	}
	if staff := c.Query("ops_staff_id"); staff != "" {
		id, err := opsNumber(staff)
		if err != nil {
			return "", nil, err
		}
		where += " AND (b.ops_staff_id=? OR EXISTS(SELECT 1 FROM ops_owner_customer_responsible cr WHERE cr.customer_id=b.ownership_customer_id AND cr.staff_id=?))"
		args = append(args, id, id)
	}
	for _, filter := range []struct{ Query, SQL string }{{"customer_name", opsBindingCustomerNameSQL}, {"customer_tag", "b.customer_tag"}} {
		if value := strings.TrimSpace(c.Query(filter.Query)); value != "" {
			where += " AND " + filter.SQL + " ILIKE ?"
			args = append(args, "%"+value+"%")
		}
	}
	if value := strings.TrimSpace(c.Query("q")); value != "" {
		where += " AND concat_ws(' ',b.platform_id,b.external_user_id,s.name," + opsBindingCustomerNameSQL + ",b.owner_phone,b.wecom_account,b.customer_tag,b.remark) ILIKE ?"
		args = append(args, "%"+value+"%")
	}
	return where, args, nil
}

func (store *OpsAlertStore) deleteBinding(c *gin.Context) {
	id, err := opsNumber(c.Param("id"))
	if err != nil {
		opsError(c, err)
		return
	}
	if err := store.database(c).Transaction(func(tx *gorm.DB) error {
		if err := opsOwnershipLock(tx); err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM ops_owner_binding WHERE id=?", id).Error; err != nil {
			return err
		}
		return opsPruneCustomerResponsibles(tx)
	}); err != nil {
		opsError(c, err)
		return
	}
	result := gin.H{"id": opsID(id), "deleted": true}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}
