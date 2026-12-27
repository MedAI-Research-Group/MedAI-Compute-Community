package instance

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
)

func TestFailedSnapshotCopyNeverStartsContainer(t *testing.T) {
	t.Setenv("MEDAI_PROJECT_QUOTA", "0")
	t.Setenv("MEDAI_NETWORK_SOCKET", "")
	if err := os.Unsetenv("MEDAI_NETWORK_SOCKET"); err != nil {
		t.Fatal(err)
	}
	var copies, starts, removes atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/_ping"):
			w.Header().Set("API-Version", "1.45")
		case strings.Contains(path, "/images/") && strings.HasSuffix(path, "/json"):
			fmt.Fprint(w, `{"Id":"fixture","Config":{}}`)
		case strings.HasSuffix(path, "/containers/create"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"Id":"candidate"}`)
		case strings.HasSuffix(path, "/candidate/archive"):
			copies.Add(1)
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"no space left on device"}`)
		case strings.HasSuffix(path, "/candidate/start"):
			starts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasSuffix(path, "/candidate"):
			removes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	layer, err := os.CreateTemp(t.TempDir(), "layer")
	if err != nil {
		t.Fatal(err)
	}
	defer layer.Close()
	if _, err := layer.WriteAt([]byte("snapshot"), 0); err != nil {
		t.Fatal(err)
	}
	address := strings.Replace(daemon.URL, "http://", "tcp://", 1)
	node := &computenode.ComputeNode{DockerAddress: &address}
	cfg := &ContainerConfig{Name: "restore", Image: "fixture", runtimeID: runtimeIDBase + 1, retainedPath: t.TempDir(), restore: &restoration{Snapshot: Snapshot{Digest: "fixture"}, layer: layer}}
	id, err := dockerService.CreateContainer(t.Context(), node, cfg)
	if err == nil || !strings.Contains(err.Error(), "恢复环境失败") || id != "" || copies.Load() != 1 || starts.Load() != 0 || removes.Load() != 1 {
		t.Fatalf("id=%q err=%v copies=%d starts=%d removals=%d", id, err, copies.Load(), starts.Load(), removes.Load())
	}
}
