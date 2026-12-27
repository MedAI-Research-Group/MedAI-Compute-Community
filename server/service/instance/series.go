package instance

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/series"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type MemorySample struct {
	Time  int64    `json:"time"`
	Value *float64 `json:"value"`
}

type SeriesPage struct {
	duplicates bool
	positions  []eventPosition
	Run        string           `json:"run"`
	Points     []series.Point   `json:"points"`
	GPU        [][]MemorySample `json:"gpu"`
	Cursor     string           `json:"cursor"`
	More       bool             `json:"more"`
	Reset      bool             `json:"reset"`
	Warnings   []string         `json:"warnings"`
	CheckedAt  int64            `json:"checkedAt"`
	GapMS      int64            `json:"gapMs"`
}

type eventPosition struct {
	File   string `json:"f"`
	Offset int64  `json:"o"`
}

// TrainingSeries reads a page of scalar deltas and a fresh resource snapshot.
// Cursors only select offsets. They never select an owner, directory or path.
func TrainingSeries(ctx context.Context, owner uint, run, cursor string) (SeriesPage, error) {
	db := global.GVA_DB.WithContext(ctx)
	var user system.SysUser
	var r model.TrainingRun
	var page SeriesPage
	id, err := uuid.Parse(run)
	if err != nil || id.String() != run || owner == 0 || db.First(&user, owner).Error != nil || !user.ComputeAccessEnabled() || user.ComputeRole != "member" ||
		ownedExperiments(db, user).Where("run = ?", run).First(&r).Error != nil {
		return page, errTraining
	}
	var positions []eventPosition
	if cursor != "" {
		if len(cursor) > 8192 {
			return page, errTraining
		}
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(b, &positions) != nil || len(positions) > 64 {
			return page, errTraining
		}
	}
	page = SeriesPage{Run: r.Run, Points: []series.Point{}, GPU: make([][]MemorySample, len(r.LaunchDevices)), GapMS: readingGap.Milliseconds(), CheckedAt: time.Now().UnixMilli(), Warnings: []string{}}
	if r.StartedAt == nil {
		page.Warnings = append(page.Warnings, "尚无已确认的启动时间")
		page.Reset = true
		return page, nil
	}
	if err := page.readMemory(db, r); err != nil {
		return SeriesPage{}, err
	}
	page.readEvents(ctx, r, positions)
	return page, ctx.Err()
}

func (p *SeriesPage) readEvents(ctx context.Context, r model.TrainingRun, old []eventPosition) {
	p.Reset = len(old) > 0
	if r.DirectoryID == 0 {
		p.Warnings = append(p.Warnings, "未关联工作目录")
		return
	}
	scope, err := OpenWorkDirectory(ctx, r.DirectoryID, r.OwnerID, false)
	if err != nil {
		p.Warnings = append(p.Warnings, "工作目录不可用")
		return
	}
	defer scope.Close()
	root := "medai-" + r.Run + ".events"
	list, err := scope.List(root, false, false)
	if err != nil {
		p.Warnings = append(p.Warnings, "未找到可读的 TensorBoard 事件目录")
		return
	}
	var names []string
	for _, e := range list.Entries {
		if !e.IsDir && strings.HasPrefix(e.Name, "events.out.tfevents.") {
			names = append(names, e.Name)
		}
	}
	if len(names) == 0 {
		p.Warnings = append(p.Warnings, "暂无 TensorBoard 事件文件")
		return
	}
	if len(names) > 64 {
		p.Warnings = append(p.Warnings, "事件文件超过 64 个，请归档后读取")
		return
	}
	slices.Sort(names)
	next := make([]eventPosition, len(names))
	p.Reset = len(old) > len(names)
	// Pin every input before validating offsets, so replacement or truncation
	// invalidates the complete delta, including earlier files.
	type input struct {
		reader io.ReaderAt
		size   int64
	}
	files := make([]input, len(names))
	for i, name := range names {
		f, e, err := scope.Raw(path.Join(root, name))
		if err != nil {
			p.Reset = true
			p.Warnings = append(p.Warnings, "事件文件不可读")
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			p.Reset = true
			p.Warnings = append(p.Warnings, "事件文件状态未知")
			return
		}
		stat := info.Sys().(*syscall.Stat_t)
		key := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d/%d", r.Run, name, stat.Dev, stat.Ino)))
		next[i].File = fmt.Sprintf("%x", key[:12])
		files[i] = input{f, e.Size}
		if i < len(old) && (old[i].File != next[i].File || old[i].Offset < 0 || old[i].Offset > e.Size) {
			p.Reset = true
		}
	}
	if !p.Reset {
		copy(next, old)
	}
	var consumed int64
	for i, f := range files {
		if ctx.Err() != nil {
			return
		}
		if next[i].Offset == f.size {
			continue
		}
		if p.More || consumed >= 8<<20 || len(p.Points) >= 4096 {
			p.More = true
			break
		}
		page := series.Read(f.reader, f.size, next[i].Offset)
		consumed += page.Offset - next[i].Offset
		next[i].Offset = page.Offset
		p.Points = append(p.Points, page.Points...)
		if page.Warning != "" && !slices.Contains(p.Warnings, page.Warning) {
			p.Warnings = append(p.Warnings, page.Warning)
		}
		p.More = page.More
	}
	count := len(p.Points)
	p.Points = series.Merge(p.Points)
	p.duplicates = count != len(p.Points)
	p.positions = next
	b, _ := json.Marshal(next)
	p.Cursor = base64.RawURLEncoding.EncodeToString(b)
}

func (p *SeriesPage) readMemory(db *gorm.DB, r model.TrainingRun) error {
	if len(r.LaunchDevices) == 0 || r.Boot == "" {
		p.Warnings = append(p.Warnings, "没有启动设备记录")
		return nil
	}
	end := time.Now().UTC()
	if r.FinishedAt != nil {
		end = r.FinishedAt.UTC()
	}
	var allocations []model.GPUAllocation
	if err := db.Where("owner_id = ? AND node_id = ? AND instance_id = ? AND device IN ? AND started_at <= ? AND (released_at IS NULL OR released_at > ?)", r.OwnerID, r.NodeID, r.InstanceID, r.LaunchDevices, end, r.StartedAt.UTC()).Order("started_at").Find(&allocations).Error; err != nil {
		return err
	}
	remaining := 50000
	for _, a := range allocations {
		i := slices.Index(r.LaunchDevices, a.Device)
		if i < 0 {
			continue
		}
		q := db.Where("allocation_id = ? AND run = ? AND at BETWEEN ? AND ? AND at >= ?", a.ID, r.Boot, r.StartedAt.UTC(), end, a.StartedAt.UTC())
		if a.ReleasedAt != nil {
			q = q.Where("at < ?", a.ReleasedAt.UTC())
		}
		var rows []model.GPUReading
		if err := q.Order("at").Limit(remaining + 1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) > remaining {
			p.Warnings = append(p.Warnings, "显存样本超过 50000 条，后续数据未展示")
			rows = rows[:remaining]
		}
		for _, row := range rows {
			p.GPU[i] = append(p.GPU[i], MemorySample{row.At.UnixMilli(), row.Memory})
		}
		remaining -= len(rows)
	}
	return nil
}
