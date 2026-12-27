package instance

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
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
						_, _ = stdcopy.NewStdWriter(w, stdcopy.Stdout).Write([]byte(line))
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
