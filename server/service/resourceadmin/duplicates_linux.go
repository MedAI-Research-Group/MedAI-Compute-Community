package resourceadmin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/datasetlibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type DuplicateItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Disk        string `json:"disk"`
	Keep        string `json:"keep"`
	KeepDisk    string `json:"keepDisk"`
	Files       int    `json:"files"`
	Size        int64  `json:"size"`
	Allocated   int64  `json:"allocated"`
	Blocked     string `json:"blocked"`
	LastVersion bool   `json:"lastVersion,omitempty"`
}
type DuplicateReport struct {
	ScannedAt      *time.Time      `json:"scannedAt"`
	Checked        int             `json:"checked"`
	Skipped        int             `json:"skipped"`
	History        bool            `json:"history"`
	Candidates     []DuplicateItem `json:"candidates"`
	DuplicateBytes int64           `json:"duplicateBytes"`
	Reclaimable    int64           `json:"reclaimable"`
}
type participant struct {
	ID, DatasetID, Number          uint
	Name, Disk, Digest, Registered string
	Size                           int64
	Files                          int
}

func (p participant) label() string { return fmt.Sprintf("%s · v%d", p.Name, p.Number) }
func (p participant) open() (*filemanager.Scope, error) {
	return filemanager.OpenPublicVersion(model.DatasetVersion{ID: p.ID, DatasetID: p.DatasetID, Visibility: model.DatasetPublic, Storage: p.Disk, InPlacePath: p.Registered})
}

type duplicatePlan struct {
	Item       DuplicateItem
	Keep, Drop participant
	Archive    string
	Proof      filemanager.TreeProof
}
type duplicateSnapshot struct {
	Report DuplicateReport
	Plans  []duplicatePlan
}

func (s *duplicateSnapshot) add(p duplicatePlan) {
	p.Item.ID = uuid.NewString()
	s.Report.Candidates = append(s.Report.Candidates, p.Item)
	s.Report.DuplicateBytes += p.Item.Allocated
	if p.Item.Blocked == "" {
		s.Report.Reclaimable += p.Item.Allocated
		s.Plans = append(s.Plans, p)
	}
}
func describe(v model.DatasetVersion, d model.Dataset) participant {
	return participant{v.ID, v.DatasetID, v.Number, d.Name, v.Storage, v.Digest, v.InPlacePath, v.Size, v.FileCount}
}

func current(db *gorm.DB, p participant) error {
	var v model.DatasetVersion
	var d model.Dataset
	var n int64
	if p.ID == 0 || p.DatasetID == 0 || db.Omit("Manifest").First(&v, p.ID).Error != nil || db.First(&d, p.DatasetID).Error != nil ||
		v.StorageMove != "" || v.OwnerID != 0 || d.OwnerID != 0 || v.Visibility != model.DatasetPublic || d.Visibility != model.DatasetPublic || describe(v, d) != p {
		return errChanged
	}
	if db.Model(&Move{}).Where("kind='dataset' AND resource_id=? AND status IN ?", p.DatasetID, activeStates).Count(&n).Error != nil || n != 0 {
		return errBusy
	}
	return nil
}

func prove(ctx context.Context, drop *filemanager.Scope, keep participant) (filemanager.TreeProof, error) {
	retained, err := keep.open()
	if err != nil {
		return filemanager.TreeProof{}, err
	}
	defer retained.Close()
	return drop.ProveTree(ctx, retained)
}

func historyIdle(db *gorm.DB, name string) bool {
	var instances []model.Instance
	return db.Select("dataset_mounts", "mounted_datasets").Find(&instances).Error == nil && filemanager.HistoryIdle(name, instances)
}

