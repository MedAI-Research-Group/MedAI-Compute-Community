package instance

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func SetGPUReportGrant(db *gorm.DB, actor uint, g model.GPUReportGrant, grant bool) error {
	return SetGPUReportGrantForRequest(db, actor, g, grant, uuid.NewString())
}

func SetGPUReportGrantForRequest(db *gorm.DB, actor uint, g model.GPUReportGrant, grant bool, requestID string) error {
	return SetViewerGrant(db, actor, g, grant, requestID, "report")
}

func SetViewerGrant(db *gorm.DB, actor uint, g model.GPUReportGrant, grant bool, requestID, scope string) error {
	var record any = &g
	switch scope {
	case "experiment":
		record = (*model.ExperimentGrant)(&g)
	case "", "report":
		scope = "report"
	default:
		return ErrGPUReportDenied
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if g.ViewerID == 0 || g.OwnerID == 0 || g.ViewerID == g.OwnerID {
			return ErrGPUReportDenied
		}
		action := "gpu." + scope + ".revoke"
		if grant {
			var n int64
			if err := tx.Model(&system.SysUser{}).Where("id IN ? AND authority_id = ? AND enable = 1", []uint{g.ViewerID, g.OwnerID}, system.MedAIMemberAuthority).Count(&n).Error; err != nil || n != 2 {
				return ErrGPUReportDenied
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(record).Error; err != nil {
				return err
			}
			action = "gpu." + scope + ".grant"
		} else if err := tx.Delete(record).Error; err != nil {
			return err
		}
		return tx.Create(&system.SysOperationRecord{ComputeEvent: system.ComputeEvent{RequestID: requestID, ActorID: actor, ActorKind: "admin", OwnerID: g.OwnerID, Target: fmt.Sprintf("viewer/%d", g.ViewerID), Action: action, Result: "success"}}).Error
	})
}

func (r GPUReport) CSV() []byte {
	var b bytes.Buffer
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	w.Write([]string{"类型", "状态", "成员 ID", "实例 ID", "节点 ID", "设备", "卡数", "起始时间（上海）", "截止时间（上海）", "卡时", "有效采样卡时", "覆盖率 %", "利用率 %", "显存 %", "低利用卡时", "空闲卡时", "排队分钟", "保留分钟", "操作人 ID", "训练批次", "训练方向", "训练卡时", "运行中", "成功", "失败", "取消", "中断", "待核对", "卡时未知批次"})
	number := func(n float64) string { return strconv.FormatFloat(n, 'f', 6, 64) }
	percent := func(v *float64) string {
		if v == nil {
			return "未知"
		}
		return number(*v)
	}
	id := func(v uint) string {
		if v == 0 {
			return ""
		}
		return strconv.FormatUint(uint64(v), 10)
	}
	date := func(t time.Time) string { return t.In(usageZone).Format(time.DateTime) }
	writeFields := func(fields []string) {
		for i, v := range fields {
			if s := strings.TrimSpace(v); s != "" && strings.ContainsAny(s[:1], "=+-@") {
				fields[i] = "'" + v
			}
		}
		w.Write(fields)
	}
	write := func(row GPUUsageRow) {
		low, idle := "未知", "未知"
		if row.SampleHours > 0 {
			low, idle = number(row.LowHours), number(row.IdleHours)
		}
		fields := []string{row.Kind, row.Status, id(row.OwnerID), id(row.InstanceID), id(row.NodeID), row.Device, id(uint(row.Cards)), date(row.Start), date(row.End), number(row.CardHours), number(row.SampleHours), percent(row.Coverage), percent(row.Utilization), percent(row.Memory), low, idle, number(row.WaitMinutes), number(row.HoldMinutes), id(row.ActorID)}
		writeFields(append(fields, make([]string, 10)...))
	}
	write(GPUUsageRow{Kind: "合计", Start: r.From, End: r.To, GPUMetrics: r.GPUMetrics})
	for _, row := range r.Rows {
		write(row)
	}
	if r.Training != nil {
		for _, g := range append([]TrainingTotals{r.Training.Total}, r.Training.Groups...) {
			fields := make([]string, 29)
			fields[0], fields[20], fields[21] = "训练汇总", g.Direction, number(g.CardHours)
			for i, n := range []int{g.Running, g.Success, g.Failed, g.Cancelled, g.Interrupted, g.Unknown, g.Missing} {
				fields[22+i] = strconv.Itoa(n)
			}
			writeFields(fields)
		}
		for _, row := range r.Training.Runs {
			fields := make([]string, 29)
			fields[0], fields[1], fields[2], fields[4], fields[5] = "训练", row.Status, id(row.OwnerID), id(row.NodeID), strings.Join(row.Devices, " / ")
			if row.StartedAt != nil {
				fields[7] = date(*row.StartedAt)
			}
			if row.FinishedAt != nil {
				fields[8] = date(*row.FinishedAt)
			}
			fields[19], fields[20], fields[21] = row.Run, row.Direction, "未知"
			if row.CardHours != nil {
				fields[21] = number(*row.CardHours)
			}
			writeFields(fields)
		}
	}
	w.Flush()
	return b.Bytes()
}
