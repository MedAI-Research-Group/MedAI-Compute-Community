package instance

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
)

// Docker's ID survives a restart. Check the actual listening process even
// when the verifier is still blocked in a probe against the previous daemon.
func liveGPUGeneration(ctx context.Context, expected string) bool {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", strings.TrimPrefix(engineEndpoint(), "unix://"))
	if err != nil {
		return false
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return false
	}
	var peer *syscall.Ucred
	if raw.Control(func(fd uintptr) {
		peer, err = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}) != nil || err != nil || peer == nil || peer.Pid <= 1 {
		return false
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return false
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", peer.Pid))
	if err != nil || !strings.HasPrefix(string(stat), fmt.Sprintf("%d (dockerd) ", peer.Pid)) {
		return false
	}
	fields := strings.Fields(string(stat))
	return len(fields) > 21 && expected == fmt.Sprintf("%s:%d:%s", strings.TrimSpace(string(boot)), peer.Pid, fields[21])
}
