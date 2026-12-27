package instance

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"golang.org/x/sys/unix"
)

// MigrationItem is a private operator report. Never return it to a member API.
type MigrationItem struct {
	Directory, Owner, Role, Node, Instance                         uint
	Username, Account, Path, State, Container, ContainerName, User string
	References                                                     []string
	Mounts                                                         []model.DatasetMount
	Spec                                                           *model.ResourceSpec
	UID, GID, Target                                               int
	Project                                                        uint32
	Bytes, RecordedBytes, ProjectBytes                             uint64
	LimitGiB                                                       int64
	Enforced, Personal                                             bool
	Digest, Reason, Approval, Stage                                string
	Resolved                                                       []model.DatasetMount
	RecordedState                                                  string
}

type treeReport struct {
	uid, gid int
	project  uint32
	bytes    uint64
	digest   string
}

var unsafeFiles = errors.New("unsafe_files")

// Offline only. Refuse aliases to external files, nested mounts (including
// binds), mixed ownership, special files, extended ACLs and file capabilities.
func inspectTree(root string) (treeReport, error) {
	var r treeReport
	var parent unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, filepath.Dir(root), 0, unix.STATX_MNT_ID, &parent) != nil || parent.Mask&unix.STATX_MNT_ID == 0 {
		return r, unsafeFiles
	}
	h := sha256.New()
	links := map[uint64]uint64{}
	first := map[uint64]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return unsafeFiles
		}
		info, err := d.Info()
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return unsafeFiles
		}
		var st unix.Statx_t
		if unix.Statx(unix.AT_FDCWD, p, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &st) != nil || st.Mnt_id != parent.Mnt_id {
			return unsafeFiles
		}
		f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return unsafeFiles
		}
		defer f.Close()
		current, err := f.Stat()
		if err != nil || !os.SameFile(info, current) {
			return unsafeFiles
		}
		s := info.Sys().(*syscall.Stat_t)
		project, inherit, err := filemanager.InspectProject(f)
		if err != nil {
			return unsafeFiles
		}
		if p == root {
			if !info.IsDir() {
				return unsafeFiles
			}
			r.uid, r.gid, r.project = int(s.Uid), int(s.Gid), project
		}
		if int(s.Uid) != r.uid || int(s.Gid) != r.gid || project != r.project || project != 0 && info.IsDir() && !inherit {
			return unsafeFiles
		}
		for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default", "security.capability"} {
			if _, err := unix.Fgetxattr(int(f.Fd()), name, nil); err != unix.ENODATA && err != unix.ENOTSUP {
				return unsafeFiles
			}
		}
		rel, _ := filepath.Rel(root, p)
		// Allow only tightening the new root to 0700. Retain child modes.
		if p != root {
			fmt.Fprintf(h, "%q %o ", rel, info.Mode())
		}
		if !info.IsDir() {
			if name, ok := first[s.Ino]; ok {
				links[s.Ino]--
				fmt.Fprintf(h, "link %q\n", name)
				return nil
			}
			first[s.Ino] = rel
			links[s.Ino] = uint64(s.Nlink) - 1
			fmt.Fprintf(h, "%d ", s.Size)
			if n, err := io.Copy(h, f); err != nil || n != s.Size {
				return unsafeFiles
			}
		}
		r.bytes += uint64(s.Blocks) * 512
		return nil
	})
	if err != nil {
		return r, err
	}
	for _, extra := range links {
		if extra != 0 {
			return r, unsafeFiles
		}
	}
	r.digest = fmt.Sprintf("%x", h.Sum(nil))
	return r, nil
}

