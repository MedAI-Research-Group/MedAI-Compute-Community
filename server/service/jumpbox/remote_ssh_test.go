package jumpbox

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func checkRemoteDestinations(t *testing.T, client *ssh.Client) {
	t.Helper()
	for _, target := range []string{"192.0.2.1:40123", "127.0.0.1:22", "localhost.example:40123", "127.0.0.1:40123", "localhost:40123"} {
		conn, err := client.Dial("tcp", target)
		if err == nil {
			conn.Close()
			t.Fatalf("unverified instance reached %s", target)
		}
		var rejected *ssh.OpenChannelError
		if !errors.As(err, &rejected) || rejected.Reason != ssh.Prohibited {
			t.Fatalf("expected explicit policy rejection for %s, got %v", target, err)
		}
		allowedDestination := target == "127.0.0.1:40123" || target == "localhost:40123"
		if strings.Contains(rejected.Message, "instance access") != allowedDestination {
			t.Fatalf("wrong recovery instructions for %s: %v", target, err)
		}
	}
}
