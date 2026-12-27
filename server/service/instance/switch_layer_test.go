package instance

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestSwitchLayerPreservesMemberFiles(t *testing.T) {
	var src, dst bytes.Buffer
	tw := tar.NewWriter(&src)
	for _, name := range []string{"home/member/bin/run", "data/checkpoint", "datasets/private/file", "models/private/1/2/weight.pt", "usr/bin/image-file"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0750, Uid: 1000001, Gid: 1000001, Size: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("test")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	changes := []container.FilesystemChange{{Path: "/home/member/bin/run", Kind: container.ChangeAdd}, {Path: "/models/private/1/2/weight.pt", Kind: container.ChangeAdd}}
	if err := copySwitchLayer(&src, &dst, changes, 1000001); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&dst)
	h, err := tr.Next()
	if err != nil || h.Name != "home/member/bin/run" || h.Mode != 0750 || h.Uid != 1000001 || h.Gid != 1000001 {
		t.Fatal(h, err)
	}
	data, err := io.ReadAll(tr)
	if err != nil || string(data) != "test" {
		t.Fatal(string(data), err)
	}
	if _, err = tr.Next(); err != io.EOF {
		t.Fatal("included mount or unchanged image file")
	}
}

func TestSwitchLayerSkipsOnlyGPUGeneratedEntries(t *testing.T) {
	const uid = 1000002
	const lib = "usr/lib/x86_64-linux-gnu/libcuda.so"
	const loader = "/lib/x86_64-linux-gnu\n/usr/lib/x86_64-linux-gnu\n/lib\n/usr/lib\n"
	var src, dst bytes.Buffer
	tw := tar.NewWriter(&src)
	var changes []container.FilesystemChange
	for _, h := range []tar.Header{
		{Name: "etc/ld.so.cache", Mode: 0644, Size: 3},
		{Name: "var/cache/ldconfig/aux-cache", Mode: 0600, Size: 3},
		{Name: "usr/bin/nvidia-smi", Mode: 0755},
		{Name: "usr/lib/firmware/nvidia/620.70.06/gsp_ga10x.bin", Mode: 0644},
		{Name: lib + ".620.70.06", Mode: 0644},
		{Name: lib + ".1", Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: "libcuda.so.620.70.06"},
		{Name: "etc/ld.so.conf.d/zz-nvcr-123.conf", Mode: 0644, Size: int64(len(loader))},
		{Name: "home/member/run", Mode: 0700, Uid: uid, Gid: uid, Size: 3},
	} {
		kind := container.ChangeAdd
		if strings.HasSuffix(h.Name, "cache") {
			kind = container.ChangeModify
		}
		changes = append(changes, container.FilesystemChange{Path: "/" + h.Name, Kind: kind})
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			body := "run"
			if strings.HasSuffix(h.Name, ".conf") {
				body = loader
			}
			if _, err := io.WriteString(tw, body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := copySwitchLayer(bytes.NewReader(src.Bytes()), io.Discard, changes, uid); err == nil {
		t.Fatal("accepted root cache without a verified GPU source")
	}
	manifest := make(map[string]layerEntry)
	if err := streamSwitchLayer(t.Context(), &src, &dst, changes, uid, manifest, 1); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&dst)
	h, err := tr.Next()
	if err != nil || h.Name != "home/member/run" || h.Mode != 0700 || h.Uid != uid || h.Gid != uid || len(manifest) != 1 {
		t.Fatal(h, err, manifest)
	}
	if data, err := io.ReadAll(tr); err != nil || string(data) != "run" {
		t.Fatal(data, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatal("copied a host driver or cache", err)
	}
}

func TestSwitchProgressWhileStreaming(t *testing.T) {
	const uid = 1000001
	ctx, finish := trackSwitch(t.Context(), 1, 7, "hold")
	defer finish()
	switchStage(ctx, "copying")
	src, writer := io.Pipe()
	defer writer.Close()
	done := make(chan error, 1)
	changes := []container.FilesystemChange{
		{Path: "/usr/bin/nvidia-smi", Kind: container.ChangeAdd},
		{Path: "/home/member/file", Kind: container.ChangeAdd},
		{Path: "/data/model", Kind: container.ChangeAdd},
	}
	go func() {
		defer src.Close()
		done <- streamSwitchLayer(ctx, src, io.Discard, changes, uid, make(map[string]layerEntry), 1)
	}()
	tw := tar.NewWriter(writer)
	for _, h := range []tar.Header{
		{Name: "usr/bin/nvidia-smi", Mode: 0644},
		{Name: "home/member/file", Mode: 0600, Uid: uid, Gid: uid, Size: 128 << 10},
	} {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	chunk := make([]byte, 64<<10)
	if _, err := tw.Write(chunk); err != nil {
		t.Fatal(err)
	}
	// The NVIDIA placeholder was processed but the member file is incomplete.
	p, ok := ReadSwitchProgress(1, 7, "hold")
	if !ok || p.Stage != "copying" || p.TotalEntries != 2 || p.Entries != 1 || p.ScannedBytes <= 1024 {
		t.Fatalf("mid-copy progress: %+v", p)
	}
	if _, err := tw.Write(chunk); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if end, _ := ReadSwitchProgress(1, 7, "hold"); end.Entries != 2 || end.ScannedBytes != 1024+2*int64(len(chunk)) {
		t.Fatalf("final progress: %+v", end)
	}
	switchStage(ctx, "verifying")
	if next, _ := ReadSwitchProgress(1, 7, "hold"); next != (SwitchProgress{Stage: "verifying"}) {
		t.Fatalf("stale counters: %+v", next)
	}
}

func TestSwitchLayerRejectsUnexpectedDriverFiles(t *testing.T) {
	const lib = "usr/lib/x86_64-linux-gnu/libcuda.so"
	for _, h := range []tar.Header{
		{Name: lib, Typeflag: tar.TypeReg, Mode: 0644, Size: 1},
		{Name: lib, Typeflag: tar.TypeReg, Mode: 04644},
		{Name: lib, Typeflag: tar.TypeReg, Mode: 0644, Gid: 1000002},
		{Name: lib, Typeflag: tar.TypeReg, Mode: 0644, Xattrs: map[string]string{"security.capability": "test"}},
		{Name: lib, Typeflag: tar.TypeSymlink, Linkname: "/data/libcuda.so.1"},
		{Name: lib, Typeflag: tar.TypeSymlink, Linkname: "libnvidia-ml.so.1"},
		{Name: lib + ".bak", Typeflag: tar.TypeReg, Mode: 0644},
		{Name: "etc/ld.so.cache", Typeflag: tar.TypeSymlink, Linkname: "config"},
		{Name: "etc/ld.so.preload", Typeflag: tar.TypeReg, Mode: 0644},
		{Name: "usr/bin/nvidia-smi", Typeflag: tar.TypeChar, Mode: 0755},
		{Name: "usr/bin/nvidia-xconfig", Typeflag: tar.TypeReg, Mode: 0644, Size: 1},
		{Name: "run/nvidia-persistenced/socket", Typeflag: tar.TypeFifo, Mode: 0644},
		{Name: "etc/OpenCL/vendors/nvidia.icd", Typeflag: tar.TypeReg, Mode: 0666},
		{Name: "usr/lib/firmware/nvidia/620.70.06/ucodes_other.bin", Typeflag: tar.TypeReg, Mode: 0644},
		{Name: "usr/lib/x86_64-linux-gnu/libnvidia-imex.so.1", Typeflag: tar.TypeSymlink, Mode: 0777, Linkname: "libnvidia-cfg.so.1"},
	} {
		for _, kind := range []container.ChangeType{container.ChangeAdd, container.ChangeModify} {
			if gpuRuntimeArtifact(h.Name, &h, kind) {
				t.Fatalf("accepted unexpected entry %+v", h)
			}
		}
	}
}

const nvidiaProfilePath = "etc/nvidia/nvidia-application-profiles-rc.d/10-container.conf"

func nvidiaProfileBody(mask string) string {
	return `{"profiles":[{"name":"_container_","settings":["EGLVisibleDGPUDevices",` + mask + `]}],"rules":[{"pattern":[],"profile":"_container_"}]}`
}

func TestSwitchLayerNvidia620(t *testing.T) {
	const ldPaths = "/lib/x86_64-linux-gnu\n/usr/lib/x86_64-linux-gnu\n/lib\n/usr/lib\n"
	const conf = "etc/ld.so.conf.d/zz-nvcr-2199776590.conf"
	for _, tc := range []struct {
		name, body string
		mode       int64
		allowed    bool
	}{
		{"usr/bin/nvidia-smi", "", 0644, true},
		{"usr/bin/nvidia-xconfig", "", 0644, true},
		{"etc/OpenCL/vendors/nvidia.icd", "", 0644, true},
		{"run/nvidia-persistenced/socket", "", 0644, true},
		{"usr/lib/firmware/nvidia/620.70.06/ucodes_ga10x.bin", "", 0644, true},
		{"usr/lib/x86_64-linux-gnu/libnvidia-fmdrv.so.620.70.06", "", 0644, true},
		{"usr/lib/x86_64-linux-gnu/libnvidia-imex.so.620.70.06", "", 0644, true},
		{"usr/lib/x86_64-linux-gnu/libnvidia-nvvm70.so.620.70.06", "", 0644, true},
		{conf, ldPaths, 0644, true},
		{nvidiaProfilePath, nvidiaProfileBody("0x1"), 0444, true},
		{nvidiaProfilePath, nvidiaProfileBody("0x80"), 0444, true},
		{conf, strings.ReplaceAll(ldPaths, "/lib", "/tmp"), 0644, false},
		{conf, ldPaths, 0664, false}, {conf + ".bak", ldPaths, 0644, false},
		{nvidiaProfilePath, nvidiaProfileBody("0x80"), 0644, false},
	} {
		for _, count := range []int{1, 0} {
			for _, kind := range []container.ChangeType{container.ChangeAdd, container.ChangeModify} {
				checkSwitchRuntimeEntry(t, tc.name, tc.body, tc.mode, kind, count, tc.allowed && count > 0 && kind == container.ChangeAdd)
			}
		}
	}
}

func TestSwitchLayerNvidiaProfile(t *testing.T) {
	for _, tc := range []struct {
		body    string
		count   int
		allowed bool
	}{
		{nvidiaProfileBody("0x8000000000000000"), 1, true},
		{nvidiaProfileBody("0x81"), 2, true},
		{nvidiaProfileBody("0xa"), 2, true},
		{nvidiaProfileBody("0x81"), 1, false},
		{nvidiaProfileBody("0x1"), 2, false},
		{nvidiaProfileBody("0x0"), 0, false},
		{nvidiaProfileBody("0x0"), 1, false},
		{nvidiaProfileBody("0x01"), 1, false},
		{nvidiaProfileBody("0X1"), 1, false},
		{nvidiaProfileBody("0xA"), 2, false},
		{nvidiaProfileBody("1"), 1, false},
		{nvidiaProfileBody("0x"), 1, false},
		{nvidiaProfileBody("0x10000000000000000"), 1, false},
		{strings.Replace(nvidiaProfileBody("0x1"), "_container_", "_modified_", 1), 1, false},
		{nvidiaProfileBody("0x1") + "\n", 1, false},
		{nvidiaProfileBody("0x1") + "{}", 1, false},
	} {
		checkSwitchRuntimeEntry(t, nvidiaProfilePath, tc.body, 0444, container.ChangeAdd, tc.count, tc.allowed)
	}
}

func checkSwitchRuntimeEntry(t *testing.T, name, body string, mode int64, kind container.ChangeType, count int, allowed bool) {
	t.Helper()
	var src bytes.Buffer
	tw := tar.NewWriter(&src)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	changes := []container.FilesystemChange{{Path: "/" + name, Kind: kind}}
	for _, manifest := range []map[string]layerEntry{nil, make(map[string]layerEntry)} {
		var dst bytes.Buffer
		err := streamSwitchLayer(t.Context(), bytes.NewReader(src.Bytes()), &dst, changes, 1000007, manifest, count)
		if (err == nil) != allowed {
			t.Errorf("entry %s mode=%o body=%q GPUs=%d kind=%v preflight=%t allowed=%t err=%v", name, mode, body, count, kind, manifest == nil, allowed, err)
		}
		if err == nil {
			if _, e := tar.NewReader(&dst).Next(); e != io.EOF || len(manifest) != 0 {
				t.Errorf("runtime artifact %s body=%q was copied or recorded", name, body)
			}
		}
	}
}

func TestSwitchLayerRejectsUnrecoverableDiff(t *testing.T) {
	for _, tc := range []struct {
		kind         container.ChangeType
		name, target string
	}{
		{container.ChangeDelete, "/opt/removed", ""},
		{container.ChangeAdd, "/tmp/link", "../../data/private"},
		{container.ChangeAdd, "/tmp/link", "/models/private/1/2/weight.pt"},
		{container.ChangeAdd, "/home/missing", ""},
	} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if tc.target != "" {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "tmp/link", Linkname: tc.target, Uid: 1000001, Gid: 1000001}); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := copySwitchLayer(&buf, io.Discard, []container.FilesystemChange{{Path: tc.name, Kind: tc.kind}}, 1000001); err == nil {
			t.Fatal("accepted unsafe change", tc)
		}
	}
}

func TestSwitchLayerPreflightBeforeStop(t *testing.T) {
	for _, reason := range []string{"delete", "permission", "export error"} {
		t.Run(reason, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "docker.sock")
			ln, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("MEDAI_ENGINE_SOCKET", socket)
			var writes, exports atomic.Int32
			daemon := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					writes.Add(1)
					http.Error(w, "unexpected write", 500)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/_ping"):
					w.Header().Set("API-Version", "1.45")
				case strings.HasSuffix(r.URL.Path, "/old/json"):
					fmt.Fprintf(w, `{"Id":"old","Image":"sha256:%s","State":{"Running":true,"Status":"running","StartedAt":"boot"},"Config":{},"HostConfig":{"DeviceRequests":[{"Driver":"nvidia","DeviceIDs":["GPU-1"]}]}}`, strings.Repeat("a", 64))
				case strings.HasSuffix(r.URL.Path, "/old/changes"):
					if reason == "delete" {
						io.WriteString(w, `[{"Path":"/opt/removed","Kind":2}]`)
						return
					}
					io.WriteString(w, `[{"Path":"/usr/bin/nvidia-smi","Kind":1}]`)
				case strings.HasSuffix(r.URL.Path, "/old/export"):
					exports.Add(1)
					if reason == "export error" {
						http.Error(w, "unavailable", 500)
						return
					}
					w.Header().Set("Content-Type", "application/x-tar")
					tw := tar.NewWriter(w)
					tw.WriteHeader(&tar.Header{Name: "usr/bin/nvidia-smi", Mode: 04644})
					tw.Close()
				default:
					http.NotFound(w, r)
				}
			})}
			go daemon.Serve(ln)
			t.Cleanup(func() { daemon.Close() })
			node := computenode.ComputeNode{DockerAddress: ptr(localDockerAddress)}
			userID, workID := int64(7), uint(3)
			inst := model.Instance{ContainerId: ptr("old"), UserId: &userID, WorkDirectoryID: &workID, ProvisionedSpec: &model.ResourceSpec{GpuCount: 1}, GPUDeviceIDs: []string{"GPU-1"}}
			spec := instanceSpec{ResourceSpec: model.ResourceSpec{SystemDiskGb: 20}}
			err = replaceContainer(t.Context(), &inst, &node, spec, nil, "boot", switchHold{})
			if err == nil || !strings.Contains(err.Error(), "原实例未停机") || writes.Load() != 0 || (exports.Load() == 0) != (reason == "delete") {
				t.Fatalf("preflight err=%v, writes=%d, exports=%d", err, writes.Load(), exports.Load())
			}
		})
	}
}

