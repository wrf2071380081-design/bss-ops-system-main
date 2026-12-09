package supply

// 主体级「合同与授信」覆盖判断（2026-12-09）。
//
// 背景：合同与授信是**主体级共享资料**（contract / credit_line 的键是
// (subject_type, subject_id)，没有 model 维度）。所以"要不要再派商务办理人"
// 应该按主体判断，而不是按"这条申报里的模型是不是第一次"判断。
//
// 文档依据：
//   - 01 §76：必要合同授信按实际适用性确认，**已有有效适用资料沿用**；
//     首次或资料不适用时形成必要商务事项，指定人合法办理。
//   - 01 §40：两侧共用合同与授信，维护权与**首次商务完成权**独立。
//
// 三种情况都算"这个主体已经有人管着了"，不需要再指派：
//
//	① 已有资料           contract 有带附件的记录（办理中或已归档），或已有授信记录；
//	② 已有进行中的办理   合同办理中（status=PROCESSING），或开通流程的 CONTRACT 节点在办/已完成；
//	③ 都没有             → 需要指定（首次开通）
//
// ② 是本次修正的关键：之前只看"CONTRACT 节点已完成"，于是"陈乐正在办、还没办完"
// 被当成"没办过"，第二次申报又被要求选人（2026-12-09 实测）。
//
// 用法：把这条 SQL 作为 QueryRow 的语句，参数依次为
//
//	$1 subject_type（SUPPLIER / CUSTOMER）、$2 subject_id、$3 flow_kind（与 subject_type 同名）。
//
// 返回 (coverage_kind, assignee_name)：
//
//	coverage_kind 为空串表示"没有覆盖，需要指派"；
//	非空取值 DOCUMENT / CREDIT / FLOW 只用于文案与排查，业务上只判断是否为空。
const SubjectBusinessCoverageSQL = `
SELECT
  CASE
    WHEN EXISTS (
      SELECT 1 FROM public.contract c
       WHERE c.subject_type = $1 AND c.subject_id = $2
         AND c.status IN ('PROCESSING','ARCHIVED')
         AND coalesce(c.file_id,'') <> ''
    ) THEN 'DOCUMENT'
    WHEN EXISTS (
      SELECT 1 FROM public.credit_line l
       WHERE l.subject_type = $1 AND l.subject_id = $2
    ) THEN 'CREDIT'
    WHEN EXISTS (
      SELECT 1
        FROM public.onboarding_node n
        JOIN public.onboarding_flow f ON f.id = n.flow_id
       WHERE f.kind = $3 AND f.owner_id = $2 AND n.enabled
         AND n.node_key = 'CONTRACT'
         AND n.status IN ('IN_PROGRESS','COMPLETED')
    ) THEN 'FLOW'
    ELSE ''
  END,
  coalesce((
    SELECT st.name
      FROM public.onboarding_node n
      JOIN public.onboarding_flow f ON f.id = n.flow_id
      LEFT JOIN public.internal_staff st ON st.id = n.assignee_id
     WHERE f.kind = $3 AND f.owner_id = $2 AND n.enabled AND n.node_key = 'CONTRACT'
     ORDER BY n.id DESC
     LIMIT 1
  ), '')`

// BusinessCoverageNeedsAssignee 是唯一判定入口：覆盖类型为空串 = 需要指派商务办理人。
func BusinessCoverageNeedsAssignee(coverageKind string) bool {
	return coverageKind == ""
}
