package instance

import (
	"context"
	"errors"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"golang.org/x/sys/unix"
	"testing"
)

func TestUnlimitedLibraryPolicy(t *testing.T) {
	l := limits{"private": {0: 100, 9: 50}, "public": {0: 1024}, "workspace": {0: 500}}
	t.Setenv("MEDAI_UNLIMITED_LIBRARIES", "1")
	for _, u := range []storageUsage{l.usage("private", 9), l.usage("private", 10), l.usage("public", 0)} {
		if !u.Unlimited || u.LimitGiB != 0 || u.Override {
			t.Fatal(u)
		}
	}
	if u := l.usage("workspace", 9); u.Unlimited || u.LimitGiB != 500 {
		t.Fatal(u)
	}
	t.Setenv("MEDAI_UNLIMITED_LIBRARIES", "")
	if u := l.usage("private", 9); u.Unlimited || u.LimitGiB != 50 || !u.Override {
		t.Fatal(u)
	}
}

func TestTransferQuotaRemaining(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		used uint64
		want int64
	}{
		{0, 2 * gib}, {gib + 1, gib - 1}, {2 * gib, 0}, {^uint64(0), 0},
	} {
		if got := transferRemaining(2, tc.used); got != tc.want {
			t.Errorf("used=%d remaining=%d want %d", tc.used, got, tc.want)
		}
	}
}

func TestTransferRejectsInvalidProject(t *testing.T) {
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	for _, tc := range []struct {
		kind  string
		owner uint
	}{
		{"legacy", 1}, {"workspace", 0}, {"private", 0}, {"public", 1}, {"private", maxRuntimeOwner + 1},
	} {
		if _, _, _, err := TransferCapacity(t.Context(), tc.kind, tc.owner); !errors.Is(err, ErrStorageQuota) {
			t.Errorf("%+v: %v", tc, err)
		}
		if s, err := TransferTarget(t.Context(), tc.kind, tc.owner, 0); s != nil || err == nil {
			t.Errorf("%+v accepted", tc)
		}
	}
}

func TestTransferTargetRejectsInvalidDirectory(t *testing.T) {
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	for _, tc := range []struct {
		kind       string
		owner, dir uint
	}{
		{"workspace", 1, 0}, {"private", 1, 1}, {"public", 0, 1},
	} {
		if s, err := TransferTarget(t.Context(), tc.kind, tc.owner, tc.dir); s != nil || err == nil {
			t.Errorf("%+v accepted", tc)
		}
	}
}

func TestTransferRequiresQuota(t *testing.T) {
	t.Setenv("MEDAI_PROJECT_QUOTA", "")
	if _, _, _, err := TransferCapacity(t.Context(), "private", 1); !errors.Is(err, ErrStorageQuota) {
		t.Fatal(err)
	}
	if _, err := TransferTarget(t.Context(), "public", 0, 0); !errors.Is(err, ErrStorageQuota) {
		t.Fatal(err)
	}
}

func TestTransferCanceledBeforeOpeningLibrary(t *testing.T) {
	t.Setenv("MEDAI_PROJECT_QUOTA", "1")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, err := TransferCapacity(ctx, "private", 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := TransferTarget(ctx, "private", 1, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestTransferSpacePinnedDevice(t *testing.T) {
	dir := t.TempDir()
	scope, err := filemanager.OpenWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	var stat unix.Stat_t
	if err := unix.Stat(dir, &stat); err != nil {
		t.Fatal(err)
	}
	disk, device, err := scope.TransferSpace()
	if err != nil || disk < 0 || device != uint64(stat.Dev) {
		t.Fatalf("disk=%d device=%d want=%d err=%v", disk, device, stat.Dev, err)
	}
}
