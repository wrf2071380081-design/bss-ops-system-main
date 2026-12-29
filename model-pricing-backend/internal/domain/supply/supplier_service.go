package supply

import (
	"context"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type SupplierService struct {
	work SupplierUnitOfWork
	now  func() time.Time
}

func NewSupplierService(work SupplierUnitOfWork, clock func() time.Time) *SupplierService {
	if clock == nil {
		clock = time.Now
	}
	return &SupplierService{work: work, now: clock}
}
func (s *SupplierService) checkWrite(meta WriteMeta) error {
	if s == nil || s.work == nil {
		return ErrDependencyUnavailable
	}
	if !validID(meta.ActorID) {
		return invalid("actor_id", "expected authenticated staff bigint string")
	}
	if err := validateWriteMetaStorage(meta); err != nil {
		return err
	}
	return nil
}
func validateSupplierDirectory(ctx context.Context, tx SupplierTransaction, actorID, currency string) error {
	active, err := tx.StaffActive(ctx, actorID)
	if err != nil {
		return err
	}
	if !active {
		return ErrForbidden
	}
	enabled, err := tx.CurrencyEnabled(ctx, currency)
	if err != nil {
		return err
	}
	if !enabled {
		return invalid("settlement_currency", "currency is not enabled in the directory")
	}
	return nil
}
func appendSupplierOperation(ctx context.Context, tx SupplierTransaction, before, after *Supplier, meta WriteMeta, action string, now time.Time) error {
	return tx.AppendSupplierOperation(ctx, SupplierOperation{EntityType: "supplier", EntityID: after.ID, Action: action, ActorID: meta.ActorID, Reason: meta.Reason, RequestID: meta.RequestID, Before: before.Clone(), After: after.Clone(), OccurredAt: now.UTC()})
}
func (s *SupplierService) Create(ctx context.Context, meta WriteMeta, data SupplierData) (*Supplier, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	// 新建主体必须选商务主体属性（前端不预选，这里兜底）。
	// 历史数据（000084 之前）允许为空，所以只有「新建」这一个入口强制。
	if SubjectAttributeOf(data.SubjectAttribute) == "" {
		return nil, ErrSubjectAttributeRequired
	}
	// 税率不做后端默认值（2026-12-17）：不传就落 NULL（未登记），
	// 「按地区预填 6%」是前端建档表单的事。理由见 supplier.go 里那段说明。
	//
	// 先归一化再进事务：结算币种是**派生值**（由主体属性决定），前端已不再上送。
	// 若直接拿原始入参去查币种目录，空币种会被判「目录里没有这个币种」，
	// 表现成「字段校验失败：settlement_currency」——明明错在"没推导"，却报在币种字段上。
	canonical, err := canonicalSupplierData(data)
	if err != nil {
		return nil, err
	}
	data = canonical
	var result *Supplier
	err = s.work.Within(ctx, func(tx SupplierTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		if err := validateSupplierDirectory(ctx, tx, meta.ActorID, data.SettlementCurrency); err != nil {
			return err
		}
		id, err := tx.NextID(ctx)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		created, err := NewSupplier(id, meta.ActorID, data, now)
		if err != nil {
			return err
		}
		if err := tx.CreateSupplier(ctx, created.Clone()); err != nil {
			return err
		}
		if err := tx.CreateSupplierAssignment(ctx, created.ID, meta.ActorID, meta.ActorID, now); err != nil {
			return err
		}
		if err := appendSupplierOperation(ctx, tx, nil, created, meta, "CREATE", now); err != nil {
			return err
		}
		result = created.Clone()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateTaxRate 只维护税率（需求 10 §4.3，与客户侧对称）。
//
// 为什么不复用 Update：Update 收整份 SupplierData，调用方少传一个字段就等于清空它，
// 「只改税率」这件事在整表单语义下表达不出来；税率还需要「留空=未登记」与
// 「明确 0%」两种可区分的入参，string 表达不了「传了 null」。
//
// 校验/授权/审计仍走同一条链：canonicalSupplierData 是唯一校验实现，
// 归属/维护授权判据与 Update 一致，审计用同一套 AppendSupplierOperation（before/after 双快照）。
func (s *SupplierService) UpdateTaxRate(ctx context.Context, meta WriteMeta, id string, expected uint64, rawRate *string) (*SupplierTaxRateResult, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(id) {
		return nil, invalid("id", "expected positive bigint string")
	}
	rate, err := normalizeSupplierTaxRate(rawRate)
	if err != nil {
		return nil, err
	}
	var result *SupplierTaxRateResult
	err = s.work.Within(ctx, func(tx SupplierTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		current, err := tx.SupplierForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrNotFound
		}
		if current.ID != id || current.Revision > math.MaxInt64 || (current.Status != "ACTIVE" && current.Status != "FROZEN") {
			return ErrReadContract
		}
		// 授权口径与 Update 完全一致：归属采购人本人，或上层判定具备 M3:E 维护授权。
		if current.Revision == 0 || !validID(current.BuyerID) {
			if !meta.CanMaintain {
				return ErrReadContract
			}
		}
		if current.BuyerID != meta.ActorID && !meta.CanMaintain {
			return ErrForbidden
		}
		baseline := current.Revision == 0 || !validID(current.BuyerID)
		if baseline {
			if expected != 0 {
				return ErrRevisionConflict
			}
		} else if expected == 0 || expected != current.Revision {
			return ErrRevisionConflict
		}
		next := current.Clone()
		next.Data.TaxRate = rate
		canonical, err := canonicalSupplierData(next.Data)
		if err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		action := "UPDATE_NOOP"
		if !reflect.DeepEqual(current.Data, canonical) {
			if current.Revision == math.MaxInt64 {
				return ErrRevisionConflict
			}
			next.Data = canonical
			if baseline {
				next.Revision = 1
				action = "BASELINE"
			} else {
				next.Revision++
				action = "UPDATE"
			}
			next.UpdatedAt = now
			if err := tx.UpdateSupplier(ctx, next.Clone(), expected); err != nil {
				return err
			}
		} else if baseline {
			// 断链且税率没变：无事可做，不写 rev=0 的非法快照。
			result = &SupplierTaxRateResult{TaxRate: next.Data.TaxRate}
			return nil
		}
		if err := appendSupplierOperation(ctx, tx, current, next, meta, action, now); err != nil {
			return err
		}
		// 留痕取刚写下的那条审计（同一事务内可见），不回 updated_at——
		// 那次更新可能来自别处的资料修改，会张冠李戴。
		by, at, err := tx.LastOperationActor(ctx, id, action)
		if err != nil {
			return err
		}
		result = &SupplierTaxRateResult{TaxRate: next.Data.TaxRate, Meta: SupplierTaxRateMeta{By: by, At: at.UTC()}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// normalizeSupplierTaxRate 归一化税率入参：nil = 清空（未登记）；否则 (0,1] 区间、
// 最多 4 位小数，统一按 string 回写（库里是 numeric(6,4)，禁 float）。
func normalizeSupplierTaxRate(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" {
		return nil, invalid("tax_rate", "expected a ratio between 0 and 1 with at most 4 decimals")
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil || parsed.IsNegative() || parsed.GreaterThan(decimal.NewFromInt(1)) || parsed.Exponent() < -4 {
		return nil, invalid("tax_rate", "expected a ratio between 0 and 1 with at most 4 decimals")
	}
	fixed := parsed.StringFixed(4)
	return &fixed, nil
}

// ChangeBuyer 变更归属采购人（v2 任务 06）。
//
// assignment_log 是只追加的流水：变更 = 追加一条 (old_staff_id, new_staff_id)，
// 最新归属永远按 ORDER BY id DESC 读，绝不 UPDATE 历史行。
// 归属不在 supplier 表上，所以这里只推进 revision + updated_at 并写一条审计快照，
// 让 audit_status 能重新对齐（自助注册的档案 revision=0，用 BASELINE 动作起链）。
func (s *SupplierService) ChangeBuyer(ctx context.Context, meta WriteMeta, id, staffID string) (*Supplier, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(id) {
		return nil, invalid("id", "expected positive bigint string")
	}
	if !validID(staffID) {
		return nil, invalid("staff_id", "expected positive bigint string")
	}
	var result *Supplier
	err := s.work.Within(ctx, func(tx SupplierTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		current, err := tx.SupplierForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrNotFound
		}
		if current.Status != "ACTIVE" && current.Status != "FROZEN" {
			return ErrReadContract
		}
		// 目标必须是启用中的内部员工（离职/停用的人不该被派活）。
		active, err := tx.StaffActive(ctx, staffID)
		if err != nil {
			return err
		}
		if !active {
			return invalid("staff_id", "expected an active staff")
		}
		latest, err := tx.CurrentBuyer(ctx, id)
		if err != nil {
			return err
		}
		// 值未变不写归属流水（与「值未变不建版」同口径）：不追加 assignment_log、
		// 不推进修订号。但存储层要求「每个供应商事务都必须留一条审计」，
		// 所以这里补一条 UPDATE_NOOP（既有动作），它对档案没有任何副作用。
		if latest == staffID {
			now := s.now().UTC().Truncate(time.Microsecond)
			if err := appendSupplierOperation(ctx, tx, current, current, meta, "UPDATE_NOOP", now); err != nil {
				return err
			}
			result = current.Clone()
			return nil
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		if err := tx.AppendBuyerAssignment(ctx, id, latest, staffID, meta.ActorID, now); err != nil {
			return err
		}
		updated := current.Clone()
		updated.BuyerID = staffID
		updated.Revision = current.Revision + 1
		updated.UpdatedAt = now
		// AuditStatus 是读取时算出来的结论，落库前必须清空。
		updated.AuditStatus = ""
		if err := tx.AdvanceSupplierRevision(ctx, updated, current.Revision, meta.ActorID); err != nil {
			return err
		}
		action := "UPDATE"
		if current.Revision == 0 {
			// 链不可信（自助注册）的档案从 rev 1 重新起算，动作语义是 BASELINE。
			action = "BASELINE"
		}
		if err := appendSupplierOperation(ctx, tx, current, updated, meta, action, now); err != nil {
			return err
		}
		result = updated.Clone()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *SupplierService) Update(ctx context.Context, meta WriteMeta, id string, expected uint64, data SupplierData) (*Supplier, error) {
	return s.update(ctx, meta, id, expected, data, false, nil)
}

// UpdateProfile uses the internal profile contract and keeps the legacy business
// region and supplier-owned contacts from the same locked row.
func (s *SupplierService) UpdateProfile(ctx context.Context, meta WriteMeta, id string, expected uint64, data SupplierData, registrationCountry *string) (*Supplier, error) {
	return s.update(ctx, meta, id, expected, data, true, registrationCountry)
}

func (s *SupplierService) update(ctx context.Context, meta WriteMeta, id string, expected uint64, data SupplierData, profileEdit bool, registrationCountry *string) (*Supplier, error) {
	if err := s.checkWrite(meta); err != nil {
		return nil, err
	}
	if !validID(id) {
		return nil, invalid("id", "expected positive bigint string")
	}
	var result *Supplier
	err := s.work.Within(ctx, func(tx SupplierTransaction) error {
		if tx == nil {
			return ErrDependencyUnavailable
		}
		current, err := tx.SupplierForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrNotFound
		}
		// 审计链不可信（Revision==0 或没有归属采购人）的档案：允许持 M3:E 的内部人员
		// 直接维护，并在保存时重建一条基线流水（BASELINE）。这类档案的典型来源是
		// 供应商自助注册——注册那一刻既没有内部员工能当归属人，也还没有任何业务流水。
		// 2026-11-23 业务明确：内部不做这么细的权限区分，缺历史不该把人挡在编辑入口外。
		baseline := current.Revision == 0 || !validID(current.BuyerID)
		if baseline && !meta.CanMaintain {
			return ErrReadContract
		}
		if current.ID != id || current.Revision > math.MaxInt64 || (current.Status != "ACTIVE" && current.Status != "FROZEN") {
			return ErrReadContract
		}
		// 归属采购人本人，或上层已判定其具备 M3:E 维护授权（WriteMeta.CanMaintain）。
		if current.BuyerID != meta.ActorID && !meta.CanMaintain {
			return ErrForbidden
		}
		// 断链档案没有可信修订号，改用「必须显式传 0」表达「我知道这条链是断的」；
		// 完整的档案仍按原口径做乐观锁。
		if baseline {
			if expected != 0 {
				return ErrRevisionConflict
			}
		} else if expected == 0 || expected != current.Revision {
			return ErrRevisionConflict
		}
		data.RegistrationCountry = current.Data.RegistrationCountry
		if profileEdit {
			data.Region = current.Data.Region
			data.SubjectAttribute = current.Data.SubjectAttribute
			data.SettlementCurrency = current.Data.SettlementCurrency
			data.TaxRate = current.Data.TaxRate
			data.Contact, data.Phone = current.Data.Contact, current.Data.Phone
			data.ContactTitle, data.ContactEmail = current.Data.ContactTitle, current.Data.ContactEmail
			if registrationCountry != nil {
				data.RegistrationCountry = NormalizeRegistrationCountry(*registrationCountry)
				if data.RegistrationCountry == "" && strings.TrimSpace(*registrationCountry) != "" {
					return invalid("registration_country", "expected a valid registration country or territory")
				}
			}
		}
		canonical, err := canonicalSupplierData(data)
		if err != nil {
			return err
		}
		if err := validateSupplierDirectory(ctx, tx, meta.ActorID, canonical.SettlementCurrency); err != nil {
			return err
		}
		if canonical.Region != current.Data.Region {
			usage, err := tx.SupplierUsage(ctx, id)
			if err != nil {
				return err
			}
			if usage.LocksRegion() {
				return ErrSupplierRegionLocked
			}
		}
		next := current.Clone()
		now := s.now().UTC().Truncate(time.Microsecond)
		action := "UPDATE_NOOP"
		if !reflect.DeepEqual(current.Data, canonical) {
			if current.Revision == math.MaxInt64 {
				return ErrRevisionConflict
			}
			next.Data = canonical
			// 0.4.5 需求 3.2：曾用名退出维护、自动积累、展示、搜索和匹配；
			// 更名记录保留在 operation_log，不再向 supplier_alias 积累。
			next.Aliases = nil
			if baseline {
				// 断链档案：用 rev=1 的 BASELINE 重建基线（verify 只接受 BASELINE rev>=1，
				// 而 UPDATE 要求 rev>=2，这里没有可比的前序版本）。
				next.Revision = 1
				action = "BASELINE"
			} else {
				next.Revision++
				action = "UPDATE"
			}
			next.UpdatedAt = now
			if err := tx.UpdateSupplier(ctx, next.Clone(), expected); err != nil {
				return err
			}
		} else if baseline {
			// 断链且内容没变：无事可做。这里不写流水——rev=0 的 NOOP 快照不合法，
			// 写进去只会把档案钉得更死。
			result = current.Clone()
			return nil
		}
		if err := appendSupplierOperation(ctx, tx, current, next, meta, action, now); err != nil {
			return err
		}
		result = next.Clone()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
