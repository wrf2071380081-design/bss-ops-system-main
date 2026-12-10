package api

import (
	"strings"
	"unicode"

	"gorm.io/gorm"
	"model_bss/pkg/apperr"
)

const opsCustomerResponsiblesSQL = `coalesce((SELECT jsonb_agg(jsonb_build_object('staff_id',r.staff_id::text,'name',cs.name,'phone',r.phone,'wecom_account',r.wecom_account) ORDER BY r.staff_id) FROM ops_owner_customer_responsible r JOIN internal_staff cs ON cs.id=r.staff_id WHERE r.customer_id=b.ownership_customer_id),'[]'::jsonb)`

func opsOptionalBindingIdentity(uid string, username *string) (string, error) {
	if strings.TrimSpace(uid) == "" && (username == nil || strings.TrimSpace(*username) == "") {
		return "", nil
	}
	return opsBindingIdentity(uid, username)
}

func opsOwnershipLock(tx *gorm.DB) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext('ops-owner-maintenance'))").Error
}

func opsPruneCustomerResponsibles(tx *gorm.DB) error {
	return tx.Exec(`DELETE FROM ops_owner_customer_responsible r WHERE NOT EXISTS
 (SELECT 1 FROM ops_owner_binding b WHERE b.ownership_customer_id=r.customer_id AND b.ops_staff_id=r.staff_id)`).Error
}

