package customer

import "model_bss/internal/domain/supply"

func BusinessCoverageSQL(contract, credit, owner, region string) string {
	return "(EXISTS (" + supply.ApplicableContractSQL(contract, "'CUSTOMER'", owner, region) +
		") AND EXISTS (" + supply.ApplicableCreditSQL(credit, "'CUSTOMER'", owner, region, "'US_TO_CUSTOMER'") + "))"
}

// LatestTechnicalConfirmationSQL retains the original event when a model must
// return to technical review, and distinguishes that outcome from a live confirmation.
func LatestTechnicalConfirmationSQL(table, flow, model string) string {
	return `SELECT l.action,l.operator_id,l.reason,l."after" FROM ` + table + ` l
WHERE l.entity_type='onboarding_flow' AND l.entity_id=` + flow + `
  AND l.action IN ('CONFIRM_TECH','CONFIRM_TECH_REVIEW') AND l."after"->>'onboarding_model_id'=(` + model + `)::text
ORDER BY l.id DESC LIMIT 1`
}