func PreviewWorkspaceMigration(ctx context.Context) ([]MigrationItem, error) {
	db := global.GVA_DB.WithContext(ctx)
	var dirs []model.WorkDirectory
	var instances []model.Instance
	if err := db.Order("id").Find(&dirs).Error; err != nil {
		return nil, err
	}
	if err := db.Order("id").Find(&instances).Error; err != nil {
		return nil, err
	}
	limits, err := storageLimits(db)
	if err != nil {
		return nil, err
	}
	byDir := map[uint][]model.Instance{}
	paths := map[string]bool{}
	known := map[uint]bool{}
	for _, d := range dirs {
		known[d.ID] = true
		paths[d.Path] = true
	}
	var out []MigrationItem
	for _, i := range instances {
		id := value(i.WorkDirectoryID)
		if !known[id] {
			out = append(out, MigrationItem{Instance: i.ID, Owner: uint(value(i.UserId)), State: value(i.ContainerStatus), Container: value(i.ContainerId), References: i.MountedDatasets, Mounts: i.DatasetMounts, Reason: "missing_directory"})
			continue
		}
		byDir[id] = append(byDir[id], i)
	}
	for _, d := range dirs {
		rows := byDir[d.ID]
		if len(rows) == 0 {
			rows = []model.Instance{{}}
		}
		for _, i := range rows {
			r := MigrationItem{Directory: d.ID, Owner: value(d.OwnerID), Node: d.NodeID, Path: d.Path, RecordedBytes: value(d.DiskBytes), Instance: i.ID, RecordedState: value(i.ContainerStatus), State: value(i.ContainerStatus), Container: value(i.ContainerId), ContainerName: value(i.ContainerName), References: i.MountedDatasets, Mounts: i.DatasetMounts, Spec: i.ProvisionedSpec, Personal: d.RuntimeID != nil}
			if i.ID == 0 {
				r.State = "idle"
			}
			r.LimitGiB = limits.usage("workspace", r.Owner).LimitGiB
			var account system.SysUser
			if r.Owner != 0 && db.Select("username", "authority_id").First(&account, r.Owner).Error == nil {
				r.Role = account.AuthorityId
				r.Username = account.Username
			}
			identity, idErr := runtimeIdentity(db, r.Owner)
			r.Target, r.Account = identity.UnixID, identity.AccountUUID
			var existing []model.RuntimeIdentity
			if idErr == nil && (db.Where("owner_id=? OR account_uuid=? OR unix_id=?", r.Owner, r.Account, r.Target).Find(&existing).Error != nil || len(existing) > 0 && !slices.Equal(existing, []model.RuntimeIdentity{identity}) || r.Personal && len(existing) == 0) {
				idErr = errRuntimeIdentity
			}
			var node computenode.ComputeNode
			local := d.NodeID != 0 && db.First(&node, d.NodeID).Error == nil && value(node.DockerAddress) == localDockerAddress && !value(node.UseTls)
			runtimeProblem := ""
			if i.ID != 0 && local {
				runtimeProblem = r.inspectLegacy(ctx)
			}
			scope, openErr := openWorkDirectory(d.Path)
			var fileErr error
			if openErr == nil {
				actual, used, err := scope.ProjectQuota(uint32(r.Target), 0)
				r.ProjectBytes = used
				r.Enforced = quotaEnabled() && err == nil && actual > 0 && actual == r.LimitGiB
				r.UID, r.GID, fileErr = scope.WorkspaceOwner()
				scope.Close()
				if runtimeProblem == "" && len(rows) == 1 && local && idErr == nil {
					tree, e := inspectTree(d.Path)
					fileErr = e
					r.UID, r.GID, r.Project, r.Bytes, r.Digest = tree.uid, tree.gid, tree.project, tree.bytes, tree.digest
				}
			}
			switch {
			case idErr != nil:
				r.Reason = "unknown_owner"
			case !local:
				r.Reason = "unknown_node"
			case len(rows) > 1 || (i.ID == 0) != (d.IdleSince != nil) || i.ID != 0 && (value(i.UserId) != int64(r.Owner) || value(i.NodeId) != int64(d.NodeID)):
				r.Reason = "association_conflict"
			case r.RecordedState == "running":
				r.Reason = "running"
			case runtimeProblem != "":
				r.Reason = runtimeProblem
			case openErr != nil || fileErr != nil:
				r.Reason = "unsafe_files"
			case r.Personal:
				if value(d.RuntimeID) != r.Target || r.UID != r.Target || r.GID != r.Target || r.Project != uint32(r.Target) || !r.Enforced {
					r.Reason = "personal_conflict"
				} else {
					r.Reason = "already_personal"
				}
			case r.UID == datasetReaderGID || r.GID == datasetReaderGID || isRuntimeID(r.UID) || isRuntimeID(r.GID) || r.Project != 0:
				r.Reason = "ownership_conflict"
			case !r.Enforced:
				r.Reason = "quota_unverified"
			}
			r.Stage = filepath.Join(configuredWorkspaceRoot(), fmt.Sprintf(".medai-migration-%d", d.ID))
			r.Approval = r.approval()
			out = append(out, r)
		}
	}
	entries, err := os.ReadDir(configuredWorkspaceRoot())
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		p := filepath.Join(configuredWorkspaceRoot(), entry.Name())
		if !paths[p] && (strings.HasPrefix(entry.Name(), workspaceContainerPrefix) || strings.HasPrefix(entry.Name(), workspaceCopyPrefix)) {
			out = append(out, MigrationItem{Path: p, Reason: "unregistered"})
		}
	}
	return out, nil
}

func (r *MigrationItem) inspectLegacy(ctx context.Context) string {
	if r.State == "running" && r.Container == "" {
		return "running"
	}
	if r.Container == "" {
		return "unknown_container"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli, err := localDiskClient()
	if err != nil {
		return "unknown_container"
	}
	defer cli.Close()
	c, err := cli.ContainerInspect(ctx, r.Container)
	if err != nil || c.ContainerJSONBase == nil || c.ID != r.Container || c.State == nil || c.Config == nil || c.HostConfig == nil || c.Name != "/"+r.ContainerName {
		return "unknown_container"
	}
	recorded := r.State
	r.State = c.State.Status
	r.User = c.Config.User
	if c.State.Running || r.State == "running" || recorded == "running" {
		return "running"
	}
	if (r.State != "created" && r.State != "exited") || (recorded != "created" && recorded != "exited" && recorded != "stopped") || !c.HostConfig.RestartPolicy.IsNone() {
		return "unsafe_state"
	}
	refs := slices.Clone(r.References)
	if len(r.Mounts) == 0 {
		for i, ref := range refs {
			if !filepath.IsLocal(ref) || filepath.Clean(ref) != ref {
				return "mount_conflict"
			}
			refs[i] = "./" + ref
		}
	}
	err = filemanager.WithDatasetDirectories(r.Owner, true, refs, func(m []model.DatasetMount) error {
		if len(r.Mounts) > 0 && !slices.Equal(r.Mounts, m) {
			return errMemberMounts
		}
		expected := map[string]string{"/data": r.Path}
		for _, v := range m {
			expected[v.Target] = v.Source
		}
		for _, v := range c.Mounts {
			if expected[v.Destination] == "" || expected[v.Destination] != v.Source || v.Type != "bind" || v.RW != (v.Destination == "/data") {
				return errMemberMounts
			}
			delete(expected, v.Destination)
		}
		if len(expected) != 0 {
			return errMemberMounts
		}
		r.Resolved = m
		return nil
	})
	if err != nil {
		return "mount_conflict"
	}
	return ""
}

func (r MigrationItem) approval() string {
	r.ProjectBytes = 0 // Other approved workspaces may have entered this project.
	r.Approval = ""
	b, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
