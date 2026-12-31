package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
)

// InternalRetestResource 读出「内部补测该打哪个目标」。
//
// 产品口径（2026-12-01 确认）：**供应商提交申报前的连通性测试与内部补测用同一套 URL + Key**
// —— 内部人员补测一直用的就是供应商申报时提供的那套，不是我方平台自有账号。
// 规则 11 的三阶段里，「提交后、生产配置未完成前」属于**内部直连测试**，必须打供应商的目标；
// `test_platform.internal_*` 属于第三阶段**运营测试**（生产配置完成后用我方账号），
// 只能作为兜底，且用它算出的指纹与申报行不同源，成对证据会被判 invalid。
//
// 目标优先取申报行快照，缺少有效凭据时由调用方回退到 `test_platform.internal_*`。
//
// 授权口径不变：申报来的资源必须是该单 CONFIG 节点办理人；手工登记资源允许登记人自测。
func (s *TestPlatformStore) InternalRetestResource(ctx context.Context, actorID, resourceID string) (*ResourceTestTarget, error) {
	if _, err := parseID(actorID); err != nil {
		return nil, supply.ErrForbidden
	}
	if _, err := parseID(resourceID); err != nil {
		return nil, supply.ErrNotFound
	}
	tx, err := GORMModelTxFromContext(ctx)
	if err != nil {
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
	}
	// 这里刻意用**窄查询**读资源，不走 A 线 ResourceStateStore.Current：
	// 那套契约要求「申报单来源 + facts 对齐」，运营手工登记的资源（无申报行）会被判
	// ErrReadContract，导致这类资源永远不能自测（2026-11-18 实测）。
	// 复测只需要 4 个字段，直接查即可（申报行另查，可能没有）。
	var standardModelID, supplierID, region string
	var originRow sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT standard_model_id::text, supplier_id::text, region FROM `+s.table("resource")+` WHERE id=$1`, resourceID).Scan(&standardModelID, &supplierID, &region); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, supply.ErrNotFound
		}
		return nil, err
	}
	pending, err := s.pendingReviewTestTarget(ctx, tx, resourceID)
	if err != nil || pending != nil {
		return pending, err
	}
	// 资源对应的申报行（手工登记的资源没有申报行，保持 NULL 即可）
	if err := tx.QueryRowContext(ctx, `SELECT r.id FROM `+s.table("submission_row_with_config")+` r JOIN `+s.table("submission")+` h ON h.id=r.submission_id AND h.kind='MODEL_NEW' WHERE r.resource_id=$1 ORDER BY r.id DESC LIMIT 1`, resourceID).Scan(&originRow); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.assignee_id::text
 FROM `+s.table("submission_row_with_config")+` sr
 JOIN `+s.table("submission")+` sub ON sub.id=sr.submission_id
 JOIN `+s.table("onboarding_flow")+` f ON f.owner_id=sub.supplier_id AND f.kind='SUPPLIER' AND f.status='PROCESSING'
   AND NOT EXISTS (
       SELECT 1 FROM `+s.table("operation_log")+` l
       WHERE l.entity_type='submission' AND l.entity_id=sub.id AND l.action='APPROVE'
         AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'<>f.id::text
   )
 JOIN `+s.table("onboarding_node")+` n ON n.flow_id=f.id AND n.node_key='CONFIG' AND n.status='IN_PROGRESS' AND n.enabled
 WHERE sr.id=$1 AND sr.resource_id=$2 AND sr.standard_model_id=$3
 AND sub.supplier_id=$4 AND sub.region=$5 AND sub.status='PROCESSING' AND sr.row_status<>'CANCELED'`, originRow.Int64, resourceID, standardModelID, supplierID, region)
	if err != nil {
		return nil, err
	}
	assignees := []string{}
	for rows.Next() {
		var id sql.NullString
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if id.Valid {
			assignees = append(assignees, id.String)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	// 授权口径：
	//
	//   ① 资源来自供应商申报：必须是该申报单 CONFIG 节点的办理人（原口径，保持严格）；
	//   ② 资源是运营手工登记的（没有申报行）：允许**该资源的登记人（buyer）**自测。
	//      手工登记的用途就是"先把货源记下来、再补测试"，如果这里一刀切禁掉，
	//      这条通道就永远测不了（2026-11-18 实测卡点）。
	if len(assignees) == 0 {
		var buyer sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT buyer_id::text FROM `+s.table("resource")+` WHERE id=$1`, resourceID).Scan(&buyer); err != nil {
			return nil, err
		}
		if !buyer.Valid || buyer.String != actorID {
			return nil, supply.ErrForbidden
		}
	} else {
		// 同一供应商可能残留多条 PROCESSING 流程（历史脏数据），会把同一办理人查出多次；
		// 按去重后的集合判断：当前人在办理人里就放行，不再要求“恰好一条”。
		allowed := false
		for _, id := range assignees {
			if id == actorID {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, supply.ErrForbidden
		}
	}
	result := &ResourceTestTarget{StandardModelID: standardModelID, SupplierID: supplierID, OriginRowID: originRow.Int64, Region: region}
	// 优先用**该资源的接口模型 ID**（供应商通道里的真实调用名，如 deepseek/deepseek-v4.1-flash）。
	// official_id 是目录规范名，常常没有厂商前缀，直接发给平台会 404 或跑错模型。
	// 2026-11-19 实测：资源 49（v4.1）发起内部压测，平台却跑了 deepseek-v3.2
	// ——因为当时用的是全局 internal_model 覆盖。
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(r.supplier_model_name,''), m.official_id), s.name
FROM `+s.table("resource")+` r
JOIN `+s.table("standard_model")+` m ON m.id=r.standard_model_id
JOIN `+s.table("supplier")+` s ON s.id=r.supplier_id AND s.status='ACTIVE'
WHERE r.id=$1`, resourceID).Scan(&result.Model, &result.SupplierName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var rowBase, rowKey string
	var protocols []byte
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(sr.test_base_url,''), COALESCE(sr.test_api_key_enc,''), sr.protocols, COALESCE(sr.test_fingerprint,'')
FROM `+s.table("submission_row_with_config")+` sr
JOIN `+s.table("submission")+` h ON h.id=sr.submission_id AND h.kind='MODEL_NEW'
WHERE sr.id=$1 AND sr.resource_id=$2`, originRow.Int64, resourceID).Scan(&rowBase, &rowKey, &protocols, &result.RowFingerprint)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if result.Protocols, err = decodeTestConfigProtocols(protocols); err != nil {
		return nil, err
	}
	result.BaseURL, result.SealedAPIKey = CredentialForTest(&SupplierTestCredential{BaseURL: rowBase, APIKey: rowKey})
	result.TargetSource = TargetSourceRowSnapshot
	if strings.TrimSpace(result.BaseURL) == "" || strings.TrimSpace(result.SealedAPIKey) == "" {
		result.TargetSource = TargetSourceOperatorFallback
	}
	if result.Model == "" {
		return nil, supply.ErrDependencyUnavailable
	}
	return result, nil
}

// A pending review has no assigned access operator yet. Internal staff may
// test the submitted target directly, with the supplier's own credentials.
func (s *TestPlatformStore) pendingReviewTestTarget(ctx context.Context, tx *sql.Tx, resourceID string) (*ResourceTestTarget, error) {
	target := ResourceTestTarget{TargetSource: TargetSourceRowSnapshot}
	var protocols []byte
	var eligible bool
	err := tx.QueryRowContext(ctx, `
SELECT sr.id,r.standard_model_id::text,r.supplier_id::text,r.region,s.name,sr.supplier_model_name,
       COALESCE(sr.test_base_url,''),COALESCE(sr.test_api_key_enc,''),sr.protocols,COALESCE(sr.test_fingerprint,''),
       s.status='ACTIVE' AND NOT r.ever_admitted AND r.state='PENDING_TEST' AND sr.decision='PENDING'
       AND sr.row_status NOT IN ('CANCELED','REJECTED')
FROM `+s.table("resource")+` r
JOIN `+s.table("supplier")+` s ON s.id=r.supplier_id
JOIN `+s.table("submission_row_with_config")+` sr ON sr.resource_id=r.id AND sr.standard_model_id=r.standard_model_id
    AND sr.supplier_id=r.supplier_id AND sr.region=r.region
JOIN `+s.table("submission")+` h ON h.id=sr.submission_id AND h.supplier_id=r.supplier_id
    AND h.region=r.region AND h.kind='MODEL_NEW' AND h.status='PENDING_APPROVAL'
WHERE r.id=$1 ORDER BY sr.id DESC LIMIT 1`, resourceID).
		Scan(&target.OriginRowID, &target.StandardModelID, &target.SupplierID, &target.Region, &target.SupplierName, &target.Model,
			&target.BaseURL, &target.SealedAPIKey, &protocols, &target.RowFingerprint, &eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, supply.ErrForbidden
	}
	if !usableAccessLineSourceKey(target.SealedAPIKey) || strings.TrimSpace(target.BaseURL) == "" || strings.TrimSpace(target.Model) == "" {
		return nil, supply.ErrDependencyUnavailable
	}
	target.BaseURL, target.SealedAPIKey = CredentialForTest(&SupplierTestCredential{BaseURL: target.BaseURL, APIKey: target.SealedAPIKey})
	target.Protocols, err = decodeTestConfigProtocols(protocols)
	return &target, err
}

// AttachInternalConnectivity links same-target resource retests to the original submission row.
func (s *TestPlatformStore) AttachInternalConnectivity(ctx context.Context, resourceID string, rowID int64, jobID string) error {
	resource, err := parseID(resourceID)
	if err != nil {
		return err
	}
	job, err := parseID(jobID)
	if err != nil {
		return err
	}
	tx, err := GORMModelTxFromContext(ctx)
	if err == nil {
		return s.attachInternalConnectivity(ctx, tx, resource, rowID, job)
	}
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.attachInternalConnectivity(ctx, tx, resource, rowID, job); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *TestPlatformStore) attachInternalConnectivity(ctx context.Context, tx *sql.Tx, resourceID, rowID, jobID int64) error {
	var status string
	err := tx.QueryRowContext(ctx, `
SELECT h.status FROM `+s.table("submission")+` h
JOIN `+s.table("submission_row_with_config")+` r ON r.submission_id=h.id
WHERE r.id=$1 AND r.resource_id=$2 AND h.kind='MODEL_NEW'
FOR NO KEY UPDATE OF h`, rowID, resourceID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || status == "WITHDRAWN" || status == "REJECTED" {
		return nil
	}
	if err != nil {
		return err
	}
	// Same lock order as completion: a callback that already finished is applied below.
	var fingerprint string
	err = tx.QueryRowContext(ctx, `
SELECT COALESCE(target_fingerprint,'') FROM `+s.table("test_job")+`
WHERE id=$1 AND resource_id=$2 AND category='protocolprobe' FOR UPDATE`, jobID, resourceID).Scan(&fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var modelID int64
	var model, baseURL, key, region, savedFingerprint string
	var protocolJSON []byte
	table := s.table("submission_row_with_config")
	err = tx.QueryRowContext(ctx, `
SELECT r.standard_model_id,r.supplier_model_name,COALESCE(r.test_base_url,''),COALESCE(r.test_api_key_enc,''),
       r.region,r.protocols,COALESCE(r.test_fingerprint,'')
FROM `+table+` r
JOIN `+s.table("submission")+` h ON h.id=r.submission_id AND h.kind='MODEL_NEW'
WHERE r.id=$1 AND r.resource_id=$2 AND r.row_status NOT IN ('CANCELED','REJECTED')
  AND r.decision<>'REJECTED' AND (r.test_job_id IS NULL OR r.test_job_id <= $3)
FOR NO KEY UPDATE OF r`, rowID, resourceID, jobID).
		Scan(&modelID, &model, &baseURL, &key, &region, &protocolJSON, &savedFingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	baseURL, key = CredentialForTest(&SupplierTestCredential{BaseURL: baseURL, APIKey: key})
	if fingerprint == "" || baseURL == "" || key == "" {
		return nil
	}
	protocols, err := decodeTestConfigProtocols(protocolJSON)
	if err != nil {
		return err
	}
	signature := tpdomain.ProtocolSignature(protocols)
	if want := tpdomain.TargetFingerprint(modelID, model, baseURL, key, signature+":"+region); fingerprint != want {
		// Some migrated rows still use the fingerprint format without a deployment region.
		if fingerprint != savedFingerprint || fingerprint != tpdomain.TargetFingerprint(modelID, model, baseURL, key, signature) {
			return nil
		}
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE `+table+`
SET test_job_id=$1,test_fingerprint=$2,connectivity_fingerprint=$2,
    connectivity_status=NULL,connectivity_note=NULL,test_report_id=NULL
WHERE id=$3 AND test_job_id IS DISTINCT FROM $1`, jobID, fingerprint, rowID); err != nil {
		return err
	}
	return writeConfiguredConnectivity(ctx, tx, table, s.table("test_job"), s.table("test_report"), jobID)
}