func opsSaveCustomerBinding(tx *gorm.DB, row opsBindingImportRow, actor int64) (int64, error) {
	conflict := apperr.New(10005, "归属已变更或目标归属已存在，请刷新后重试", 409)
	if row.Revision < 0 {
		return 0, apperr.ErrInvalidParams
	}
	row.Platform, row.UID, row.Name = strings.TrimSpace(row.Platform), strings.TrimSpace(row.UID), strings.TrimSpace(row.Name)
	row.Phone, row.Wecom = strings.TrimSpace(row.Phone), strings.TrimSpace(row.Wecom)
	for _, value := range []string{row.Platform, row.UID, row.Name, row.Phone, row.Wecom} {
		if strings.ContainsFunc(value, unicode.IsControl) {
			return 0, apperr.ErrInvalidParams
		}
	}
	var staff any
	if row.Staff != "" {
		value, err := opsNumber(row.Staff)
		if err != nil {
			return 0, err
		}
		if _, err := opsActor(tx, value); err != nil {
			return 0, err
		}
		staff = value
	}
	if err := opsOwnershipLock(tx); err != nil {
		return 0, err
	}
	var customerID any
	if row.Name != "" {
		var id int64
		if err := tx.Raw("INSERT INTO ops_owner_customer(name) VALUES (?) ON CONFLICT(name) DO UPDATE SET name=excluded.name RETURNING id", row.Name).Scan(&id).Error; err != nil {
			return 0, err
		}
		customerID = id
	}
	type record struct {
		ID                                                            int64
		Platform, UID, Staff, Name, CustomerTag, Remark, Phone, Wecom string
		Customer                                                      *string
		Revision                                                      int
		CustomerBased                                                 bool
	}
	var existing []record
	query := `SELECT id,platform_id AS platform,external_user_id AS uid,coalesce(ops_staff_id::text,'') AS staff,customer_profile_id::text AS customer,customer_name AS name,customer_tag,remark,owner_phone AS phone,wecom_account AS wecom,revision,customer_based FROM ops_owner_binding WHERE `
	args := []any{}
	if row.ID != "" {
		id, err := opsNumber(row.ID)
		if err != nil {
			return 0, err
		}
		query += "id=?"
		args = append(args, id)
	} else if !row.Simple && row.Revision > 0 {
		query += "platform_id=? AND external_user_id=? AND revision=?"
		args = append(args, row.Platform, row.UID, row.Revision)
	} else {
		query += "platform_id=? AND external_user_id=? AND ops_staff_id IS NOT DISTINCT FROM ?::bigint AND ownership_customer_id IS NOT DISTINCT FROM ?::bigint"
		args = append(args, row.Platform, row.UID, staff, customerID)
		if (row.Platform == "" || row.UID == "") && (customerID == nil || staff == nil) {
			query += " AND owner_phone=? AND wecom_account=? AND customer_tag=? AND remark=?"
			args = append(args, row.Phone, row.Wecom, row.CustomerTag, row.Remark)
		}
	}
	if err := tx.Raw(query+" FOR UPDATE", args...).Scan(&existing).Error; err != nil {
		return 0, err
	}
	if len(existing) > 1 || len(existing) == 0 && (row.ID != "" || row.Revision > 0) {
		return 0, conflict
	}
	if len(existing) == 0 && customerID != nil && staff != nil {
		var contact struct{ Phone, Wecom string }
		if err := tx.Raw("SELECT phone,wecom_account AS wecom FROM ops_owner_customer_responsible WHERE customer_id=? AND staff_id=?", customerID, staff).Scan(&contact).Error; err != nil {
			return 0, err
		}
		if row.Phone == "" {
			row.Phone = contact.Phone
		}
		if row.Wecom == "" {
			row.Wecom = contact.Wecom
		}
	}
	var id int64
	if len(existing) == 1 {
		current := existing[0]
		if row.Revision > 0 && row.Revision != current.Revision {
			return 0, conflict
		}
		if row.Simple && row.Customer == nil {
			row.Customer = current.Customer
		}
		sameCustomer := row.Customer == nil && current.Customer == nil || row.Customer != nil && current.Customer != nil && *row.Customer == *current.Customer
		if row.Simple && current.CustomerBased && current.Platform == row.Platform && current.UID == row.UID && current.Staff == row.Staff && current.Name == row.Name && current.CustomerTag == row.CustomerTag && current.Remark == row.Remark && current.Phone == row.Phone && current.Wecom == row.Wecom && sameCustomer {
			return current.ID, nil
		}
		var target int64
		if row.Platform != "" && row.UID != "" || customerID != nil && staff != nil {
			if err := tx.Raw("SELECT id FROM ops_owner_binding WHERE platform_id=? AND external_user_id=? AND ops_staff_id IS NOT DISTINCT FROM ?::bigint AND ownership_customer_id IS NOT DISTINCT FROM ?::bigint AND id<>?", row.Platform, row.UID, staff, customerID, current.ID).Scan(&target).Error; err != nil {
				return 0, err
			}
		}
		if target != 0 {
			return 0, conflict
		}
		result := tx.Exec(`UPDATE ops_owner_binding SET platform_id=?,external_user_id=?,ops_staff_id=?,customer_profile_id=?,customer_name=?,customer_tag=?,remark=?,ownership_customer_id=?,owner_phone=?,wecom_account=?,customer_based=?,updated_by=?,updated_at=now(),revision=revision+1 WHERE id=? AND revision=?`, row.Platform, row.UID, staff, row.Customer, row.Name, row.CustomerTag, row.Remark, customerID, row.Phone, row.Wecom, row.Simple || current.CustomerBased, actor, current.ID, current.Revision)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected != 1 {
			return 0, conflict
		}
		id = current.ID
	} else {
		if err := tx.Raw(`INSERT INTO ops_owner_binding(platform_id,external_user_id,ops_staff_id,customer_profile_id,customer_name,customer_tag,remark,ownership_customer_id,owner_phone,wecom_account,customer_based,updated_by) VALUES (?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, row.Platform, row.UID, staff, row.Customer, row.Name, row.CustomerTag, row.Remark, customerID, row.Phone, row.Wecom, row.Simple, actor).Scan(&id).Error; err != nil {
			return 0, err
		}
	}
	if customerID != nil && staff != nil {
		if err := tx.Exec(`INSERT INTO ops_owner_customer_responsible(customer_id,staff_id,phone,wecom_account,updated_by) VALUES (?,?,?,?,?) ON CONFLICT(customer_id,staff_id) DO UPDATE SET phone=excluded.phone,wecom_account=excluded.wecom_account,updated_by=excluded.updated_by,updated_at=now()`, customerID, staff, row.Phone, row.Wecom, actor).Error; err != nil {
			return 0, err
		}
		if err := tx.Exec(`UPDATE ops_owner_binding SET owner_phone=?,wecom_account=?,revision=revision+1,updated_by=?,updated_at=now() WHERE ownership_customer_id=? AND ops_staff_id=? AND id<>? AND (owner_phone<>? OR wecom_account<>?)`, row.Phone, row.Wecom, actor, customerID, staff, id, row.Phone, row.Wecom).Error; err != nil {
			return 0, err
		}
	}
	return id, opsPruneCustomerResponsibles(tx)
}
