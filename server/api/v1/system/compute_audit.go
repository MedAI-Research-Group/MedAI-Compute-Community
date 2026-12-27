package system

import (
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/gin-gonic/gin"
)

func (*SystemApi) ComputeAudit(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var filter struct {
		Account  uint       `form:"account"`
		Instance uint       `form:"instanceId"`
		Start    *time.Time `form:"start"`
		End      *time.Time `form:"end"`
		Page     int        `form:"page,default=1" binding:"min=1,max=1000000"`
	}
	if c.ShouldBindQuery(&filter) != nil || (filter.Start != nil && filter.End != nil && filter.Start.After(*filter.End)) {
		response.FailWithMessage("筛选条件无效", c)
		return
	}
	q := global.GVA_DB.WithContext(c.Request.Context()).Model(&system.SysOperationRecord{}).Where("action <> ''")
	if filter.Account > 0 {
		q = q.Where("(actor_id = ? OR owner_id = ?)", filter.Account, filter.Account)
	}
	if filter.Instance > 0 {
		q = q.Where("instance_id = ?", filter.Instance)
	}
	if filter.Start != nil {
		q = q.Where("created_at >= ?", filter.Start.Local())
	}
	if filter.End != nil {
		q = q.Where("created_at <= ?", filter.End.Local())
	}
	for key, column := range map[string]string{"action": "action", "result": "result", "requestId": "request_id"} {
		if val := c.Query(key); val != "" {
			q = q.Where(column+" = ?", val)
		}
	}
	type row struct {
		system.ComputeEvent
		CreatedAt time.Time `json:"time"`
	}
	const size = 30
	var rows []row
	var total int64
	if q.Count(&total).Error != nil || q.Select("created_at,request_id,actor_id,actor_kind,owner_id,instance_id,target,action,result,reason,policy").Order("id DESC").Offset((filter.Page-1)*size).Limit(size).Find(&rows).Error != nil {
		response.FailWithMessage("查询审计记录失败", c)
		return
	}
	response.OkWithData(gin.H{"list": rows, "total": total, "pageSize": size}, c)
}
