package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/product"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	nodeService "github.com/flipped-aurora/gin-vue-admin/server/service/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	productService "github.com/flipped-aurora/gin-vue-admin/server/service/product"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
)

func (f fileFixture) testCustomInstanceScheduling(t *testing.T) {
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/getAvailableNodes", "GET"); err != nil {
		t.Fatal(err)
	}
	node := computenode.ComputeNode{
		Name: ptr("CPU test host"), Cpu: ptr(int64(10)), Memory: ptr(int64(16)),
		SystemDisk: ptr(int64(50)), DataDisk: ptr(int64(100)),
		DockerAddress: ptr("unix:///var/run/docker.sock"), IsOnShelf: ptr(true),
	}
	preset := product.ProductSpec{
		Name: ptr("Development"), CpuCores: ptr(int64(2)), MemoryGb: ptr(int64(4)),
		IsOnShelf: ptr(true),
	}
	for _, record := range []any{&node, &preset} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	legacy := instanceModel.Instance{SpecId: ptr(int64(preset.ID)), NodeId: ptr(int64(node.ID))}
	if err := f.db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := utils.GetCasbin().AddPolicy("888", "/instance/specCapacity", "GET"); err != nil {
		t.Fatal(err)
	}
	oversized := product.ProductSpec{
		Name: ptr("CPU shortage"), CpuCores: ptr(int64(12)), MemoryGb: ptr(int64(4)), IsOnShelf: ptr(true),
	}
	if err := f.db.Create(&oversized).Error; err != nil {
		t.Fatal(err)
	}
	type nodeCapacity struct {
		ID                                                 uint
		AvailableCpu, AvailableMemory, AvailableSystemDisk int64
		Reason                                             string
	}
	var capacity []nodeCapacity
	path := fmt.Sprintf("/instance/specCapacity?specId=%d", oversized.ID)
	check := f.call("GET", path, f.admin, "", nil, nil)
	expectFileResponse(t, check, 0, &capacity)
	requestID := check.Header().Get("X-Request-ID")
	var denials int64
	if err := f.db.Model(&system.SysOperationRecord{}).Where("request_id = ? AND result = ?", requestID, "denied").Count(&denials).Error; err != nil || requestID == "" || denials != 0 {
		t.Fatalf("capacity check generated an admission denial or could not verify audit: %d, %v", denials, err)
	}
	index := slices.IndexFunc(capacity, func(item nodeCapacity) bool { return item.ID == node.ID })
	if index < 0 || capacity[index].AvailableCpu != 8 || capacity[index].AvailableMemory != 12 ||
		capacity[index].AvailableSystemDisk != 50 || !strings.Contains(capacity[index].Reason, "CPU") {
		t.Fatalf("capacity check omitted a shortfall or legacy usage: %+v", capacity)
	}
	var untouched instanceModel.Instance
	if err := f.db.First(&untouched, legacy.ID).Error; err != nil || untouched.ProvisionedSpec != nil {
		t.Fatalf("read-only check must not backfill the instance spec: %v", err)
	}
	const route = "/instance/getAvailableNodes?"
	var candidates []struct {
		ID                                                 uint
		AvailableCpu, AvailableMemory, AvailableSystemDisk int64
	}
	read := func(query string) {
		expectFileResponse(t, f.call("GET", route+query, f.admin, "", nil, nil), 0, &candidates)
	}
	read("mode=custom&cpuCores=8&memoryGb=12")
	if len(candidates) != 1 || candidates[0].ID != node.ID || candidates[0].AvailableCpu != 8 || candidates[0].AvailableMemory != 12 {
		t.Fatalf("custom query ignored the legacy reservation: %+v", candidates)
	}
	read(fmt.Sprintf("specId=%d", preset.ID))
	if len(candidates) != 1 || candidates[0].ID != node.ID {
		t.Fatalf("preset query changed: %+v", candidates)
	}

	memberID, memberToken := f.tokenFor(t, system.MedAIReadOnlyAuthority)
	hidden := computenode.ComputeNode{Name: ptr("offline"), IsOnShelf: ptr(false), DockerAddress: node.DockerAddress}
	if err := f.db.Create(&hidden).Error; err != nil {
		t.Fatal(err)
	}
	var sources struct {
		AllNodes []struct{ Value uint }
		UserID   []any
	}
	expectFileResponse(t, f.call("GET", "/instance/getInstanceDataSource", memberToken, "", nil, nil), 0, &sources)
	var nodeIDs []uint
	for _, option := range sources.AllNodes {
		nodeIDs = append(nodeIDs, option.Value)
	}
	if len(sources.UserID) != 0 || slices.Contains(nodeIDs, hidden.ID) || !slices.Contains(nodeIDs, node.ID) {
		t.Fatalf("member filters disclosed accounts or unavailable nodes: %+v", sources)
	}
	custom := instanceModel.Instance{
		SpecMode: instanceModel.SpecCustom, NodeId: ptr(int64(node.ID)), UserId: ptr(int64(memberID)),
		Name: ptr("Reserved lab instance"), ContainerStatus: ptr("unknown"),
		CustomSpec: instanceModel.CustomSpec{CustomCpuCores: 7, CustomMemoryGb: 9, CustomSystemDiskGb: 40},
	}
	if err := f.db.Create(&custom).Error; err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"mode=custom&cpuCores=2&memoryGb=1",
		"mode=custom&cpuCores=1&memoryGb=1&systemDiskGb=11",
		"mode=custom&cpuCores=1&memoryGb=1&gpuCount=1",
		fmt.Sprintf("specId=%d", preset.ID),
	} {
		read(query)
		if len(candidates) != 0 {
			t.Fatalf("overcommitted nodes for %s: %+v", query, candidates)
		}
	}
	msg := expectFileResponse(t, f.call("GET", route+"mode=custom&cpuCores=2&memoryGb=1&explain=true", f.admin, "", nil, nil), 7, nil)
	if !strings.Contains(msg, "节点资源不足") || !strings.Contains(msg, "申请 2 核，可用 1 核") {
		t.Fatal(msg)
	}
	previousState := global.GVA_CONFIG.PCDN.ReleaseState
	global.GVA_CONFIG.PCDN.ReleaseState = "draft"
	t.Cleanup(func() { global.GVA_CONFIG.PCDN.ReleaseState = previousState })
	read("mode=custom&cpuCores=8&memoryGb=12")
	if len(candidates) != 0 {
		t.Fatalf("a previous scheduling snapshot revived an exhausted host: %+v", candidates)
	}
	read("mode=custom&cpuCores=1&memoryGb=3")
	if len(candidates) != 1 || candidates[0].AvailableCpu != 1 || candidates[0].AvailableMemory != 3 || candidates[0].AvailableSystemDisk != 10 {
		t.Fatalf("incorrect mixed reservations: %+v", candidates)
	}
	for _, query := range []string{
		"mode=custom&cpuCores=0&memoryGb=1", "mode=custom&cpuCores=1.5&memoryGb=1",
		"mode=custom&cpuCores=1&memoryGb=0", "mode=custom&cpuCores=1&memoryGb=2&gpuCount=-1",
		"mode=custom&cpuCores=1&memoryGb=2&dataDiskGb=-1", "mode=invalid",
	} {
		expectFileResponse(t, f.call("GET", route+query, f.admin, "", nil, nil), 7, nil)
	}
	var overview struct {
		Instances struct {
			Scope  string
			Recent []struct{ Spec string }
		}
	}
	expectFileResponse(t, f.call("GET", "/system/hostMetrics", memberToken, "", nil, nil), 0, &overview)
	if overview.Instances.Scope != "self" || len(overview.Instances.Recent) != 1 ||
		!strings.Contains(overview.Instances.Recent[0].Spec, "自定义 (7核 / 9GB 内存)") {
		t.Fatalf("missing custom details on the member dashboard: %+v", overview)
	}
	preset.CpuCores = ptr(int64(1))
	if err := (&productService.ProductSpecService{}).UpdateProductSpec(context.Background(), preset); err != nil {
		t.Fatal(err)
	}
	read("mode=custom&cpuCores=1&memoryGb=3")
	if len(candidates) != 1 || candidates[0].AvailableCpu != 1 {
		t.Fatalf("editing a preset changed an existing reservation: %+v", candidates)
	}
	if err := (&nodeService.ComputeNodeService{}).DeleteComputeNode(context.Background(), strconv.FormatUint(uint64(node.ID), 10)); err == nil {
		t.Fatal("a node with associated instances was deleted")
	}
}