func TestSwitchLayerRejectsCorruptCopy(t *testing.T) {
	for _, corrupt := range []bool{true, false} {
		daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/old/changes"):
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `[{"Path":"/home/member/run","Kind":1}]`)
			case strings.HasSuffix(r.URL.Path, "/export"):
				w.Header().Set("Content-Type", "application/x-tar")
				tw := tar.NewWriter(w)
				tw.WriteHeader(&tar.Header{Name: "home/member/run", Mode: 0700, Uid: 1000001, Gid: 1000001, Size: 3})
				if corrupt && strings.Contains(r.URL.Path, "/new/") {
					tw.Write([]byte("bad"))
				} else {
					tw.Write([]byte("run"))
				}
				tw.Close()
			case strings.HasSuffix(r.URL.Path, "/new/archive"):
				io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		cli, err := engine.New(client.WithHost(strings.Replace(daemon.URL, "http://", "tcp://", 1)), client.WithAPIVersion("1.45"))
		if err != nil {
			t.Fatal(err)
		}
		err = transferSwitchLayer(context.Background(), cli, "old", "new", 1000001, 0)
		cli.Close()
		daemon.Close()
		if corrupt != (err != nil) {
			t.Fatalf("corrupt=%v, err=%v", corrupt, err)
		}
	}
}

func TestSwitchLayerPreservesVirtualenvInterpreter(t *testing.T) {
	var src, dst bytes.Buffer
	tw := tar.NewWriter(&src)
	h := &tar.Header{Name: "home/member/venv/bin/python3", Typeflag: tar.TypeSymlink, Linkname: "/usr/bin/python3", Mode: 0777, Uid: 1000001, Gid: 1000001}
	if err := tw.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := copySwitchLayer(&src, &dst, []container.FilesystemChange{{Path: "/" + h.Name, Kind: container.ChangeAdd}}, 1000001); err != nil {
		t.Fatal(err)
	}
	actual, err := tar.NewReader(&dst).Next()
	if err != nil || actual.Linkname != h.Linkname || actual.Typeflag != h.Typeflag {
		t.Fatal(actual, err)
	}
}
