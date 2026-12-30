package customer

import "fmt"

// BusinessCoverageSQL 只接收由后端指定的表名、表达式。版本按合同链、授信平台和币种分别判断。
func BusinessCoverageSQL(contract, credit, owner, region string) string {
	return fmt.Sprintf(`(
 EXISTS (SELECT 1 FROM %[1]s c
  WHERE c.subject_type='CUSTOMER' AND c.subject_id=%[3]s
    AND c.status='PROCESSING' AND btrim(c.document_no)<>'' AND btrim(c.file_id)<>''
    AND c.applies_to_platforms @> jsonb_build_array((%[4]s)::text)
    AND NOT EXISTS (SELECT 1 FROM %[1]s newer WHERE newer.subject_type=c.subject_type
     AND newer.subject_id=c.subject_id AND newer.contract_key=c.contract_key AND newer.version>c.version))
 AND EXISTS (SELECT 1 FROM %[2]s l WHERE l.subject_type='CUSTOMER' AND l.subject_id=%[3]s
    AND l.direction='US_TO_CUSTOMER' AND l.platform=%[4]s AND l.status='ACTIVE'
    AND (l.effective_at IS NULL OR l.effective_at<=now()) AND l.amount>0 AND btrim(l.document_no)<>'' AND btrim(l.file_id)<>''
    AND NOT EXISTS (SELECT 1 FROM %[2]s newer WHERE newer.subject_type=l.subject_type
     AND newer.subject_id=l.subject_id AND newer.direction=l.direction AND newer.platform=l.platform
     AND newer.currency=l.currency AND newer.version>l.version AND (newer.effective_at IS NULL OR newer.effective_at<=now())))
 )`, contract, credit, owner, region)
}
