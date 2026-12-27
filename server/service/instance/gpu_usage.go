package instance

import (
	"errors"
	"strconv"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"gorm.io/gorm"
)

var usageZone = time.FixedZone("Asia/Shanghai", 8*3600)
var ErrGPUReportDenied = errors.New("无权查看该成员用量")

type UsageFilter struct {
	Viewer, Owner, Node uint
	Direction           string
	Workspace           uint
	Subjects            []string // nil only for standalone accounts
	Admin               bool
	Device              string
	From, To            time.Time
}

// GPUUsageWindow accepts inclusive dates in the group's time zone. Internally
// all intersections use half-open intervals and never project use into the future.
func GPUUsageWindow(period, start, end string, now time.Time) (time.Time, time.Time, error) {
	now = now.In(usageZone)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, usageZone)
	switch period {
	case "week":
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7), now, nil
	case "month":
		return day.AddDate(0, 0, 1-day.Day()), now, nil
	case "custom":
		a, e := time.ParseInLocation(time.DateOnly, start, usageZone)
		b, f := time.ParseInLocation(time.DateOnly, end, usageZone)
		if e == nil && f == nil && !b.Before(a) && !a.After(now) && b.Sub(a) < 366*24*time.Hour {
			b = b.AddDate(0, 0, 1)
			if b.After(now) {
				b = now
			}
			return a, b, nil
		}
	}
	return time.Time{}, time.Time{}, errors.New("请选择有效日期，最长 366 天")
}

type GPUMetrics struct {
	CardHours                                float64  `json:"cardHours"`
	SampleHours                              float64  `json:"sampleHours"`
	Coverage                                 *float64 `json:"coverage"`
	Utilization                              *float64 `json:"utilization"`
	Memory                                   *float64 `json:"memory"`
	LowHours                                 float64  `json:"lowHours"`
	IdleHours                                float64  `json:"idleHours"`
	WaitMinutes                              float64  `json:"waitMinutes"`
	HoldMinutes                              float64  `json:"holdMinutes"`
	weightedGPU, weightedMemory, memoryHours float64
}

func ratio(n, d float64) *float64 {
	if d <= 0 {
		return nil
	}
	v := n / d
	return &v
}
func (m *GPUMetrics) finish() {
	m.Utilization = ratio(m.weightedGPU, m.SampleHours)
	m.Coverage = ratio(100*m.SampleHours, m.CardHours)
	m.Memory = ratio(m.weightedMemory, m.memoryHours)
}

