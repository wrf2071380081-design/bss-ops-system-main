package supplypg

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"model_bss/internal/domain/supply"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type AdmissionOutboxEntry struct {
	EventType, ActorID, RequestID string
	Payload                       json.RawMessage
	OccurredAt                    time.Time
}
type AdmissionOutboxWriter func(context.Context, *sql.Tx, AdmissionOutboxEntry) (string, error)
type ResourceAdmissionHooks struct {
	Proof                      AdmissionProofLoader
	Report                     ResourceReportRefLoader
	CompleteRow                func(context.Context, *sql.Tx, supply.ResourceAdmissionEffect) error
	Outbox                     AdmissionOutboxWriter
	InternalConnectivityPassed func(context.Context, *sql.Tx, string) (bool, error)
	PreparedAccessLine         func(context.Context, *sql.Tx, *supply.Resource) (*PreparedAccessLine, error)
	// BusinessBasisGate 打开「完成技术办理前必须有现行合同或有效授信」（规则 14）。
	// 默认 false：演示环境 0 条 ACTIVE 合同，默认打开会把整条接入链路卡死
	// （见 config.Features.TechnicalAdmissionBusinessPrecondition 的说明）。
	BusinessBasisGate bool
}
type ResourceAdmissionWork struct {
	state   *ResourceStateStore
	configs *FormalConfigStore
	resolve ModelTxResolver
	hooks   ResourceAdmissionHooks
}

