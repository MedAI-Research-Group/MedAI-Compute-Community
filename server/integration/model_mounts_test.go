package integration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"gorm.io/gorm"
)

func seedMountedWeight(t *testing.T, db *gorm.DB, owner, modelID, versionID uint, content string) instance.DatasetMount {
	t.Helper()
	visibility := instance.DatasetPrivate
	base := filepath.Join(os.Getenv("EVAL_DATASETS_ROOT"), collectionDirectory)
	if owner == 0 {
		visibility = instance.DatasetPublic
		base = filepath.Join(base, "public")
	} else {
		base = filepath.Join(base, "private", fmt.Sprint(owner))
	}
	if err := db.AutoMigrate(&modellibrary.Model{}, &modellibrary.Version{}); err != nil {
		t.Fatal(err)
	}
	model := modellibrary.Model{ID: modelID, OwnerID: owner, Visibility: string(visibility), Name: fmt.Sprintf("weights-%d", modelID)}
	if err := db.FirstOrCreate(&model).Error; err != nil {
		t.Fatal(err)
	}
	task := fmt.Sprintf("task-%d", versionID)
	file := modellibrary.File{Path: "weight.pt", Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
	v := modellibrary.Version{ID: versionID, ReadyAt: time.Now().UTC(), ModelID: modelID, Version: fmt.Sprint(versionID), Files: []modellibrary.File{file}, Size: file.Size, TaskKey: task, Directory: task}
	if err := db.Create(&v).Error; err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(base, ".models", task)
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, file.Path), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return instance.DatasetMount{Reference: fmt.Sprint(versionID), Visibility: visibility, Source: source, Target: fmt.Sprintf("/models/%s/%d/%d", visibility, modelID, versionID)}
}

func (f fileFixture) checkModelActivation(t *testing.T, owner uint, token string, id uint, name string, private, public instance.DatasetMount) {
	t.Helper()
	details := func(viewer string, want []uint) {
		var data struct {
			ModelVersionIDs  []uint
			HasPrivateModels bool
		}
		res := f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", id), viewer, "", nil, nil)
		expectFileResponse(t, res, 0, &data)
		if !data.HasPrivateModels || !slices.Equal(data.ModelVersionIDs, want) || strings.Contains(res.Body.String(), private.Source) {
			t.Fatalf("incorrect model disclosure: %s", res.Body.String())
		}
	}
	details(token, []uint{812341, 812342})
	details(f.admin, []uint{812342})
	check := func() {
		dockerOutput(t, "exec", name, "sh", "-ec", "test -L /data/datasets && test -L /data/models")
		dockerOutput(t, "exec", name, "sh", "-c", "printf output > /data/checkpoint.pt")
		for path, want := range map[string]string{private.Target + "/weight.pt": "private-v1", public.Target + "/weight.pt": "public-v1", "/datasets/private/owner-study/sample.txt": "cardiology dataset fixture", "/datasets/public/shared-study/sample.txt": "cardiology dataset fixture"} {
			for _, location := range []string{path, "/data" + path} {
				if got := dockerOutput(t, "exec", name, "cat", location); got != want {
					t.Fatalf("%s = %q", location, got)
				}
			}
			out, err := exec.Command("docker", "exec", name, "sh", "-c", `echo bad > "$1"`, "sh", path).CombinedOutput()
			if err == nil || !strings.Contains(string(out), "Read-only file system") {
				t.Fatalf("expected read-only bind at %s: %s %v", path, out, err)
			}
		}
	}
	check()
	power := func(action string, code int) string {
		return expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/%sInstance?ID=%d", action, id), token, "", nil, nil), code, nil)
	}
	seedMountedWeight(t, f.db, owner, 12341, 812343, "private-v2")
	dockerOutput(t, "exec", name, "sh", "-ec", "unlink /data/datasets && unlink /data/models")
	power("restart", 0)
	check()
	power("stop", 0)
	if err := os.WriteFile(filepath.Join(private.Source, "weight.pt"), []byte("private-vX"), 0644); err != nil {
		t.Fatal(err)
	}
	if msg := power("start", 7); !strings.Contains(msg, "模型") || strings.Contains(msg, private.Source) {
		t.Fatalf("unsafe restart failure: %q", msg)
	}
	if strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{.State.Status}}", name)) != "exited" {
		t.Fatal("invalid model was started")
	}
	details(token, []uint{812341, 812342})
}
