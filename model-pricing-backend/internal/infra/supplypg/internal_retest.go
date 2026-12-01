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
// 目标来源按三档取（第一档就够用）：
//  1. 申报行快照 `test_base_url` / `test_api_key_enc`（供应商申报时提供的值，与行指纹同源）
//  2. 行的配置组 `supplier_test_config_group` 当前值（行快照为空时用；会同步回行，保证指纹一致）
//  3. 由调用方回退到 `test_platform.internal_*`（运营测试口径，见 cmd/server/test_platform_runtime.go）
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
	localTx := err != nil // 自己开的事务：函数结束前要提交，否则「回退配置组时同步行快照」的那次写会消失
	if localTx {
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer func() {
			if localTx {
				_ = tx.Commit() // 只读 + 一次快照同步；没有副作用需要回滚
			}
		}()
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
	// 资源对应的申报行（手工登记的资源没有申报行，保持 NULL 即可）
	if err := tx.QueryRowContext(ctx, `SELECT id FROM `+s.table("submission_row")+` WHERE resource_id=$1 ORDER BY id DESC LIMIT 1`, resourceID).Scan(&originRow); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.assignee_id::text
 FROM `+s.table("submission_row")+` sr
 JOIN `+s.table("submission")+` sub ON sub.id=sr.submission_id
 JOIN `+s.table("onboarding_flow")+` f ON f.owner_id=sub.supplier_id AND f.kind='SUPPLIER' AND f.status='PROCESSING'
 JOIN `+s.table("onboarding_node")+` n ON n.flow_id=f.id AND n.node_key='CONFIG' AND n.status='IN_PROGRESS' AND n.enabled
 WHERE sr.id=$1 AND sr.resource_id=$2 AND sr.standard_model_id=$3
 AND sub.supplier_id=$4 AND sub.region=$5 AND sub.status='PROCESSING' AND sr.row_status<>'CANCELED'
 FOR SHARE OF sr,sub,f,n`, originRow.Int64, resourceID, standardModelID, supplierID, region)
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
	result := &ResourceTestTarget{StandardModelID: standardModelID, SupplierID: supplierID, OriginRowID: originRow.Int64}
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
	// 目标凭据：优先申报行快照（与行指纹同源），其次配置组当前值。
	var rowBase, rowKey, groupBase, groupKey string
	var groupID int64
	var groupProtocols []byte
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(sr.test_base_url,''), COALESCE(sr.test_api_key_enc,''),
       COALESCE(sr.test_config_group_id,0), COALESCE(g.base_url,''), COALESCE(g.api_key_enc,''),
       COALESCE(g.protocols,'[]'::jsonb)
FROM `+s.table("submission_row")+` sr
LEFT JOIN `+s.table("supplier_test_config_group")+` g ON g.id = sr.test_config_group_id
WHERE sr.resource_id=$1 ORDER BY sr.id DESC LIMIT 1`, resourceID).
		Scan(&rowBase, &rowKey, &groupID, &groupBase, &groupKey, &groupProtocols)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// 协议选择（000087）必须与供应商侧同源，否则内部补测发出的 probes 与行指纹对不上，
	// 成对证据又会被判 invalid（任务 21 踩过一次"目标不同源"）。三档口径见文件头。
	if result.Protocols, err = decodeTestConfigProtocols(groupProtocols); err != nil {
		return nil, err
	}
	result.BaseURL, result.SealedAPIKey = CredentialForTest(&SupplierTestCredential{BaseURL: rowBase, APIKey: rowKey})
	result.TargetSource = TargetSourceRowSnapshot
	if strings.TrimSpace(result.BaseURL) == "" || strings.TrimSpace(result.SealedAPIKey) == "" {
		// 行快照缺失（历史行 / 手工登记）：退回配置组当前值，并把结果同步回行，
		// 否则这次跑的指纹与行上的不一致，成对证据又会判 invalid（任务 21 §2.2）。
		base, key := CredentialForTest(&SupplierTestCredential{BaseURL: groupBase, APIKey: groupKey})
		if strings.TrimSpace(base) != "" && strings.TrimSpace(key) != "" {
			result.BaseURL, result.SealedAPIKey = base, key
			result.TargetSource = TargetSourceConfigGroup
			if groupID > 0 {
				fp := tpdomain.TargetFingerprint(atoi64(standardModelID), result.Model, base, key,
					tpdomain.ProtocolSignature(result.Protocols))
				if err := s.syncRowTargetSnapshot(ctx, tx, originRow.Int64, base, key, fp); err != nil {
					return nil, err
				}
			}
		} else {
			result.TargetSource = TargetSourceOperatorFallback
		}
	}
	if result.Model == "" {
		return nil, supply.ErrDependencyUnavailable
	}
	return result, nil
}
