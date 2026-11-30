package api

import (
	"errors"

	"github.com/gin-gonic/gin"

	"model_bss/internal/domain/subject"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// writeSubjectDedupError 把查重命中翻成 400 + 候选列表。
//
// 三条创建路径（内部新增供应商 / 自助注册 / 客户建档）共用这一份响应形状：
//
//	{code:10001, message:"该客户名称已存在，请选择已有档案或改名后重试",
//	 data:{candidates:[{id,name,registration_no,status}]}}
//
// 前端据此展示候选并跳转已有档案；**不做自动合并/关联**（关联是任务 04）。
func writeSubjectDedupError(c *gin.Context, err error) bool {
	var dedup *subject.DedupError
	if !errors.As(err, &dedup) {
		return false
	}
	response.ErrorData(c, apperr.New(apperr.ErrInvalidParams.Code, dedup.Error(), 400),
		gin.H{"candidates": dedup.Candidates})
	return true
}
