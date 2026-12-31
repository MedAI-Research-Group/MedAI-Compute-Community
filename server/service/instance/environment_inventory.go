package instance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/internal/engine"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	registry "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type EnvironmentPackage struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Source   string `json:"source"`
	Location string `json:"location,omitempty"`
}
type InventoryImage struct {
	Digest    string               `json:"digest"`
	Name      string               `json:"name"`
	Published bool                 `json:"published"`
	Python    string               `json:"python"`
	CUDA      string               `json:"cuda"`
	Bytes     *int64               `json:"bytes"`
	Packages  []EnvironmentPackage `json:"packages"`
	Indexed   bool                 `json:"indexed"`
}
type InventoryInstance struct {
	ID      uint   `json:"id"`
	Name    string `json:"name"`
	Digest  string `json:"digest"`
	Running bool   `json:"running"`
}
type EnvironmentCatalog struct {
	Images      []InventoryImage    `json:"images"`
	Instances   []InventoryInstance `json:"instances"`
	Unavailable int                 `json:"unavailable"`
}

var normalizeDistribution = regexp.MustCompile("[-_.]+")

func distEntry(dir, source, location string) (EnvironmentPackage, bool) {
	stem, ok := strings.CutSuffix(path.Base(dir), ".dist-info")
	name, version, found := strings.Cut(stem, "-")
	if !ok || !found || !packageName.MatchString(name) || !packageVersion.MatchString(version) {
		return EnvironmentPackage{}, false
	}
	return EnvironmentPackage{Name: normalizeDistribution.ReplaceAllString(strings.ToLower(name), "-"), Version: version, Source: source, Location: location}, true
}

// The inventory is optional, independent of the image approval report and
// keyed by immutable ID. Do not infer shared packages from member containers.
func (im *InventoryImage) loadIndex() {
	dir := os.Getenv("MEDAI_IMAGE_REPORT_DIR")
	if !filepath.IsAbs(dir) || !probeImageID.MatchString(im.Digest) {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	data, err := root.ReadFile(im.Digest[7:] + ".packages.json")
	var index struct {
		Digest  string
		Entries []string
	}
	if err != nil || len(data) > 2<<20 || json.Unmarshal(data, &index) != nil || index.Digest != im.Digest || index.Entries == nil || len(index.Entries) > 10000 {
		return
	}
	packages := make([]EnvironmentPackage, 0, len(index.Entries))
	for _, name := range index.Entries {
		p, ok := distEntry(name, "image", "")
		if !ok || path.Base(name) != name {
			return
		}
		packages = append(packages, p)
	}
	im.Packages = packages
	im.Indexed = true
}
func inventoryImage(ctx context.Context, cli *engine.Client, ref string) InventoryImage {
	im := InventoryImage{Packages: []EnvironmentPackage{}}
	if probeImageID.MatchString(ref) {
		im.Digest = ref
	}
	if cli != nil && ref != "" {
		r, err := cli.ImageInspect(ctx, ref)
		if err == nil && probeImageID.MatchString(r.ID) && (im.Digest == "" || im.Digest == r.ID) {
			im.Digest = r.ID
			if r.Size >= 0 {
				im.Bytes = &r.Size
			}
			if r.Config != nil {
				for _, s := range r.Config.Env {
					if v, ok := strings.CutPrefix(s, "PYTHON_VERSION="); ok && packageVersion.MatchString(v) {
						im.Python = v
					}
				}
			}
		}
	}
	im.loadIndex()
	return im
}

func ListEnvironments(ctx context.Context, owner uint, admin bool) (EnvironmentCatalog, error) {
	result := EnvironmentCatalog{Images: []InventoryImage{}, Instances: []InventoryInstance{}}
	rows, err := registry.PublishedImages(ctx)
	if err != nil {
		return result, err
	}
	db := global.GVA_DB.WithContext(ctx).Select("id", "user_id", "container_id", "node_id", "name", "dataset_mounts", "model_mounts").Where("container_id <> ''")
	if !admin {
		db = db.Where("user_id = ?", owner)
	}
	var all []model.Instance
	if err = db.Order("id").Find(&all).Error; err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cli, err := localDiskClient()
	if err != nil {
		return result, err
	}
	defer cli.Close()
	containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return result, err
	}
	current := make(map[string]container.Summary)
	for _, item := range containers.Items {
		current[item.ID] = item
	}
	known := map[string]bool{}
	for _, row := range rows {
		im := inventoryImage(ctx, cli, value(row.Address))
		if im.Digest == "" {
			result.Unavailable++
			continue
		}
		if known[im.Digest] {
			continue
		}
		im.Name = value(row.Name)
		im.Published = true
		if v := row.Verification; v.Status == "passed" && v.Digest == im.Digest {
			im.Python, im.CUDA = v.Python, v.CUDA
			if !im.Indexed {
				im.Packages = []EnvironmentPackage{{Name: "torch", Version: v.PyTorch, Source: "image"}, {Name: "monai", Version: v.MONAI, Source: "image"}}
			}
		}
		result.Images = append(result.Images, im)
		known[im.Digest] = true
	}
	for _, inst := range all {
		if !inst.CanReadContainer(owner, admin) {
			continue
		}
		item, ok := current[value(inst.ContainerId)]
		if !ok || !probeImageID.MatchString(item.ImageID) {
			result.Unavailable++
			continue
		}
		if !known[item.ImageID] {
			im := inventoryImage(ctx, cli, item.ImageID)
			im.Name = "历史镜像 · " + item.ImageID[7:19]
			result.Images = append(result.Images, im)
			known[item.ImageID] = true
		}
		result.Instances = append(result.Instances, InventoryInstance{ID: inst.ID, Name: value(inst.Name), Digest: item.ImageID, Running: item.State == "running"})
	}
	return result, ctx.Err()
}