func (f fileFixture) testDatasetProvisioning(t *testing.T) {
	root, workspaces := t.TempDir(), t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	t.Setenv("EVAL_WORKSPACE_ROOT", workspaces)
	const fixtureContents = "cardiology dataset fixture"
	for _, rel := range []string{"ECG/mimic", "Imaging/chest"} {
		dir := filepath.Join(root, rel)
		if err := os.MkdirAll(dir, 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte(fixtureContents), 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "ECG/outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mimic", filepath.Join(root, "ECG/alias")); err != nil {
		t.Fatal(err)
	}

	imageTag := os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")
	if imageTag != "" {
		// Synthetic dataset library with a dedicated read-only group.
		for _, rel := range []string{"ECG", "ECG/mimic", "Imaging/chest", "ECG/mimic/sample.txt", "Imaging/chest/sample.txt"} {
			if err := os.Chown(filepath.Join(root, rel), -1, 999999); err != nil {
				t.Fatal(err)
			}
		}
	}
	image := imageregistry.ImageRegistry{Name: ptr("Dataset test image"), Address: &imageTag, IsOnShelf: ptr(true)}
	preset := product.ProductSpec{Name: ptr("Dataset preset"), CpuCores: ptr(int64(1)), MemoryGb: ptr(int64(1)), IsOnShelf: ptr(true)}
	node := computenode.ComputeNode{
		Name: ptr("Dataset test host"), Cpu: ptr(int64(4)), Memory: ptr(int64(6)),
		DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false), IsOnShelf: ptr(true),
	}
	for _, record := range []any{&image, &preset, &node} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, api := range [][2]string{
		{"GET", "/instance/findInstance"}, {"DELETE", "/instance/deleteInstance"},
		{"POST", "/instance/startInstance"}, {"POST", "/instance/stopInstance"}, {"POST", "/instance/restartInstance"}, {"DELETE", "/instance/deleteInstanceByIds"},
	} {
		if _, err := utils.GetCasbin().AddPolicy("888", api[1], api[0]); err != nil {
			t.Fatal(err)
		}
	}
	ownerID, owner := f.tokenFor(t, system.MedAIReadOnlyAuthority)
	otherID, other := f.tokenFor(t, system.MedAILegacyAuthority)
	adminID, scopedAdmin := f.tokenFor(t, system.MedAIAdminAuthority)
	const publicName = "shared-study"
	const privateName = "owner-study"
	// These pre-upgrade directories predate approved transfers.
	publicSource := filepath.Join(root, collectionDirectory, "public", publicName)
	privateSource := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(ownerID), privateName)
	for _, dir := range []string{publicSource, privateSource,
		filepath.Join(root, collectionDirectory, "private", fmt.Sprint(otherID), privateName),
		filepath.Join(root, collectionDirectory, "private", fmt.Sprint(adminID), privateName),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte(fixtureContents), 0640); err != nil {
			t.Fatal(err)
		}
	}
	if imageTag != "" {
		for _, dir := range []string{publicSource, filepath.Join(root, collectionDirectory, "private", fmt.Sprint(adminID), privateName)} {
			for _, name := range []string{dir, filepath.Join(dir, "sample.txt")} {
				if err := os.Chown(name, -1, 999999); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	qualified := []string{"private:" + privateName, "public:" + publicName}
	if err := filemanager.WithDatasetDirectories(ownerID, false, qualified, func(mounts []instanceModel.DatasetMount) error {
		if len(mounts) != 2 || mounts[0].Reference != qualified[0] || mounts[0].Source != privateSource || mounts[0].Target != "/datasets/private/"+privateName ||
			mounts[1].Reference != qualified[1] || mounts[1].Source != publicSource || mounts[1].Target != "/datasets/public/"+publicName {
			t.Fatalf("unexpected validated bindings: %+v", mounts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []string{"public/" + publicName, "public:" + publicName} {
		if err := os.MkdirAll(filepath.Join(root, legacy), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := filemanager.WithDatasetDirectories(ownerID, true, []string{"./public:" + publicName}, func(mounts []instanceModel.DatasetMount) error {
		if len(mounts) != 1 || mounts[0].Visibility != instanceModel.DatasetLegacy || mounts[0].Target != "/datasets/public:"+publicName || mounts[0].Source != filepath.Join(root, "public:"+publicName) {
			t.Fatalf("explicit legacy path resolved to a new collection: %+v", mounts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	payload := func(datasets []string) map[string]any {
		return map[string]any{
			"name": "datasets-test-" + uuid.NewString()[:12], "imageId": image.ID, "nodeId": node.ID,
			"specMode": "custom", "customCpuCores": 2, "customMemoryGb": 2, "mountedDatasets": datasets,
		}
	}
	presetPayload := func(datasets []string) map[string]any {
		body := payload(datasets)
		body["specMode"], body["specId"] = "preset", preset.ID
		delete(body, "customCpuCores")
		delete(body, "customMemoryGb")
		return body
	}
	const create = "/instance/createInstance"
	privateModel := seedMountedWeight(t, f.db, adminID, 12341, 812341, "private-v1")
	publicModel := seedMountedWeight(t, f.db, 0, 12342, 812342, "public-v1")
	t.Run("unavailable model rolls back joint creation", func(t *testing.T) {
		body := presetPayload(qualified)
		body["modelVersionIds"] = []uint{812342, 812345}
		msg := expectFileResponse(t, f.json("POST", create, scopedAdmin, body), 7, nil)
		if !strings.Contains(msg, "模型") {
			t.Fatalf("model failure not identified: %s", msg)
		}
		foreign := presetPayload(nil)
		foreign["modelVersionIds"] = []uint{812341}
		if msg := expectFileResponse(t, f.json("POST", create, f.admin, foreign), 7, nil); !strings.Contains(msg, "模型") || strings.Contains(msg, privateModel.Source) {
			t.Fatalf("cross-account model selection: %q", msg)
		}
		var result struct{ Total int64 }
		expectFileResponse(t, f.call("GET", "/instance/getInstanceList?name="+body["name"].(string), scopedAdmin, "", nil, nil), 0, &result)
		if result.Total != 0 {
			t.Fatal("failed model selection reserved an instance")
		}
	})
	for _, bad := range [][]string{
		{"public:@v/42"}, {"public:.medai-versions"}, {"private:@v/123"}, {"public:."},
		{"."}, {""}, {"/ECG"}, {"ECG/../Imaging"}, {"ECG\\mimic"}, {"C:/ECG"},
		{"ECG", "ECG/outside"}, {"ECG/alias"}, {"ECG/mimic/sample.txt"}, {"ECG/absent"},
		{"public:" + publicName, "public/" + publicName}, {"public:" + publicName, "public"},
		{"public:"}, {"private:" + privateName}, {collectionDirectory + "/public/" + publicName},
	} {
		msg := expectFileResponse(t, f.json("POST", create, f.admin, payload(bad)), 7, nil)
		if !strings.Contains(msg, "数据集") {
			t.Fatalf("invalid dataset %v did not fail validation: %s", bad, msg)
		}
	}
	for _, token := range []string{owner, other} {
		if msg := expectFileResponse(t, f.json("POST", create, token, presetPayload(qualified)), 7, nil); msg != "没有权限" {
			t.Fatalf("member provision must be denied even with accessible datasets: %q", msg)
		}
	}
	remote := node
	remote.ID = 0
	remote.DockerAddress = ptr("tcp://remote.invalid:2376")
	if err := f.db.Create(&remote).Error; err != nil {
		t.Fatal(err)
	}
	remoteRequest := payload([]string{"ECG"})
	remoteRequest["nodeId"] = remote.ID
	if msg := expectFileResponse(t, f.json("POST", create, f.admin, remoteRequest), 7, nil); !strings.Contains(msg, "本地 Docker") {
		t.Fatalf("dataset request reached remote Docker: %q", msg)
	}

	t.Run("fail closed without an isolated workspace", func(t *testing.T) {
		t.Setenv("EVAL_WORKSPACE_ROOT", "")
		body := payload(nil)
		body["customDataDiskGb"] = 1
		msg := expectFileResponse(t, f.json("POST", create, f.admin, body), 7, nil)
		if !strings.Contains(msg, "工作目录") {
			t.Fatalf("missing storage: %s", msg)
		}
	})

	t.Run("refuse reuse of a reserved Unix identity", func(t *testing.T) {
		id, token := f.tokenFor(t, system.MedAIAdminAuthority)
		stale := instanceModel.RuntimeIdentity{OwnerID: id, AccountUUID: uuid.NewString(), UnixID: 1000000 + int(id)}
		if err := f.db.Create(&stale).Error; err != nil {
			t.Fatal(err)
		}
		body := payload(nil)
		body["customDataDiskGb"] = 1
		msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
		if !strings.Contains(msg, "运行身份") {
			t.Fatalf("recycled identity: %s", msg)
		}
	})

	t.Run("reject an account without a durable identity", func(t *testing.T) {
		user := system.SysUser{Username: uuid.NewString(), AuthorityId: system.MedAIAdminAuthority}
		if err := f.db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		token, _, err := utils.LoginToken(&user)
		if err != nil {
			t.Fatal(err)
		}
		body := payload(nil)
		body["customDataDiskGb"] = 1
		msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
		if !strings.Contains(msg, "运行身份") {
			t.Fatalf("missing identity: %s", msg)
		}
	})

	t.Run("reject an owner outside the reserved identity range", func(t *testing.T) {
		user := system.SysUser{Username: uuid.NewString(), AuthorityId: system.MedAIAdminAuthority, UUID: uuid.New()}
		if err := f.db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Model(&user).Update("id", 2000000000).Error; err != nil {
			t.Fatal(err)
		}
		user.ID = 2000000000
		// SQLite allocates the next account ID above the highest existing row.
		t.Cleanup(func() {
			if err := f.db.Unscoped().Delete(&user).Error; err != nil {
				t.Error(err)
			}
		})
		token, _, err := utils.LoginToken(&user)
		if err != nil {
			t.Fatal(err)
		}
		body := payload(nil)
		body["customDataDiskGb"] = 1
		msg := expectFileResponse(t, f.json("POST", create, token, body), 7, nil)
		if !strings.Contains(msg, "运行身份") || !strings.Contains(msg, "管理员") {
			t.Fatalf("unsafe identity: %s", msg)
		}
	})

	t.Run("real Docker read-only binds and resource limits", func(t *testing.T) {
		if imageTag == "" {
			t.Skip("MEDAI_TEST_SSH_DOCKER_IMAGE is required to exercise Docker provisioning")
		}
		if err := exec.Command("docker", "network", "inspect", "medai-tianqi").Run(); err != nil {
			dockerOutput(t, "network", "create", "medai-tianqi")
			t.Cleanup(func() { dockerOutput(t, "network", "rm", "medai-tianqi") })
		}
		t.Run("concurrent creates share the last account slot", func(t *testing.T) {
			f.testQuotaCreateRace(t, presetPayload(nil), payload(nil))
		})
		type createdInstance struct {
			ID                  uint
			Name, ContainerName string
		}
		provision := func(token string, body map[string]any) createdInstance {
			t.Helper()
			var created createdInstance
			expectFileResponse(t, f.json("POST", create, token, body), 0, &created)
			if created.ID == 0 || created.ContainerName == "" {
				t.Fatalf("create did not return a container: %+v", created)
			}
			var instance instanceModel.Instance
			if err := f.db.First(&instance, created.ID).Error; err != nil || instance.WorkDirectoryID == nil {
				t.Fatalf("container was created without a work directory: %+v, %v", instance, err)
			}
			t.Cleanup(func() {
				if exec.Command("docker", "inspect", created.ContainerName).Run() == nil {
					dockerOutput(t, "rm", "-f", created.ContainerName)
				}
			})
			return created
		}
		t.Run("retain data written before an early exit", func(t *testing.T) {
			base := strings.TrimSpace(dockerOutput(t, "create", imageTag))
			defer dockerOutput(t, "rm", "-v", base)
			tag := "medai/early-exit:" + uuid.NewString()
			dockerOutput(t, "commit", "--change", `ENTRYPOINT ["/bin/sh","-c","echo saved > /data/checkpoint && exit 1"]`, base, tag)
			defer dockerOutput(t, "image", "rm", tag)
			early := imageregistry.ImageRegistry{Name: &tag, Address: &tag, IsOnShelf: ptr(true)}
			if err := f.db.Create(&early).Error; err != nil {
				t.Fatal(err)
			}
			body := presetPayload(nil)
			body["imageId"] = early.ID
			msg := expectFileResponse(t, f.json("POST", create, scopedAdmin, body), 7, nil)
			if !strings.Contains(msg, "启动容器失败") {
				t.Fatal(msg)
			}
			var dir instanceModel.WorkDirectory
			if err := f.db.Where("owner_id = ? AND name = ?", adminID, body["name"]).First(&dir).Error; err != nil || dir.IdleSince == nil {
				t.Fatal("missing idle workspace", err)
			}
			content, err := os.ReadFile(filepath.Join(dir.Path, "checkpoint"))
			if err != nil || string(content) != "saved\n" {
				t.Fatal("lost checkpoint", err)
			}
			var live int64
			if err := f.db.Model(&instanceModel.Instance{}).Where("name = ?", body["name"]).Count(&live).Error; err != nil || live != 0 {
				t.Fatal("failed instance still reserved", live, err)
			}
		})
		t.Run("joint read-only models and pinned restart", func(t *testing.T) {
			mixed := presetPayload(qualified)
			mixed["modelVersionIds"] = []uint{812341, 812342}
			joint := provision(scopedAdmin, mixed)
			only := presetPayload(nil)
			only["modelVersionIds"] = []uint{812342}
			shared := provision(f.admin, only)
			if got := dockerOutput(t, "exec", shared.ContainerName, "cat", publicModel.Target+"/weight.pt"); got != "public-v1" {
				t.Fatal(got)
			}
			f.checkModelActivation(t, adminID, scopedAdmin, joint.ID, joint.ContainerName, privateModel, publicModel)
			for _, item := range []struct {
				token string
				id    uint
			}{{scopedAdmin, joint.ID}, {f.admin, shared.ID}} {
				expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", item.id), item.token, "", nil, nil), 0, nil)
			}
		})
		t.Run("restart shares the originally selected version", func(t *testing.T) {
			seed := func(id, number uint, contents string) {
				dir := filepath.Join(root, collectionDirectory, "private", fmt.Sprint(adminID), ".medai-versions", fmt.Sprint(id))
				if err := os.MkdirAll(dir, 0750); err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(dir, "sample.txt")
				if err := os.WriteFile(file, []byte(contents), 0640); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{dir, file} {
					if err := os.Chown(name, -1, 999999); err != nil {
						t.Fatal(err)
					}
				}
				if err := f.db.Create(&instanceModel.DatasetVersion{ID: id, DatasetID: 91, Number: number, Visibility: instanceModel.DatasetPrivate, OwnerID: adminID}).Error; err != nil {
					t.Fatal(err)
				}
			}
			seed(9101, 1, "original")
			refs := []string{"private:@v/9101", "public:" + publicName}
			first := provision(scopedAdmin, presetPayload(refs))
			second := provision(scopedAdmin, presetPayload(refs))
			seed(9102, 2, "replacement")
			const file = "/datasets/private/91/v1/sample.txt"
			for _, c := range []createdInstance{first, second} {
				expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/restartInstance?ID=%d", c.ID), scopedAdmin, "", nil, nil), 0, nil)
				if got := dockerOutput(t, "exec", c.ContainerName, "cat", file); got != "original" {
					t.Fatalf("restart read %q instead of v1", got)
				}
				if err := exec.Command("docker", "exec", c.ContainerName, "sh", "-c", `echo changed > "$1"`, "sh", file).Run(); err == nil {
					t.Fatal("version was writable")
				}
				dockerOutput(t, "exec", c.ContainerName, "sh", "-c", "echo workspace > /data/result")
				expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", c.ID), scopedAdmin, "", nil, nil), 0, nil)
			}
		})
		presetRequest := payload([]string{"ECG/mimic"})
		delete(presetRequest, "specMode")
		delete(presetRequest, "customCpuCores")
		delete(presetRequest, "customMemoryGb")
		presetRequest["specId"] = preset.ID
		presetInst := provision(f.admin, presetRequest)
		customRequest := payload([]string{"ECG/mimic", "ECG/", "Imaging/chest", "Imaging//chest/."})
		customRequest["customSpecName"] = "Cardiology analysis"
		customInst := provision(f.admin, customRequest)
		scopedInst := provision(scopedAdmin, presetPayload(qualified))
		if os.Getenv("MEDAI_TEST_ISOLATED_NETWORK") == "1" {
			t.Run("isolated Docker network", func(t *testing.T) {
				f.checkDockerNetwork(t, presetInst.ContainerName, scopedInst.ContainerName)
			})
		}
		primary := containerIdentity(t, presetInst.ContainerName)
		secondary := containerIdentity(t, scopedInst.ContainerName)
		if primary != containerIdentity(t, customInst.ContainerName) || primary == secondary {
			t.Fatalf("incorrect per-account identities %s / %s", primary, secondary)
		}
		dockerOutput(t, "restart", presetInst.ContainerName)
		if containerIdentity(t, presetInst.ContainerName) != primary {
			t.Fatal("runtime identity changed after restart")
		}
		f.checkPersonalFiles(t, presetInst.ID, presetInst.ContainerName, primary, secondary, other)
		t.Run("offline Python", func(t *testing.T) { checkPython(t, presetInst.ContainerName) })
		var stored instanceModel.Instance
		if err := f.db.First(&stored, scopedInst.ID).Error; err != nil || stored.UserId == nil || *stored.UserId != int64(adminID) ||
			!slices.Equal(stored.MountedDatasets, qualified) || !stored.HasPrivateDatasets() {
			t.Fatalf("scoped provision stored an incorrect owner or mounts: %+v %v", stored, err)
		}

		if msg := expectFileResponse(t, f.json("POST", create, f.admin, payload(nil)), 7, nil); !strings.Contains(msg, "资源不足") {
			t.Fatalf("an overcommitted instance reached Docker: %q", msg)
		}

		check := func(created createdInstance, cores, memory int64, paths []string) {
			t.Helper()
			limits := strings.Fields(dockerOutput(t, "inspect", "--format", "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", created.ContainerName))
			if !slices.Equal(limits, []string{strconv.FormatInt(cores*1e9, 10), strconv.FormatInt(memory<<30, 10)}) {
				t.Fatalf("unexpected Docker CPU/memory limits: %v", limits)
			}
			var mounts []container.MountPoint
			if err := json.Unmarshal([]byte(dockerOutput(t, "inspect", "--format", "{{json .Mounts}}", created.ContainerName)), &mounts); err != nil {
				t.Fatal(err)
			}
			var mounted []string
			workspaceOK := false
			if len(mounts) != 1+len(paths) {
				t.Fatalf("unexpected mounts: %+v", mounts)
			}
			for _, mount := range mounts {
				if mount.Destination == "/data" {
					workspaceOK = mount.RW && mount.Source == filepath.Join(workspaces, created.ContainerName)
				}
				rel, dataset := strings.CutPrefix(mount.Destination, "/datasets/")
				if dataset {
					source := filepath.Join(root, rel)
					switch rel {
					case "public/" + publicName:
						source = publicSource
					case "private/" + privateName:
						source = filepath.Join(root, collectionDirectory, "private", fmt.Sprint(adminID), privateName)
					}
					if mount.RW || mount.Source != source {
						t.Fatalf("unexpected dataset mount: %+v", mount)
					}
					mounted = append(mounted, rel)
				}
			}
			slices.Sort(mounted)
			if !workspaceOK || !slices.Equal(mounted, paths) {
				t.Fatalf("unexpected workspace/dataset mounts: %+v", mounts)
			}
			dockerOutput(t, "exec", created.ContainerName, "sh", "-c", "printf 'workspace' > /data/output.txt")
			for _, rel := range paths {
				file := "/datasets/" + rel + "/sample.txt"
				if rel == "ECG" {
					file = "/datasets/ECG/mimic/sample.txt"
				}
				if got := strings.TrimSpace(dockerOutput(t, "exec", created.ContainerName, "cat", file)); got != fixtureContents {
					t.Fatalf("unexpected mounted data %q", got)
				}
				stderr, err := exec.Command("docker", "exec", created.ContainerName, "sh", "-c", `printf 'changed' > "$1"`, "sh", file).CombinedOutput()
				if err == nil || !strings.Contains(string(stderr), "Read-only file system") {
					t.Fatalf("shared dataset write did not fail as read-only: %q (%v)", stderr, err)
				}
			}
		}
		check(presetInst, 1, 1, []string{"ECG/mimic"})
		wantPaths := []string{"ECG", "Imaging/chest"}
		check(customInst, 2, 2, wantPaths)
		check(scopedInst, 1, 1, []string{"private/" + privateName, "public/" + publicName})

		type instanceDetails struct {
			SpecMode        string
			SpecId          *int64
			MountedDatasets []string
			Spec            struct {
				Name               string
				CpuCores, MemoryGb int64
			}
		}
		var details instanceDetails
		expectFileResponse(t, f.call("GET", fmt.Sprintf("/instance/findInstance?ID=%d", customInst.ID), f.admin, "", nil, nil), 0, &details)
		if details.SpecMode != "custom" || details.SpecId != nil || details.Spec.Name != "Cardiology analysis" ||
			details.Spec.CpuCores != 2 || details.Spec.MemoryGb != 2 || !slices.Equal(details.MountedDatasets, wantPaths) {
			t.Fatalf("incorrect instance detail: %+v", details)
		}
		var list struct{ List []instanceDetails }
		expectFileResponse(t, f.call("GET", "/instance/getInstanceList?name="+customRequest["name"].(string), f.admin, "", nil, nil), 0, &list)
		if len(list.List) != 1 || list.List[0].Spec != details.Spec || !slices.Equal(list.List[0].MountedDatasets, wantPaths) {
			t.Fatalf("incorrect instance list: %+v", list)
		}
		var dashboard json.RawMessage
		expectFileResponse(t, f.call("GET", "/system/hostMetrics", f.admin, "", nil, nil), 0, &dashboard)
		if !strings.Contains(string(dashboard), "Cardiology analysis (2核 / 2GB 内存)") ||
			!strings.Contains(string(dashboard), "Dataset preset") {
			t.Fatalf("dashboard did not display both specs")
		}

		expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/stopInstance?ID=%d", customInst.ID), f.admin, "", nil, nil), 0, nil)
		if policy := strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{.HostConfig.RestartPolicy.Name}}", customInst.ContainerName)); policy != "no" {
			t.Fatalf("Docker restart policy: %q", policy)
		}
		blocker := provision(f.admin, payload(nil))
		start := fmt.Sprintf("/instance/startInstance?ID=%d", customInst.ID)
		if msg := expectFileResponse(t, f.call("POST", start, f.admin, "", nil, nil), 7, nil); !strings.Contains(msg, "CPU") {
			t.Fatal(msg)
		}
		if state := strings.TrimSpace(dockerOutput(t, "inspect", "--format", "{{.State.Status}}", customInst.ContainerName)); state != "exited" {
			t.Fatalf("rejected start changed state: %s", state)
		}
		expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", blocker.ID), f.admin, "", nil, nil), 0, nil)
		expectFileResponse(t, f.call("POST", start, f.admin, "", nil, nil), 0, nil)
		if content := dockerOutput(t, "exec", customInst.ContainerName, "cat", "/data/output.txt"); strings.TrimSpace(content) != "workspace" {
			t.Fatalf("lost file after retry: %q", content)
		}
		expectFileResponse(t, f.call("POST", fmt.Sprintf("/instance/stopInstance?ID=%d", customInst.ID), f.admin, "", nil, nil), 0, nil)
		customDirectory := f.workDirectoryRecord(t, customInst.Name)
		expectFileResponse(t, f.call("GET", workDirectoryFile(customDirectory.ID, "content", "output.txt"), f.admin, "", nil, nil), 0, nil)
		expectFileResponse(t, f.call("DELETE", fmt.Sprintf("/instance/deleteInstance?ID=%d", customInst.ID), f.admin, "", nil, nil), 0, nil)
		batchInst := provision(f.admin, payload(nil))
		dockerOutput(t, "exec", batchInst.ContainerName, "sh", "-c", "printf 'workspace' > /data/output.txt")
		batchEndpoint := fmt.Sprintf("/instance/deleteInstanceByIds?IDs%%5B%%5D=%d&IDs%%5B%%5D=%d&IDs%%5B%%5D=%d", presetInst.ID, batchInst.ID, scopedInst.ID)
		expectFileResponse(t, f.call("DELETE", batchEndpoint, f.admin, "", nil, nil), 0, nil)
		for _, inst := range []createdInstance{customInst, presetInst, batchInst, scopedInst} {
			if err := exec.Command("docker", "inspect", inst.ContainerName).Run(); err == nil {
				t.Fatalf("container %s survived deletion", inst.ContainerName)
			}
			dir := f.workDirectoryRecord(t, inst.Name)
			var preview struct{ Content string }
			expectFileResponse(t, f.call("GET", workDirectoryFile(dir.ID, "content", "output.txt"), f.admin, "", nil, nil), 0, &preview)
			if dir.IdleSince == nil || preview.Content != "workspace" {
				t.Fatalf("container deletion lost workspace data: %+v, %q", dir, preview.Content)
			}
		}
		var copyJob instanceModel.WorkDirectoryCopy
		expectFileResponse(t, f.json("POST", workDirectoryRoute+"/copy", f.admin, map[string]any{
			"id": customDirectory.ID, "name": customInst.Name + " copy",
		}), 0, &copyJob)
		copied := f.waitWorkDirectoryCopy(t, copyJob.ID, instanceModel.WorkCopyCompleted)
		if copied.DestinationID == nil {
			t.Fatal("completed copy is missing its directory ID")
		}
		expectFileResponse(t, f.json("DELETE", workDirectoryRoute+"/delete", f.admin, map[string]any{
			"id": customDirectory.ID, "name": customDirectory.Name, "ownerId": customDirectory.OwnerID, "confirm": true,
		}), 0, nil)
		if _, err := os.Stat(filepath.Join(workspaces, customInst.ContainerName)); !os.IsNotExist(err) {
			t.Fatalf("permanent deletion left the original directory: %v", err)
		}
		expectFileResponse(t, f.call("GET", workDirectoryFile(*copied.DestinationID, "content", "output.txt"), f.admin, "", nil, nil), 0, nil)
		for _, rel := range []string{"ECG/mimic/sample.txt", "Imaging/chest/sample.txt"} {
			content, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil || string(content) != fixtureContents {
				t.Fatalf("dataset %q changed during container deletion: %s, %v", rel, content, err)
			}
		}
	})
}

func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	output, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return string(output)
}
