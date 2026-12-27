package filemanager

import (
	"errors"
	"syscall"
)

// StorageFailure returns only fixed audit codes and safe client messages.
// Callers may pass wrapped filesystem errors without exposing their paths.
func StorageFailure(err error) (reason, message string) {
	switch {
	case errors.Is(err, syscall.EDQUOT):
		return "quota_exceeded", "已达到存储硬配额，请先下载或清理文件再重试"
	case errors.Is(err, syscall.ENOSPC):
		return "storage_full", "存储空间不足，请清理文件或联系管理员扩容"
	default:
		return "", ""
	}
}