type InstanceInventory struct {
	Digest    string               `json:"digest"`
	Writable  *int64               `json:"writable"`
	Personal  *int64               `json:"personal"`
	Packages  []EnvironmentPackage `json:"packages"`
	Removed   []string             `json:"removed"`
	Partial   bool                 `json:"partial"`
	CheckedAt time.Time            `json:"checkedAt"`
}

// Only process metadata names from the daemon. No shell, pip or project code.
func (r *InstanceInventory) addChange(name string, deleted bool) {
	name = strings.TrimPrefix(name, "/")
	if mountedStoragePath(name) || credentialPath(name) || path.Clean(name) != name || !filepath.IsLocal(name) {
		return
	}
	if strings.HasSuffix(name, ".dist-info/METADATA") {
		name = path.Dir(name)
	}
	if !strings.HasSuffix(name, ".dist-info") {
		return
	}
	p, ok := distEntry(name, "layer", "")
	if !ok {
		return
	}
	if deleted {
		r.Removed = append(r.Removed, p.Name+"=="+p.Version)
		return
	}
	r.Packages = append(r.Packages, p)
}

var inventorySlots = make(chan struct{}, 2)
var ErrInventoryBusy = errors.New("环境扫描繁忙，请稍后重试")

func InspectEnvironment(ctx context.Context, inst model.Instance) (InstanceInventory, error) {
	var r InstanceInventory
	select {
	case inventorySlots <- struct{}{}:
		defer func() { <-inventorySlots }()
	case <-ctx.Done():
		return r, ctx.Err()
	case <-time.After(10 * time.Second):
		return r, ErrInventoryBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	node, err := containerNode(ctx, &inst)
	id := value(inst.ContainerId)
	if err != nil || value(node.DockerAddress) != localDockerAddress || id == "" {
		return r, errRuntimeIdentity
	}
	cli, err := localDiskClient()
	if err != nil {
		return r, err
	}
	defer cli.Close()
	details, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{Size: true})
	info := details.Container
	if err != nil || info.ID != id || !probeImageID.MatchString(info.Image) {
		return r, errRuntimeIdentity
	}
	scope, err := personalRuntimeWorkspace(ctx, &inst, info)
	if err != nil {
		return r, err
	}
	defer scope.Close()
	r.Digest = info.Image
	if info.SizeRw != nil && *info.SizeRw >= 0 {
		r.Writable = info.SizeRw
	}
	diff, err := cli.ContainerDiff(ctx, id, client.ContainerDiffOptions{})
	if err != nil {
		return r, err
	}
	for _, item := range diff.Changes {
		if len(r.Packages)+len(r.Removed) >= 20000 {
			r.Partial = true
			break
		}
		if item.Kind == container.ChangeModify && !strings.HasSuffix(item.Path, "/METADATA") {
			continue
		}
		r.addChange(item.Path, item.Kind == container.ChangeDelete)
	}
	work := scope.PythonInventory(ctx)
	if !work.Partial {
		r.Personal = &work.Bytes
	} else {
		r.Partial = true
	}
	for _, name := range work.Distributions {
		if len(r.Packages) >= 20000 {
			r.Partial = true
			break
		}
		location := "/data/" + strings.SplitN(name, "/lib/", 2)[0]
		if p, ok := distEntry(name, "workspace", location); ok {
			r.Packages = append(r.Packages, p)
		}
	}
	seen := map[EnvironmentPackage]bool{}
	packages := make([]EnvironmentPackage, 0, len(r.Packages))
	for _, p := range r.Packages {
		if !seen[p] {
			seen[p] = true
			packages = append(packages, p)
		}
	}
	r.Packages = packages
	sort.Slice(r.Packages, func(i, j int) bool { return r.Packages[i].Name < r.Packages[j].Name })
	r.CheckedAt = time.Now().UTC()
	return r, ctx.Err()
}