func (s *duplicateSnapshot) scanArchive(ctx context.Context, db *gorm.DB, name string, keepers []participant) {
	src, err := filemanager.OpenHistoryDir(name)
	if err != nil {
		s.Report.Skipped++
		return
	}
	defer src.Close()
	info, err := src.ProveTree(ctx, nil)
	if err != nil {
		s.Report.Skipped++
		return
	}
	s.Report.Checked++
	item := DuplicateItem{Kind: "history", Name: name, Disk: "hdd", Size: info.Size, Files: info.Files}
	for _, k := range keepers {
		if k.Files < info.Files || k.Size < info.Size {
			continue
		}
		proof, e := prove(ctx, src, k)
		if errors.Is(e, filemanager.ErrDifferent) {
			continue
		}
		if e != nil {
			s.Report.Skipped++
			continue
		}
		item.Keep, item.KeepDisk, item.Allocated = k.label(), k.Disk, proof.Blocks
		if !historyIdle(db, name) {
			item.Blocked = "存在旧路径引用、别名或引用状态无法核实"
		}
		s.add(duplicatePlan{Item: item, Keep: k, Archive: name, Proof: proof})
		return
	}
	item.Blocked = "没有完整匹配的公开版本，保留原目录"
	s.add(duplicatePlan{Item: item})
}

func findDuplicates(ctx context.Context, db *gorm.DB, progress func(int)) (duplicateSnapshot, error) {
	var out duplicateSnapshot
	var versions []model.DatasetVersion
	var datasets []model.Dataset
	if db.Find(&datasets).Error != nil || db.Omit("Manifest").Order("id DESC").Find(&versions).Error != nil {
		return out, errStore
	}
	byID := map[uint]model.Dataset{}
	for _, d := range datasets {
		byID[d.ID] = d
	}
	counts := map[uint]int{}
	registered := map[uint]bool{}
	for _, v := range versions {
		counts[v.DatasetID]++
		if v.InPlacePath != "" {
			registered[v.DatasetID] = true
		}
	}
	var candidates []participant
	protected := map[uint]string{}
	// Only compare existing manifest receipts for private libraries. Never read
	// private data for an administrator or offer to remove someone else's files.
	receipts := map[string]participant{}
	for _, v := range versions {
		d, ok := byID[v.DatasetID]
		if !ok || v.StorageMove != "" || v.Size <= 0 || v.FileCount <= 0 || d.Visibility != v.Visibility || d.OwnerID != v.OwnerID {
			out.Report.Skipped++
			continue
		}
		p := describe(v, d)
		out.Report.Checked++
		if v.Visibility == model.DatasetPrivate {
			if len(p.Digest) != 64 {
				out.Report.Skipped++
				continue
			}
			key := fmt.Sprintf("%d/%s/%d/%d", v.OwnerID, p.Digest, p.Size, p.Files)
			if keeper, ok := receipts[key]; ok {
				out.add(duplicatePlan{Item: DuplicateItem{Kind: "private", Name: p.label(), Disk: p.Disk, Keep: keeper.label(), KeepDisk: keeper.Disk, Files: p.Files, Size: p.Size, Blocked: "同一账号的私有版本清单一致，须由归属人处理"}})
			} else {
				receipts[key] = p
			}
			continue
		}
		if v.Visibility != model.DatasetPublic || v.OwnerID != 0 || current(db, p) != nil {
			out.Report.Skipped++
			continue
		}
		if registered[p.DatasetID] {
			protected[p.ID] = "含原地登记版本的数据集受保护"
		} else if datasetlibrary.StorageIdle(db, v) != nil {
			protected[p.ID] = "存在实例挂载、传输或审批，请解除后重新扫描"
		}
		candidates = append(candidates, p)
	}
	// Prefer a protected or SSD copy and never use a cleanup target as keeper.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if (protected[a.ID] == "") != (protected[b.ID] == "") {
			return protected[a.ID] != ""
		}
		return a.Disk == "ssd" && b.Disk != "ssd"
	})
	var keepers []participant
	for i, p := range candidates {
		progress(i)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		duplicate := false
		for _, k := range keepers {
			if p.Size != k.Size || p.Files != k.Files {
				continue
			}
			src, err := p.open()
			if err != nil {
				out.Report.Skipped++
				break
			}
			proof, err := prove(ctx, src, k)
			src.Close()
			if errors.Is(err, filemanager.ErrDifferent) {
				continue
			}
			if err != nil || proof.Files != p.Files || proof.Size != p.Size {
				out.Report.Skipped++
				break
			}
			item := DuplicateItem{Kind: "public", Name: p.label(), Disk: p.Disk, Keep: k.label(), KeepDisk: k.Disk, Files: p.Files, Size: p.Size, Allocated: proof.Blocks, Blocked: protected[p.ID], LastVersion: counts[p.DatasetID] == 1}
			out.add(duplicatePlan{Item: item, Keep: k, Drop: p, Proof: proof})
			duplicate = true
			break
		}
		if !duplicate {
			keepers = append(keepers, p)
		}
	}
	names, skipped, err := filemanager.HistoryDirs()
	if errors.Is(err, filemanager.ErrHistoryStaged) {
		return out, Message("历史目录存在上次清理的暂存项，请先由运维人员核对，禁止直接删除")
	}
	out.Report.History = err == nil
	out.Report.Skipped += skipped
	if err == nil {
		for _, name := range names {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			progress(out.Report.Checked)
			out.scanArchive(ctx, db, name, keepers)
		}
	}
	now := time.Now().UTC()
	out.Report.ScannedAt = &now
	return out, ctx.Err()
}

