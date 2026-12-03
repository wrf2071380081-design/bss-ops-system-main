package api

import (
	"strings"

	"github.com/gin-gonic/gin"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

func (store *OpsAlertStore) receipts(c *gin.Context) {
	size, offset, err := opsPaging(c, c.Query("cursor"))
	if err != nil {
		opsError(c, err)
		return
	}
	where := " FROM ops_alert_receipt r WHERE true"
	args := []any{}
	for _, field := range []string{"source_id", "source_event_id"} {
		if value := strings.TrimSpace(c.Query(field)); value != "" {
			where += " AND r." + field + "=?"
			args = append(args, value)
		}
	}
	if id := strings.TrimSpace(c.Query("incident_id")); id != "" {
		if _, err := opsNumber(id); err != nil {
			opsError(c, err)
			return
		}
		where += " AND r.result->>'incident_id'=?"
		args = append(args, id)
	}
	if outcome := c.Query("outcome"); outcome != "" {
		if outcome != "created" && outcome != "updated" && outcome != "duplicate" && outcome != "stale" && outcome != "recovered" {
			opsError(c, apperr.ErrInvalidParams)
			return
		}
		where += " AND r.result->>'outcome'=?"
		args = append(args, outcome)
	}
	selection := `jsonb_build_object('source_id',r.source_id,'source_event_id',r.source_event_id,'received_at',r.received_at,'outcome',r.result->>'outcome','incident_id',r.result->>'incident_id','observation_id',r.result->>'observation_id')::text AS body `
	result, err := opsRowsPage(store.database(c), selection, where, "r.received_at DESC,r.source_id,r.source_event_id", args, size, offset)
	if err != nil {
		opsError(c, err)
		return
	}
	response.Success(c, result)
}
