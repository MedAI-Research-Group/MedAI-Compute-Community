package instance

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/moby/moby/api/pkg/stdcopy"
)

func TestContainerLogStreams(t *testing.T) {
	const line = "plain test output\n"
	for _, tty := range []bool{false, true} {
		t.Run(fmt.Sprint("TTY=", tty), func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					w.Header().Set("API-Version", "1.45")
				case strings.HasSuffix(r.URL.Path, "/json"):
					fmt.Fprintf(w, `{"Config":{"Tty":%t}}`, tty)
				case strings.HasSuffix(r.URL.Path, "/logs"):
					if tty {
						fmt.Fprint(w, line)
					} else {
						// Docker multiplexes non-TTY output with an 8-byte frame header.
						var header [8]byte
						header[0] = byte(stdcopy.Stdout)
						binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
						_, _ = w.Write(header[:])
						_, _ = w.Write([]byte(line))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()
			address := strings.Replace(daemon.URL, "http://", "tcp://", 1)
			logs, err := (&DockerService{}).GetContainerLogs(context.Background(), &computenode.ComputeNode{DockerAddress: &address}, "fixture", "10")
			if err != nil || logs != line {
				t.Fatalf("container logs = %q, %v", logs, err)
			}
		})
	}
}
