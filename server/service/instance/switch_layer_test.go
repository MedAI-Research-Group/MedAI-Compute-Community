package instance

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestSwitchLayerPreservesMemberFiles(t *testing.T) {
	var src, dst bytes.Buffer
	tw := tar.NewWriter(&src)
	for _, name := range []string{"home/member/bin/run", "data/checkpoint", "datasets/private/file", "usr/bin/image-file"} {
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
	changes := []container.FilesystemChange{{Path: "/home/member/bin/run", Kind: container.ChangeAdd}}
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
			if _, err := tw.Write([]byte("run")); err != nil {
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
	if err := streamSwitchLayer(&src, &dst, changes, uid, manifest, true); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&dst)
	h, err := tr.Next()
	if err != nil || h.Name != "home/member/run" || h.Uid != uid || len(manifest) != 1 {
		t.Fatal(h, err, manifest)
	}
	if data, err := io.ReadAll(tr); err != nil || string(data) != "run" {
		t.Fatal(data, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatal("copied a host driver or cache", err)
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
	} {
		for _, kind := range []container.ChangeType{container.ChangeAdd, container.ChangeModify} {
			if gpuRuntimeArtifact(h.Name, &h, kind) {
				t.Fatalf("accepted unexpected entry %+v", h)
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
		err = transferSwitchLayer(context.Background(), cli, "old", "new", 1000001, false)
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