func (s *ResourceStateStore) HasPassedInternalConnectivity(ctx context.Context, tx *sql.Tx, resourceID string) (bool, error) {
	var passed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM `+s.table("test_report")+` report
		JOIN `+s.table("test_job")+` job ON job.id=report.test_job_id AND job.resource_id=report.resource_id
		WHERE report.resource_id=$1 AND report.source='INTERNAL' AND report.connection_passed IS TRUE
		  AND job.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'
		  AND job.status='SUCCEEDED' AND job.category IN ('baseline','comprehensive','protocolprobe')
	)`, resourceID).Scan(&passed)
	return passed, err
}

var _ supply.ResourceAdmissionUnitOfWork = (*ResourceAdmissionWork)(nil)

func NewResourceAdmissionWork(state *ResourceStateStore, configs *FormalConfigStore, resolve ModelTxResolver, hooks ResourceAdmissionHooks) *ResourceAdmissionWork {
	return &ResourceAdmissionWork{state, configs, resolve, hooks}
}
func (w *ResourceAdmissionWork) WithinAdmission(ctx context.Context, run func(supply.ResourceAdmissionTransaction) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w == nil || w.state == nil || w.state.log == nil || w.configs == nil || w.state.schema != w.configs.schema || w.resolve == nil || w.hooks.Proof == nil || w.hooks.Report == nil || w.hooks.CompleteRow == nil || w.hooks.Outbox == nil || run == nil {
		return supply.ErrDependencyUnavailable
	}
	tx, err := w.resolve(ctx)
	if err != nil {
		return err
	}
	if tx == nil {
		return supply.ErrDependencyUnavailable
	}
	t := &resourceAdmissionTransaction{work: w, tx: tx}
	if err := run(t); err != nil {
		return err
	}
	if !t.completed {
		return supply.ErrReadContract
	}
	return nil
}

type resourceAdmissionTransaction struct {
	work           *ResourceAdmissionWork
	tx             *sql.Tx
	before, staged *supply.Resource
	proof          *supply.AdmissionProof
	line           *PreparedAccessLine
	completed      bool
}

var _ supply.ResourceAdmissionTransaction = (*resourceAdmissionTransaction)(nil)

func (t *resourceAdmissionTransaction) LockAdmission(ctx context.Context, id string) (*supply.ResourceRecord, *supply.AdmissionProof, error) {
	if t.before != nil {
		return nil, nil, supply.ErrReadContract
	}
	r, supplier, err := lockResourceUnderSupplier(ctx, t.tx, t.work.state, id)
	if err != nil {
		return nil, nil, fmt.Errorf("admission lock: %w", err)
	}
	if supplier.Status != "ACTIVE" {
		return nil, nil, supply.ErrInactive
	}
	if r.FormalConfigID != "" {
		var locked string
		err := t.tx.QueryRowContext(ctx, `SELECT id::text FROM `+t.work.state.table("supplier_formal_config")+` WHERE id=$1 AND supplier_id=$2 FOR UPDATE`, r.FormalConfigID, r.SupplierID).Scan(&locked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
	}
	copy := *r
	proof, err := t.work.hooks.Proof(ctx, t.tx, &copy)
	if err != nil {
		return nil, nil, err
	}
	if proof == nil {
		return nil, nil, supply.ErrDependencyUnavailable
	}
	reader := &ResourceReadStore{schema: t.work.state.schema, facts: t.work.state.FactsLoader(t.work.hooks.Report, t.work.configs.ResourceView)}
	rows, err := reader.load(ctx, t.tx, "r.id=$1", []any{id})
	if err != nil {
		return nil, nil, fmt.Errorf("admission record load: %w", err)
	}
	if len(rows) != 1 {
		return nil, nil, supply.ErrReadContract
	}
	canonical, err := canonicalStoredResource(rows[0].record.Resource)
	if err != nil {
		return nil, nil, err
	}
	if *canonical != *r {
		return nil, nil, supply.ErrReadContract
	}
	rows[0].record.Resource = canonical
	p := *proof
	if load := t.work.hooks.PreparedAccessLine; load != nil && !r.EverAdmitted {
		t.line, err = load(ctx, t.tx, r)
		if err != nil {
			return nil, nil, err
		}
		if t.line != nil && t.line.InternalConnectivityPassed {
			p.ProductionSupplierModelID = t.line.SupplierModelID
		}
	}
	t.before = r
	t.proof = &p
	domainProof := p
	return rows[0].record, &domainProof, nil
}
func (t *resourceAdmissionTransaction) SaveAdmittedResource(ctx context.Context, r *supply.Resource, expected uint64) error {
	if t.before == nil || t.staged != nil || t.completed || r == nil || t.before.ID != r.ID || t.before.Revision != expected {
		return supply.ErrReadContract
	}
	c, err := canonicalStoredResource(r)
	if err != nil {
		return err
	}
	if c.Revision != expected+1 || c.State != "ADMITTED" || !c.EverAdmitted {
		return supply.ErrReadContract
	}
	t.staged = c
	return nil
}
func (t *resourceAdmissionTransaction) AppendAdmissionEffect(ctx context.Context, e supply.ResourceAdmissionEffect) error {
	if t.before == nil || t.staged == nil || t.proof == nil || t.completed || !reflect.DeepEqual(&e.Proof, t.proof) || e.ActorID != t.proof.AssigneeID || e.EventType != "RESOURCE_ADMITTED" {
		return supply.ErrReadContract
	}
	if strings.TrimSpace(e.CompletionNote) == "" || !utf8.ValidString(e.CompletionNote) || strings.ContainsRune(e.CompletionNote, 0) {
		return &supply.FieldError{Path: "completion_note", Reason: "valid completion evidence required"}
	}
	before, err := canonicalStoredResource(&e.Before)
	if err != nil {
		return err
	}
	after, err := canonicalStoredResource(&e.After)
	if err != nil {
		return err
	}
	if *before != *t.before || *after != *t.staged {
		return supply.ErrReadContract
	}
	if t.work.hooks.PreparedAccessLine != nil && (t.line == nil || !t.line.InternalConnectivityPassed) {
		return supply.ErrInternalConnectivityRequired
	}
	if check := t.work.hooks.InternalConnectivityPassed; check != nil {
		passed, err := check(ctx, t.tx, before.ID)
		if err != nil {
			return err
		}
		if !passed {
			return supply.ErrInternalConnectivityRequired
		}
	}
	// D11-c / 规则 14：接入前必须有**有效**商务依据（现行合同 ACTIVE，或有可用授信）。
	// 资料缺失/无效时不得自动接入，交给上层产出「必要商务事项 + 办理人」。
	// 注意：这里只读，不写任何状态；不合格时整笔事务回滚。
	//
	// 任务 19 §2.3：改成 **feature gate（默认关）**。原因是线上 0 条 ACTIVE 合同，
	// 默认打开会把演示环境的「绑定 → 完成技术办理」整条链路卡死。
	// 关闭时连查询都不发（连 SQL 都不执行），行为与任务 13 之前完全一致。
	if t.line != nil {
		pending, err := t.work.state.supplierBusinessPending(ctx, t.tx, before.SupplierID, before.Region)
		if err != nil {
			return err
		}
		if pending {
			return ErrSupplierBusinessPending
		}
	} else if t.work.hooks.BusinessBasisGate {
		var validContract int
		if err := t.tx.QueryRowContext(ctx, activeContractCountSQL(t.work.state.table("contract")),
			t.staged.SupplierID).Scan(&validContract); err != nil {
			// 任务 14 §2.2：**fail loud**。查询出错就是查询出错，绝不吞成「按无授信处理」——
			// 上一版把列名写错（credit_line 根本没有 supplier_id/status）却被 catch 成 0，
			// 结果授信分支永远不生效，持有有效授信的主体被误拦 409，且没有任何报错痕迹。
			return err
		}
		if validContract == 0 {
			var validCredit int
			if err := t.tx.QueryRowContext(ctx, validCreditCountSQL(t.work.state.table("credit_line")),
				t.staged.SupplierID).Scan(&validCredit); err != nil {
				return err
			}
			if err := requireBusinessBasis(validContract, validCredit); err != nil {
				return err
			}
		}
	}
	meta := supply.WriteMeta{ActorID: e.ActorID, Reason: e.Reason, RequestID: e.RequestID}
	if _, err := t.work.state.updateWithContext(ctx, t.tx, after, before.Revision, meta, "ADMIT", resourceWriteContext{Proof: t.proof, CompletionNote: e.CompletionNote}); err != nil {
		return err
	}
	if err := t.work.hooks.CompleteRow(ctx, t.tx, e); err != nil {
		return err
	}
	if t.line != nil {
		if _, err := t.tx.ExecContext(ctx, `UPDATE `+t.work.state.table("resource_access_line")+`
