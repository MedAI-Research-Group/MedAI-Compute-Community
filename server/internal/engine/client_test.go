package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func TestDockerClient(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("TLS=%t", secure), func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if (r.TLS != nil) != secure {
					t.Errorf("unexpected transport")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "HEAD /_ping", "GET /_ping":
					w.Header().Set("API-Version", "1.45")
				case "GET /v1.45/containers/demo/json":
					if r.URL.Query().Has("size") {
						t.Error("unexpected filesystem scan")
					}
					fmt.Fprint(w, `{"Id":"demo","State":{"Status":"running","Running":true},"HostConfig":{"Dns":["192.0.2.53"]},"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"192.0.2.4"}}}}`)
				case "GET /v1.45/containers/missing/json":
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, `{"message":"no such container"}`)
				case "POST /v1.45/containers/demo/stop":
					if r.URL.Query().Get("t") != "12" {
						t.Errorf("stop timeout lost: %s", r.URL.RawQuery)
					}
					w.WriteHeader(http.StatusNoContent)
				case "DELETE /v1.45/containers/demo":
					if r.URL.Query().Get("v") != "1" || r.URL.Query().Has("force") {
						t.Errorf("unsafe removal: %s", r.URL.RawQuery)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.Error(w, "unexpected request", http.StatusBadRequest)
				}
			})
			start := httptest.NewServer
			if secure {
				start = httptest.NewTLSServer
			}
			srv := start(handler)
			defer srv.Close()
			opts := []client.Opt{client.WithHost("tcp://" + srv.Listener.Addr().String())}
			if secure {
				opts = append(opts, client.WithHTTPClient(srv.Client()))
			}
			cli, err := New(opts...)
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c, err := cli.Inspect(ctx, "demo")
			if err != nil {
				t.Fatal(err)
			}
			if c.ID != "demo" || c.State == nil || !c.State.Running || c.HostConfig == nil || len(c.HostConfig.DNS) != 1 || c.HostConfig.DNS[0].String() != "192.0.2.53" || c.NetworkSettings == nil {
				t.Fatal("incomplete inspect result")
			}
			if endpoint := c.NetworkSettings.Networks["bridge"]; endpoint == nil || endpoint.IPAddress.String() != "192.0.2.4" {
				t.Fatal("invalid bridge address")
			}
			if _, err = cli.Inspect(ctx, "missing"); !errdefs.IsNotFound(err) {
				t.Fatalf("unclassified missing container: %v", err)
			}
			timeout := 12
			if err = cli.Stop(ctx, "demo", client.ContainerStopOptions{Timeout: &timeout}); err != nil {
				t.Fatal(err)
			}
			if err = cli.Remove(ctx, "demo", client.ContainerRemoveOptions{RemoveVolumes: true}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
