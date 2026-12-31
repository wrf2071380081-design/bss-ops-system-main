package supply

// ApplicableContractSQL and ApplicableCreditSQL select the current evidence for
// a specific subject and business platform. Arguments are server-owned SQL expressions.
func ApplicableContractSQL(table, subjectType, subjectID, platform string) string {
	return `SELECT c.* FROM ` + table + ` c
WHERE c.subject_type=` + subjectType + ` AND c.subject_id=` + subjectID + `
  AND c.status='PROCESSING' AND btrim(c.document_no)<>'' AND btrim(c.file_id)<>''
  AND c.applies_to_platforms @> jsonb_build_array((` + platform + `)::text)
  AND NOT EXISTS (SELECT 1 FROM ` + table + ` newer
    WHERE newer.subject_type=c.subject_type AND newer.subject_id=c.subject_id
      AND newer.contract_key=c.contract_key AND newer.version>c.version)`
}

func ApplicableCreditSQL(table, subjectType, subjectID, platform, direction string) string {
	return `SELECT c.* FROM ` + table + ` c
WHERE c.subject_type=` + subjectType + ` AND c.subject_id=` + subjectID + `
  AND c.direction=` + direction + ` AND c.platform=` + platform + `
  AND c.status='ACTIVE' AND c.amount>0 AND btrim(c.document_no)<>'' AND btrim(c.file_id)<>''
  AND (c.effective_at IS NULL OR c.effective_at<=now())
  AND NOT EXISTS (SELECT 1 FROM ` + table + ` newer
    WHERE newer.subject_type=c.subject_type AND newer.subject_id=c.subject_id
      AND newer.direction=c.direction AND newer.platform=c.platform AND newer.currency=c.currency
      AND newer.version>c.version AND (newer.effective_at IS NULL OR newer.effective_at<=now()))`
}

func SupplierDocumentsSQL(contract, credit, supplier, platform string) string {
	return "EXISTS (" + ApplicableContractSQL(contract, "'SUPPLIER'", supplier, platform) + ") AND EXISTS (" +
		ApplicableCreditSQL(credit, "'SUPPLIER'", supplier, platform, "'SUPPLIER_TO_US'") + ")"
}

// SupplierPendingCommercialSQL links the original approval to a pending
// commercial node in the same supplier and platform.
func SupplierPendingCommercialSQL(prefix, supplier, platform string) string {
	return `SELECT n.id FROM ` + prefix + `onboarding_node n
JOIN ` + prefix + `onboarding_flow f ON f.id=n.flow_id
JOIN ` + prefix + `operation_log l ON l.entity_type='submission' AND l.action='APPROVE'
  AND l."after"->>'contract'='supply.handling_approval' AND l."after"->>'flow_id'=f.id::text
JOIN ` + prefix + `submission s ON s.id=l.entity_id AND s.supplier_id=f.owner_id
WHERE f.kind='SUPPLIER' AND f.owner_id=` + supplier + ` AND f.status='PROCESSING'
  AND s.status='PROCESSING' AND s.region=` + platform + `
  AND n.enabled AND n.node_key='CONTRACT' AND n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR')`
}

func SupplierNeedsCommercialSQL(prefix, supplier, platform string) string {
	return "NOT ((" + SupplierDocumentsSQL(prefix+"contract", prefix+"credit_line", supplier, platform) +
		") OR EXISTS (" + SupplierPendingCommercialSQL(prefix, supplier, platform) + "))"
}
