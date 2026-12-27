package instance

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCompleteWorkDirectoryCopyDuringAuditWrite(t *testing.T) {
	database := filepath.Join(t.TempDir(), "copy.db")
	open := func(dsn string) *gorm.DB {
		t.Helper()
		db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return db
	}
	db := open(database)
	audits := open(database + "?_pragma=busy_timeout(0)")
	if err := db.AutoMigrate(&instanceModel.WorkDirectory{}, &instanceModel.WorkDirectoryCopy{}, &system.SysOperationRecord{}); err != nil {
		t.Fatal(err)
	}

	owner := uint(42)
	source := instanceModel.WorkDirectory{Name: "Training output", Path: "/source", OwnerID: &owner, NodeID: 3}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	job := instanceModel.WorkDirectoryCopy{
		SourceID: source.ID, DestinationName: "Copy of training output",
		DestinationPath: "/copy", Status: instanceModel.WorkCopyRunning,
	}
	if err := db.Create(&job).Error; err != nil {
		t.Fatal(err)
	}

	// Interleave the copy request's audit write with publication's first read.
	// If the worker only holds a read lock, the audit can hold the writer lock
	// and make SQLite reject the worker's attempt to upgrade its transaction.
	var auditTx *gorm.DB
	t.Cleanup(func() {
		if auditTx != nil {
			auditTx.Rollback()
		}
	})
	interleaved := false
	if err := db.Callback().Query().After("gorm:query").Register("test:interleave_audit", func(_ *gorm.DB) {
		if interleaved {
			return
		}
		interleaved = true
		var visible instanceModel.WorkDirectoryCopy
		if err := audits.First(&visible, job.ID).Error; err != nil ||
			visible.Status != instanceModel.WorkCopyRunning || visible.DestinationID != nil || visible.FinishedAt != nil {
			t.Errorf("uncommitted publication is visible to a reader: %+v, %v", visible, err)
		}
		auditTx = audits.Begin()
		err := auditTx.Create(&system.SysOperationRecord{Method: "POST", Path: "/api/workDirectories/copy"}).Error
		if err != nil {
			auditTx.Rollback()
			auditTx = nil
			if !strings.Contains(err.Error(), "SQLITE_BUSY") {
				t.Errorf("unexpected audit write error: %v", err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}

	if err := completeWorkDirectoryCopy(db, job); err != nil {
		t.Fatalf("publishing a copied directory with an interleaved audit write: %v", err)
	}
	if !interleaved {
		t.Fatal("the test did not attempt the concurrent audit write")
	}
	var completed instanceModel.WorkDirectoryCopy
	if err := db.First(&completed, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if completed.Status != instanceModel.WorkCopyCompleted || completed.DestinationID == nil || completed.FinishedAt == nil {
		t.Fatalf("incomplete publication: %+v", completed)
	}
	var destination instanceModel.WorkDirectory
	if err := db.First(&destination, *completed.DestinationID).Error; err != nil {
		t.Fatal(err)
	}
	if destination.OwnerID == nil || *destination.OwnerID != owner || destination.NodeID != source.NodeID ||
		destination.Name != job.DestinationName || destination.Path != job.DestinationPath || destination.IdleSince == nil {
		t.Fatalf("unexpected copied directory: %+v", destination)
	}

	// A name conflict must roll the completion transition back.
	conflict := instanceModel.WorkDirectoryCopy{
		SourceID: source.ID, DestinationName: destination.Name,
		DestinationPath: "/conflict", Status: instanceModel.WorkCopyRunning,
	}
	if err := db.Create(&conflict).Error; err != nil {
		t.Fatal(err)
	}
	if err := completeWorkDirectoryCopy(db, conflict); !errors.Is(err, ErrWorkDirectoryNameTaken) {
		t.Fatalf("expected a name conflict, got %v", err)
	}
	var unchanged instanceModel.WorkDirectoryCopy
	if err := db.First(&unchanged, conflict.ID).Error; err != nil {
		t.Fatal(err)
	}
	if unchanged.Status != instanceModel.WorkCopyRunning || unchanged.DestinationID != nil || unchanged.FinishedAt != nil {
		t.Fatalf("failed publication did not roll back: %+v", unchanged)
	}
}