func (p participant) matches(dev, ino uint64) bool {
	root, err := p.open()
	if err != nil {
		return false
	}
	defer root.Close()
	return root.MatchesRoot(dev, ino)
}
func (p duplicatePlan) clean(ctx context.Context, db *gorm.DB, actor uint) error {
	guard := func(tx *gorm.DB) error {
		if !allowed(tx, actor, true) {
			return ErrDenied
		}
		if err := current(tx, p.Keep); err != nil {
			return err
		}
		if !p.Keep.matches(p.Proof.KeepDev, p.Proof.KeepInode) {
			return errChanged
		}
		if p.Archive != "" {
			if !historyIdle(tx, p.Archive) {
				return errBusy
			}
			return nil
		}
		if p.Drop.ID == p.Keep.ID || p.Drop.Registered != "" || !p.Drop.matches(p.Proof.Dev, p.Proof.Inode) {
			return errChanged
		}
		var n int64
		if tx.Model(&model.DatasetVersion{}).Where("dataset_id=?", p.Drop.DatasetID).Count(&n).Error != nil || (n == 1) != p.Item.LastVersion {
			return errChanged
		}
		return current(tx, p.Drop)
	}
	if p.Item.Blocked != "" || p.Proof.Files <= 0 || p.Proof.Seal == "" {
		return errChanged
	}
	if err := guard(db); err != nil {
		return err
	}
	if p.Archive != "" {
		// Quarantine the exact inode. Reopen and hash it at the isolated name,
		// restoring it without replacement on failed verification.
		src, finish, err := filemanager.StageHistory(p.Archive, p.Proof)
		if err != nil {
			return errChanged
		}
		proof, err := prove(ctx, src, p.Keep)
		src.Close()
		if err != nil || proof != p.Proof || filemanager.WithDatasetMutation(func() error { return guard(db) }) != nil || ctx.Err() != nil {
			if finish(false) != nil {
				return Message("历史目录还原失败，请管理员检查暂存目录")
			}
			return errChanged
		}
		if err = finish(true); err != nil {
			return Message("历史目录清理未完成，请检查暂存目录")
		}
		return nil
	}
	viewer := datasetlibrary.Viewer{ID: actor, Admin: true}
	impact, err := viewer.Impact(ctx, p.Drop.DatasetID, p.Drop.ID)
	if err != nil || impact.Mounts+impact.Transfers != 0 || impact.Reviews != 0 {
		return errBusy
	}
	src, err := p.Drop.open()
	if err != nil {
		return errChanged
	}
	proof, err := prove(ctx, src, p.Keep)
	src.Close()
	if err != nil || proof != p.Proof || ctx.Err() != nil {
		return errChanged
	}
	if err = viewer.DeleteDuplicate(ctx, p.Drop.DatasetID, p.Drop.ID, impact.Confirmation, guard); err != nil {
		return Message("清理未完成，版本状态或引用可能已变化，请刷新核对")
	}
	return nil
}