SET formal_registered=true WHERE resource_id=$1 AND id=$2`, before.ID, t.line.ID); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(admissionEventPayload(e))
	if err != nil {
		return supply.ErrReadContract
	}
	entry := AdmissionOutboxEntry{EventType: e.EventType, ActorID: e.ActorID, RequestID: e.RequestID, Payload: bytes.Clone(payload), OccurredAt: e.OccurredAt}
	id, err := t.work.hooks.Outbox(ctx, t.tx, entry)
	if err != nil {
		return err
	}
	if !modelIdentity(id) {
		return supply.ErrReadContract
	}
	var count int
	if err := t.tx.QueryRowContext(ctx, `SELECT count(*) FROM `+t.work.state.table("event_outbox")+` WHERE id=$1 AND event_type=$2 AND payload=$3::jsonb AND request_id=$4 AND created_by=$5 AND status='PENDING'`, id, e.EventType, string(payload), e.RequestID, e.ActorID).Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return supply.ErrReadContract
	}
	t.completed = true
	return nil
}

func admissionEventPayload(e supply.ResourceAdmissionEffect) map[string]any {
	r := e.After
	p := e.Proof
	version := func(n uint64) string { return strconv.FormatUint(n, 10) }
	return map[string]any{
		"contract": "supply.resource_admitted", "schema_version": 1, "resource_id": r.ID, "supplier_id": r.SupplierID, "standard_model_id": r.StandardModelID, "region": r.Region, "resource_revision": version(r.Revision),
		"origin_row_id": r.OriginRowID, "origin_row_version": version(r.OriginRowVersion), "target_version": version(r.TargetVersion), "formal_config_id": r.FormalConfigID, "formal_config_revision": version(r.FormalConfigRevision),
		"report_id": r.LatestReportID, "report_sequence": version(r.LatestReportSequence), "flow_id": p.FlowID, "node_id": p.NodeID, "flow_revision": version(p.FlowRevision), "actor_id": e.ActorID, "reason": e.Reason, "request_id": e.RequestID, "completion_note": e.CompletionNote, "occurred_at": e.OccurredAt.UTC().Truncate(time.Microsecond),
	}
}

// activeContractCountSQL 数「现行有效合同」：主体维度 + status=ACTIVE。
func activeContractCountSQL(table string) string {
	return `SELECT count(*) FROM ` + table + `
WHERE subject_type='SUPPLIER' AND subject_id=$1 AND status='ACTIVE'`
}

// validCreditCountSQL 数「当前有效版本」的授信（任务 14 §2.1 口径，与任务 02 的授信模型一致）：
//   - 主体维度 subject_type/subject_id（credit_line **没有** supplier_id 列）
//   - 方向 SUPPLIER_TO_US（供应商给我们授信）
//   - 平台维度按 platform 分链，**任一平台**有当前有效版本即算有授信
//   - 版本口径：按 (subject,direction,currency,platform) 各链取 max(version)，
//     即「最新且未被新版本取代」的那条；不能直接拿 version 最大的历史行当有效
//   - 金额/币种不参与判定（规则 14 只要求「有可用授信」）
//   - 需求 10 起 credit_line 有 status：**先取链 max(version)，再判那一版 ACTIVE**
//     （顺序不能反——先筛 status 再取 max 会让已作废链的旧版本复活）
func validCreditCountSQL(table string) string {
	return `SELECT count(*) FROM ` + table + ` c
WHERE c.subject_type='SUPPLIER' AND c.subject_id=$1 AND c.direction='SUPPLIER_TO_US'
  AND c.status='ACTIVE'
  AND c.version = (
    SELECT max(c2.version) FROM ` + table + ` c2
     WHERE c2.subject_type = c.subject_type AND c2.subject_id = c.subject_id
       AND c2.direction = c.direction AND c2.currency = c.currency
       AND c2.platform IS NOT DISTINCT FROM c.platform)`
}

// requireBusinessBasis 是纯判定（便于单测）：有现行合同或有有效授信即满足规则 14。
func requireBusinessBasis(activeContract, validCredit int) error {
	if activeContract > 0 || validCredit > 0 {
		return nil
	}
	return supply.ErrBusinessPreconditionRequired
}
