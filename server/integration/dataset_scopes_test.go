package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
)

const collectionDirectory = ".medai-dataset-collections"

func datasetScopeFiles(action, visibility, path string) string {
	return datasetFiles + action + "?visibility=" + visibility + "&path=" + url.QueryEscape(path)
}

func (f fileFixture) testScopedDatasetFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	login := f.memberLogin(t)
	ownerID, owner := login(1)
	otherID, other := login(2)
	_, customRole := f.tokenFor(t, 9100)
	const privateName = "owner-dataset"
	const sample = privateName + "/notes.txt"
	const publicName = "shared-samples"
	const publicFile = publicName + "/notes.txt"
	change := func(method, action, visibility, token string, body any, code int) string {
		t.Helper()
		return expectFileResponse(t, f.json(method, datasetScopeFiles(action, visibility, ""), token, body), code, nil)
	}
	change("POST", "mkdir", "public", f.admin, map[string]string{"path": publicName}, 0)
	change("POST", "create", "public", f.admin, map[string]string{"path": publicFile}, 0)
	change("PUT", "content", "public", f.admin, map[string]string{"path": publicFile, "content": "open fixture"}, 0)
	for _, token := range []string{owner, other, customRole} {
		var tree []datasetNode
		expectFileResponse(t, f.call("GET", "/datasets/tree?visibility=public", token, "", nil, nil), 0, &tree)
		if len(tree) != 1 || tree[0].Path != publicName {
			t.Fatalf("unexpected public tree: %+v", tree)
		}
		var content struct {
			Content  string
			Writable bool
		}
		expectFileResponse(t, f.call("GET", datasetScopeFiles("content", "public", publicFile), token, "", nil, nil), 0, &content)
		if content.Content != "open fixture" || content.Writable {
			t.Fatalf("unexpected member public preview: %+v", content)
		}
		for _, op := range [][2]string{{"POST", "mkdir"}, {"POST", "create"}, {"PUT", "content"}, {"POST", "rename"}, {"POST", "upload"}, {"DELETE", "delete"}} {
			if msg := change(op[0], op[1], "public", token, map[string]string{"path": publicFile, "target": "changed"}, 7); msg != "没有权限" {
				t.Fatalf("public mutation %v returned %q", op, msg)
			}
		}
	}
	for _, query := range []string{"visibility=", "visibility=legacy", "visibility=public&visibility=private"} {
		expectFileResponse(t, f.call("GET", "/datasets/tree?"+query, f.admin, "", nil, nil), 7, nil)
	}
	if result := f.call("GET", "/datasets/tree?visibility=public", "", "", nil, nil); result.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous public browse returned HTTP %d", result.Code)
	}

	// Existing data remains readable on a filesystem without hard quotas.
	privateDir := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(ownerID))
	if err := os.MkdirAll(filepath.Join(privateDir, privateName), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privateDir, sample), []byte("owner fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	change("PUT", "content", "private", owner, map[string]string{"path": sample, "content": "must not replace"}, 7)
	read := func(token string) {
		t.Helper()
		result := f.call("GET", datasetScopeFiles("raw", "private", sample), token, "", nil, nil)
		if result.Code != http.StatusOK || result.Body.String() != "owner fixture" || result.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("unexpected owner download: HTTP %d %q", result.Code, result.Body.String())
		}
		response := f.call("GET", "/hostSystem/audit?action=dataset.access&result=success&requestId="+result.Header().Get("X-Request-ID"), f.admin, "", nil, nil)
		var history struct {
			List []struct {
				ActorID, OwnerID uint
				Target           string
			}
		}
		expectFileResponse(t, response, 0, &history)
		if len(history.List) != 1 || history.List[0].ActorID != ownerID || history.List[0].OwnerID != ownerID || !strings.HasPrefix(history.List[0].Target, "dataset/private/") || strings.Contains(response.Body.String(), "owner fixture") || strings.Contains(response.Body.String(), privateName) {
			t.Fatalf("private download audit: %s", response.Body.String())
		}
	}
	read(owner)
	for _, token := range []string{other, f.admin} {
		var tree []datasetNode
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/datasets/tree?visibility=private&ownerId=%d", ownerID), token, "", nil, nil), 0, &tree)
		if len(tree) != 0 {
			t.Fatalf("another account's dataset was listed: %+v", tree)
		}
		for _, action := range []string{"content", "raw"} {
			query := datasetScopeFiles(action, "private", sample) + fmt.Sprintf("&ownerId=%d", ownerID)
			expectFileResponse(t, f.call("GET", query, token, "", nil, nil), 7, nil)
		}
		change("DELETE", "delete", "private", token, map[string]string{"path": privateName}, 7)
	}
	privateSource := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(ownerID), privateName)
	alias := filepath.Join(root, "private-link")
	if err := os.Symlink(privateSource, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{privateSource, alias} {
		expectFileResponse(t, f.call("GET", "/hostSystem/files/list?path="+url.QueryEscape(path), f.admin, "", nil, nil), 7, nil)
		expectFileResponse(t, f.call("GET", "/hostSystem/files/raw?path="+url.QueryEscape(filepath.Join(path, "notes.txt")), f.admin, "", nil, nil), 7, nil)
	}
	var hostListing struct{ Entries []struct{ Name string } }
	expectFileResponse(t, f.call("GET", "/hostSystem/files/list?showHidden=true&path="+url.QueryEscape(root), f.admin, "", nil, nil), 0, &hostListing)
	for _, entry := range hostListing.Entries {
		if entry.Name == collectionDirectory || entry.Name == "private-link" {
			t.Fatalf("private storage visible via host listing: %v", hostListing)
		}
	}
	var legacyTree []datasetNode
	expectFileResponse(t, f.call("GET", "/datasets/tree", f.admin, "", nil, nil), 0, &legacyTree)
	if len(legacyTree) != 0 {
		t.Fatalf("new scope leaked into legacy dataset tree: %+v", legacyTree)
	}
	for _, name := range []string{collectionDirectory, "private-link", fmt.Sprintf("../%d/%s", otherID, privateName)} {
		expectFileResponse(t, f.call("GET", datasetScopeFiles("content", "private", name), owner, "", nil, nil), 7, nil)
	}

	ref := "private:" + privateName
	instance := instanceModel.Instance{UserId: ptr(int64(ownerID)), ContainerStatus: ptr("exited"), MountedDatasets: []string{ref},
		DatasetMounts: []instanceModel.DatasetMount{{Reference: ref, Visibility: instanceModel.DatasetPrivate, Source: privateSource, Target: "/datasets/private/" + privateName}}}
	if err := f.db.Create(&instance).Error; err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{owner, other} {
		if token == other {
			if err := os.Mkdir(filepath.Join(root, collectionDirectory, "private", fmt.Sprint(otherID), privateName), 0700); err != nil {
				t.Fatal(err)
			}
			change("DELETE", "delete", "private", token, map[string]string{"path": privateName}, 0)
			continue
		}
		message := change("POST", "rename", "private", token, map[string]string{"path": privateName, "target": "renamed"}, 7)
		if !strings.Contains(message, "传输中心") {
			t.Fatalf("private mount guard returned %q", message)
		}
	}
	change("DELETE", "delete", "private", owner, map[string]string{"path": privateName}, 7)

	// Changing login details rotates the session UUID while the dataset owner ID survives.
	if err := f.db.Model(&system.SysUser{}).Where("id = ?", ownerID).Updates(map[string]any{"uuid": uuid.New(), "username": "renamed-dataset-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	_, newToken := login(1)
	read(newToken)
	if old := f.call("GET", "/datasets/tree?visibility=private", owner, "", nil, nil); old.Code != http.StatusUnauthorized {
		t.Fatalf("rotated owner session returned HTTP %d", old.Code)
	}

	for _, method := range [][2]string{{"GET", "/instance/findInstance"}, {"GET", "/instance/terminal"}, {"GET", "/instance/getContainerLogs"}, {"PUT", "/instance/updateInstance"}} {
		if _, err := utils.GetCasbin().AddPolicy("888", method[1], method[0]); err != nil {
			t.Fatal(err)
		}
	}
	var details struct {
		HasPrivateDatasets bool
		MountedDatasets    []string
	}
	query := fmt.Sprintf("?ID=%d", instance.ID)
	expectFileResponse(t, f.call("GET", "/instance/findInstance"+query, newToken, "", nil, nil), 0, &details)
	if !details.HasPrivateDatasets || !slices.Equal(details.MountedDatasets, []string{ref}) {
		t.Fatalf("owner could not see private mount: %+v", details)
	}
	expectFileResponse(t, f.call("GET", "/instance/findInstance"+query, f.admin, "", nil, nil), 0, &details)
	if !details.HasPrivateDatasets || len(details.MountedDatasets) != 0 {
		t.Fatalf("private mount disclosed to another admin: %+v", details)
	}
	for _, route := range []string{"/instance/terminal", "/instance/getContainerLogs"} {
		if msg := expectFileResponse(t, f.call("GET", route+query, f.admin, "", nil, nil), 7, nil); msg != "没有权限" {
			t.Fatalf("another admin could access %s: %q", route, msg)
		}
	}
	expectFileResponse(t, f.json("POST", "/instance/resetPassword", f.admin, map[string]any{"id": instance.ID}), 7, nil)
	expectFileResponse(t, f.json("PUT", "/instance/updateInstance", f.admin, map[string]any{
		"ID": instance.ID, "userId": otherID, "nodeId": 123, "imageId": 123, "name": "updated fixture", "containerId": "forged", "mountedDatasets": []string{},
	}), 0, nil)
	var persisted instanceModel.Instance
	if err := f.db.First(&persisted, instance.ID).Error; err != nil || persisted.UserId == nil || *persisted.UserId != int64(ownerID) ||
		persisted.NodeId != nil || persisted.ContainerId != nil || !persisted.HasPrivateDatasets() || !slices.Equal(persisted.MountedDatasets, []string{ref}) {
		t.Fatalf("instance update modified dataset or container ownership: %+v %v", persisted, err)
	}
}
