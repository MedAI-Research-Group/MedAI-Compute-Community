package filemanager

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestStorageFailure(t *testing.T) {
	for _, tc := range []struct {
		errno  syscall.Errno
		reason string
		hint   string
	}{
		{syscall.EDQUOT, "quota_exceeded", "硬配额"},
		{syscall.ENOSPC, "storage_full", "存储空间不足"},
		{syscall.EIO, "", ""},
	} {
		err := &os.PathError{Op: "write", Path: "/private/synthetic", Err: tc.errno}
		reason, message := StorageFailure(err)
		if reason != tc.reason || !strings.Contains(message, tc.hint) || strings.Contains(message, err.Path) ||
			(tc.reason == "" && message != "") {
			t.Errorf("%v: unexpected reason or unsafe message (%q)", tc.errno, reason)
		}
	}
}
