package resourceadmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestDuplicateProtectionAndCleanup(t *testing.T) {
	db, dir := fixture(t)
	t.Setenv("MEDAI_DATASET_HISTORY", "")
	if err := db.AutoMigrate(&DuplicateScan{}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := Duplicates(ctx, 2); !errors.Is(err, ErrDenied) {
		t.Fatal("member read", err)
	}
	if err := QueueDuplicates(ctx, 2, DuplicateRequest{Action: "scan"}); !errors.Is(err, ErrDenied) {
		t.Fatal("member scan", err)
	}
	newer := model.DatasetVersion{ID: 8, DatasetID: 5, Number: 2, Visibility: model.DatasetPublic, Size: 3, FileCount: 1}
	if err := db.Create(&newer).Error; err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, ".medai-versions/8/a.txt")
	drop := filepath.Join(dir, ".medai-versions/6/a.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(keep, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() duplicateSnapshot {
		t.Helper()
		s, e := findDuplicates(ctx, db, func(int) {})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	write("xyz")
	if s := scan(); len(s.Report.Candidates) != 0 {
		t.Fatal("same size, different contents", s)
	}
	write("abc")
	s := scan()
	if len(s.Plans) != 1 || s.Plans[0].Drop.ID != 6 || s.Plans[0].Keep.ID != 8 || s.Report.Reclaimable != s.Report.DuplicateBytes || s.Report.Reclaimable == 0 {
		t.Fatal(s)
	}
	write("123")
	if err := s.Plans[0].clean(ctx, db, 1); err == nil {
		t.Fatal("changed content")
	}
	write("abc")
	s = scan()
	stopped := "stopped"
	inst := model.Instance{ContainerStatus: &stopped, DatasetMounts: []model.DatasetMount{{Reference: "public:@v/6", Version: "v1", Visibility: model.DatasetPublic}}}
	if err := db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Plans[0].clean(ctx, db, 1); err == nil {
		t.Fatal("new mount")
	}
	if _, err := os.Stat(drop); err != nil {
		t.Fatal(err)
	}
	if other := scan(); len(other.Plans) != 1 || other.Plans[0].Keep.ID != 6 {
		t.Fatal("prefer mounted version", other)
	}
	if err := db.Delete(&inst).Error; err != nil {
		t.Fatal(err)
	}
	s = scan()
	item := s.Plans[0].Item
	save := func(when time.Time) DuplicateScan {
		s.Report.ScannedAt = &when
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		r := DuplicateScan{ID: 1, Next: nextScan(time.Now()), Payload: string(b)}
		if err := db.Save(&r).Error; err != nil {
			t.Fatal(err)
		}
		return r
	}
	clean := func(id, name string) error {
		return QueueDuplicates(ctx, 1, DuplicateRequest{Action: "clean", ID: id, Confirmation: name})
	}
	save(time.Now().Add(-8 * 24 * time.Hour))
	if clean(item.ID, item.Name) == nil {
		t.Fatal("expired")
	}
	s.Plans[0].Archive = "old"
	save(time.Now())
	if clean(item.ID, item.Name) == nil {
		t.Fatal("missing offline acknowledgement")
	}
	s.Plans[0].Archive = ""
	save(time.Now())
	if clean(item.ID, "wrong") == nil || clean("unknown", item.Name) == nil {
		t.Fatal("stale confirmation")
	}
	if err := clean(item.ID, item.Name); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, err := Duplicates(ctx, 1)
		if err != nil || status.Failure != "" || time.Now().After(deadline) {
			t.Fatal(err, status)
		}
		if status.Running == "" {
			if len(status.Candidates) != 0 || status.Reclaimable != 0 || status.Notice == "" {
				t.Fatal(status)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(drop); !os.IsNotExist(err) {
		t.Fatal("drop", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "abc" {
		t.Fatal("keep", err)
	}
	if clean(item.ID, item.Name) == nil {
		t.Fatal("replay")
	}
}

func TestDuplicateSchedule(t *testing.T) {
	sunday := time.Date(2027, 1, 2, 19, 0, 0, 0, time.UTC)
	if !nextScan(sunday.Add(-time.Second)).Equal(sunday) || !nextScan(sunday).Equal(sunday.AddDate(0, 0, 7)) {
		t.Fatal("Sunday 03:00 Beijing")
	}
	db, _ := fixture(t)
	if err := db.AutoMigrate(&DuplicateScan{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&DuplicateScan{ID: 1, Next: nextScan(time.Now()), Running: "clean", Payload: "{}"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { runDuplicateSchedule(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, e := Duplicates(t.Context(), 1)
		if e != nil || time.Now().After(deadline) {
			t.Fatal(status, e)
		}
		if status.Running == "" {
			if status.Failure == "" || status.Notice != "" {
				t.Fatal(status)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	// A missed schedule only enqueues a new scan, never a cleanup.
	if err := db.Model(&DuplicateScan{}).Where("id=1").Update("next", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	done = make(chan struct{})
	go func() { runDuplicateSchedule(ctx); close(done) }()
	deadline = time.Now().Add(5 * time.Second)
	for {
		status, e := Duplicates(t.Context(), 1)
		if e != nil || time.Now().After(deadline) {
			t.Fatal(status, e)
		}
		if status.ScannedAt != nil && status.Running == "" {
			if status.Failure != "" || status.Notice != "" || status.Checked != 1 || !status.Next.After(time.Now()) {
				t.Fatal(status)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}
