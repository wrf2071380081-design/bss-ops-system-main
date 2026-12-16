package api

import (
	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

func employeeSessionSnapshot(c *gin.Context) {
	snapshot := middleware.SnapshotFrom(c)
	if snapshot == nil || snapshot.PortalType != "INTERNAL" || snapshot.OperatorType != "STAFF" {
		response.Error(c, apperr.ErrForbidden)
		return
	}
	c.Header("Cache-Control", "no-store")
	view := *snapshot
	if view.Perms == nil {
		view.Perms = []string{}
	}
	response.Success(c, gin.H{"snapshot": view})
}