type GPUUsageRow struct {
	GPUMetrics
	OwnerID    uint      `json:"ownerId"`
	InstanceID uint      `json:"instanceId"`
	NodeID     uint      `json:"nodeId"`
	Device     string    `json:"device"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	ActorID    uint      `json:"actorId,omitempty"`
	Cards      int       `json:"cards,omitempty"`
}
type GPUReport struct {
	Training *TrainingProgress `json:"training,omitempty"`
	Storage  *StorageTrend     `json:"storage,omitempty"`
	GPUMetrics
	Reservations     *ReservationWindow      `json:"reservations,omitempty"`
	From             time.Time               `json:"from"`
	To               time.Time               `json:"to"`
	Rows             []GPUUsageRow           `json:"rows"`
	Admin            bool                    `json:"admin"`
	ExperimentGrants []model.ExperimentGrant `json:"experimentGrants,omitempty"`
	Grants           []model.GPUReportGrant  `json:"grants,omitempty"`
	Owners           []uint                  `json:"owners,omitempty"`
}

const readingGap = 55 * time.Second

func (m *GPUMetrics) sample(prev, next model.GPUReading, start, end time.Time) {
	if prev.AllocationID != next.AllocationID || prev.Run == "" || prev.Run != next.Run || next.At.Sub(prev.At) > readingGap {
		return
	}
	h := overlapHours(prev.At, next.At, start, end)
	if prev.Memory != nil && *prev.Memory >= 0 && *prev.Memory <= 100 {
		m.weightedMemory += h * *prev.Memory
		m.memoryHours += h
	}
	if prev.Utilization == nil || *prev.Utilization < 0 || *prev.Utilization > 100 {
		return
	}
	m.SampleHours += h
	m.weightedGPU += h * *prev.Utilization
	if *prev.Utilization < 10 {
		m.LowHours += h
	}
	if *prev.Utilization == 0 && prev.Memory != nil && *prev.Memory == 0 {
		m.IdleHours += h
	}
}

func (f UsageFilter) pulseMembers(db *gorm.DB) *gorm.DB {
	q := db.Session(&gorm.Session{NewDB: true}).Model(&system.SysUser{}).Select("id")
	if f.Workspace == 0 {
		return q.Where("1=0")
	}
	return q.Where("external_sub IN ? AND external_sub <> '' AND enable = 1 AND pulse_disabled = ? AND compute_role = ? AND authority_id = ? AND session_version > 0", f.Subjects, false, "member", system.MedAIMemberAuthority)
}

// A grant covers only records captured for that subject in this workspace.
// The owner's personal ledger and administrative reports retain full history.
func (f UsageFilter) snapshots(q *gorm.DB) *gorm.DB {
	if f.Admin || f.Subjects == nil {
		return q
	}
	member := f.pulseMembers(q).Where("sys_users.id = owner_id AND sys_users.external_sub = owner_subject")
	return q.Where("(owner_id = ? OR (workspace_id = ? AND EXISTS (?)))", f.Viewer, strconv.FormatUint(uint64(f.Workspace), 10), member)
}

func GPUUsageReport(db *gorm.DB, f UsageFilter) (GPUReport, error) {
	report := GPUReport{From: f.From, To: f.To, Admin: f.Admin, Rows: []GPUUsageRow{}}
	if f.Viewer == 0 {
		return report, ErrGPUReportDenied
	}
	grants := db.Model(&model.GPUReportGrant{})
	if f.Admin {
		if err := db.Order("viewer_id,owner_id").Find(&report.ExperimentGrants).Error; err != nil {
			return report, err
		}
		if err := grants.Order("viewer_id,owner_id").Find(&report.Grants).Error; err != nil {
			return report, err
		}
	} else {
		if f.Subjects != nil {
			members := f.pulseMembers(db)
			grants = grants.Where("owner_id IN (?)", members)
		}
		if err := grants.Where("viewer_id = ?", f.Viewer).Pluck("owner_id", &report.Owners).Error; err != nil {
			return report, err
		}
		report.Owners = append(report.Owners, f.Viewer)
		allowed := f.Owner == 0
		for _, id := range report.Owners {
			allowed = allowed || id == f.Owner
		}
		if !allowed {
			return report, ErrGPUReportDenied
		}
	}
	scope := func(q *gorm.DB) *gorm.DB {
		if !f.Admin {
			q = q.Where("owner_id IN ?", report.Owners)
		}
		if f.Owner != 0 {
			q = q.Where("owner_id = ?", f.Owner)
		}
		return q
	}
	var allocations []model.GPUAllocation
	q := f.snapshots(scope(db.Model(&model.GPUAllocation{}))).Where("started_at < ? AND (released_at IS NULL OR released_at > ?)", f.To.UTC(), f.From.UTC())
	if f.Node != 0 {
		q = q.Where("node_id = ?", f.Node)
	}
	if f.Device != "" {
		q = q.Where("device = ?", f.Device)
	}
	if err := q.Order("started_at DESC,id").Find(&allocations).Error; err != nil {
		return report, err
	}
	indexes := map[uint]int{}
	ids := []uint{}
	for _, a := range allocations {
		row := GPUUsageRow{OwnerID: a.OwnerID, InstanceID: a.InstanceID, NodeID: a.NodeID, Device: a.Device, Kind: "分配", Start: a.StartedAt, End: f.To, Status: "在用", Cards: 1}
		if row.Start.Before(f.From) {
			row.Start = f.From
		}
		if a.Pending {
			row.Status = "待核"
		}
		if a.ReleasedAt != nil && !a.ReleasedAt.After(f.To) {
			row.End = *a.ReleasedAt
			row.Status = "已释放"
		}
		row.CardHours = allocationHours(a, f.From, f.To)
		report.CardHours += row.CardHours
		indexes[a.ID] = len(report.Rows)
		ids = append(ids, a.ID)
		report.Rows = append(report.Rows, row)
	}
	// Stream samples in bounded batches, including the adjacent observations
	// needed to clip a valid interval crossing either report boundary.
	for len(ids) > 0 {
		n := min(400, len(ids))
		rows, err := db.Model(&model.GPUReading{}).Where("allocation_id IN ? AND at BETWEEN ? AND ?", ids[:n], f.From.UTC().Add(-readingGap), f.To.UTC().Add(readingGap)).Order("allocation_id, at").Rows()
		if err != nil {
			return report, err
		}
		var prev model.GPUReading
		for rows.Next() {
			var point model.GPUReading
			if err := db.ScanRows(rows, &point); err != nil {
				rows.Close()
				return report, err
			}
			row := &report.Rows[indexes[point.AllocationID]]
			row.sample(prev, point, row.Start, row.End)
			report.sample(prev, point, row.Start, row.End)
			prev = point
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return report, err
		}
		ids = ids[n:]
	}
	for i := range report.Rows {
		report.Rows[i].finish()
	}
	report.finish()
	if db.Migrator().HasTable(&model.GPURecall{}) {
		if err := report.recallHolds(scope(db.Model(&model.GPURecall{})), f); err != nil {
			return report, err
		}
	}
	if f.Device == "" {
		if err := report.requests(f.snapshots(scope(db.Table("gpu_requests"))), f); err != nil {
			return report, err
		}
	}
	events := scope(db.Model(&system.SysOperationRecord{})).Select("created_at,owner_id,instance_id,actor_id,action,result").Where("created_at >= ? AND created_at < ?", f.From.Local(), f.To.Local())
	if f.Admin {
		events = events.Where("(action LIKE ? OR (actor_kind = ? AND (action LIKE ? OR action LIKE ?)))", "idle.%", "admin", "instance.%", "gpu.%")
	} else {
		events = events.Where("action IN ?", []string{"idle.notify", "idle.stop", "idle.release", "gpu.reclaim"})
	}
	var audit []system.SysOperationRecord
	if err := events.Order("created_at DESC").Find(&audit).Error; err != nil {
		return report, err
	}
	for _, e := range audit {
		row := GPUUsageRow{OwnerID: e.OwnerID, InstanceID: e.InstanceID, Start: e.CreatedAt, End: e.CreatedAt, Kind: e.Action, Status: e.Result}
		if f.Admin {
			row.ActorID = e.ActorID
		}
		// Audit events have no workspace snapshot. Require a matching scoped allocation.
		mentorEvent := !f.Admin && f.Subjects != nil && e.OwnerID != f.Viewer
		if f.Node != 0 || f.Device != "" || mentorEvent {
			grace := time.Minute
			if mentorEvent {
				grace = 0
			}
			matched := false
			for _, a := range allocations {
				if a.OwnerID == e.OwnerID && a.InstanceID == e.InstanceID && !a.StartedAt.After(e.CreatedAt) && (a.ReleasedAt == nil || !e.CreatedAt.After(a.ReleasedAt.Add(grace))) {
					row.NodeID = a.NodeID
					row.Device = f.Device
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		report.Rows = append(report.Rows, row)
	}
	if f.Admin || len(report.Owners) > 1 {
		trend, err := storageTrend(db, f, report.Owners)
		if err != nil {
			return report, err
		}
		report.Storage = trend
		report.Training, err = trainingProgress(scope(db.Model(&model.TrainingRun{})), f)
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

// A recall has no workspace snapshot. Only the contributor and administrators
// can see this interval. Never expose the borrower's instance in their report.
func (r *GPUReport) recallHolds(q *gorm.DB, f UsageFilter) error {
	if !f.Admin {
		q = q.Where("owner_id = ?", f.Viewer)
	}
	if f.Node != 0 {
		q = q.Where("node_id = ?", f.Node)
	}
	if f.Device != "" {
		q = q.Where("uuid = ?", f.Device)
	}
	var rows []model.GPURecall
	if err := q.Where("expires_at > ? AND expires_at < ?", f.From.UTC(), f.To.UTC().Add(model.GPURecallWindow)).Order("expires_at DESC").Find(&rows).Error; err != nil {
		return err
	}
	for _, h := range rows {
		// Creation is the stop intent. The 15-minute window starts only after
		// the engine confirms release and sets the deadline.
		start, end := h.ExpiresAt.Add(-model.GPURecallWindow), *h.ExpiresAt
		if h.FinishedAt != nil && h.FinishedAt.Before(end) {
			end = *h.FinishedAt
		}
		if start.Before(f.From) {
			start = f.From
		}
		if end.After(f.To) {
			end = f.To
		}
		if !start.Before(end) {
			continue
		}
		row := GPUUsageRow{OwnerID: h.OwnerID, NodeID: h.NodeID, Device: h.UUID, Kind: "收回预留", Cards: 1, Status: h.Status, Start: start, End: end}
		row.HoldMinutes = end.Sub(start).Minutes()
		r.HoldMinutes += row.HoldMinutes
		r.Rows = append(r.Rows, row)
	}
	return nil
}

func (r *GPUReport) requests(q *gorm.DB, f UsageFilter) error {
	var requests []struct {
		OwnerID, InstanceID, NodeID  uint
		CreatedAt                    time.Time
		HeldAt, FinishedAt, StartsAt *time.Time
		Status                       string
		Gpus                         int
	}
	if f.Node != 0 {
		q = q.Where("node_id = ?", f.Node)
	}
	if err := q.Select("owner_id,instance_id,node_id,created_at,held_at,finished_at,starts_at,status,gpus").Where("created_at < ? AND (finished_at IS NULL OR finished_at > ?)", f.To.Local(), f.From.Local()).Order("created_at DESC").Find(&requests).Error; err != nil {
		return err
	}
	for _, req := range requests {
		row := GPUUsageRow{OwnerID: req.OwnerID, InstanceID: req.InstanceID, NodeID: req.NodeID, Start: req.CreatedAt, End: f.To, Status: req.Status, Kind: "排队", Cards: req.Gpus}
		if req.FinishedAt != nil && req.FinishedAt.Before(row.End) {
			row.End = *req.FinishedAt
		}
		waitEnd := row.End
		if req.HeldAt != nil && req.HeldAt.Before(row.End) {
			waitEnd = *req.HeldAt
			row.HoldMinutes = 60 * overlapHours(waitEnd, row.End, f.From, f.To)
		}
		if req.StartsAt != nil {
			row.Kind = "预约"
			if req.Status != "started" && req.FinishedAt != nil {
				row.Kind = "未使用预约"
			}
		} else {
			row.WaitMinutes = 60 * overlapHours(row.Start, waitEnd, f.From, f.To)
		}
		if row.Start.Before(f.From) {
			row.Start = f.From
		}
		r.WaitMinutes += row.WaitMinutes
		r.HoldMinutes += row.HoldMinutes
		r.Rows = append(r.Rows, row)
	}
	return nil
}
