package jumpbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	instances "github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTP and OpenSSH's default scp share a virtual root at the instance workspace.
// Never pass paths to a shell or expose the container or host filesystem.
type transfers struct {
	p         *ssh.Permissions
	scope     *filemanager.Scope
	directory uint
}

func handleSFTP(ch ssh.Channel, p *ssh.Permissions) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, inst, _, err := AuthorizeExecution(ctx, p)
	if err != nil {
		recordSSH(p, "transfer.connect", "denied", "execution_unavailable")
		return
	}
	cli.Close()
	actor, _, _ := GetUserFromPermissions(p)
	if inst.WorkDirectoryID == nil {
		recordSSH(p, "transfer.connect", "denied", "workspace_unavailable")
		return
	}
	scope, err := instances.OpenWorkDirectory(ctx, *inst.WorkDirectoryID, actor, false)
	if err != nil {
		recordSSH(p, "transfer.connect", "denied", "workspace_unavailable")
		return
	}
	defer scope.Close()
	h := &transfers{p, scope, *inst.WorkDirectoryID}
	srv := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h})
	recordSSH(p, "transfer.connect", "success", "")
	status := uint32(0)
	if err := srv.Serve(); err != nil && err != io.EOF {
		status = 1
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
}

func (h *transfers) audit(name, action string, err error) error {
	sum := sha256.Sum256([]byte(name))
	result, reason := "success", ""
	if err != nil {
		result, reason = "failure", "transfer_failed"
		storageReason, _ := filemanager.StorageFailure(err)
		switch {
		case storageReason != "":
			reason = storageReason
		case errors.Is(err, transfer.ErrLegacyUpload):
			result, reason = "denied", "transfer_denied"
		case errors.Is(err, instances.ErrStorageQuota):
			result, reason = "denied", "storage_quota_unavailable"
		case errors.Is(err, os.ErrPermission):
			result, reason = "denied", "access_denied"
		}
	}
	recordSSHTarget(h.p, action, result, reason, fmt.Sprintf("workspace/%d/%x", h.directory, sum[:12]))
	return publicError(err)
}

func publicError(err error) error {
	if err == nil || err == io.EOF {
		return err
	}
	if errors.Is(err, transfer.ErrLegacyUpload) {
		return transfer.ErrLegacyUpload
	}
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if errors.Is(err, os.ErrPermission) {
		return os.ErrPermission
	}
	return sftp.ErrSSHFxFailure
}

func (h *transfers) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	name := strings.TrimPrefix(r.Filepath, "/")
	f, _, err := h.scope.Raw(name)
	if err != nil {
		return nil, h.audit(name, "transfer.download", err)
	}
	return &transferHandle{h: h, name: name, reader: f}, nil
}

func (h *transfers) allowWrite() error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	inst, err := AuthorizeSession(ctx, h.p)
	if err != nil || inst.WorkDirectoryID == nil || *inst.WorkDirectoryID != h.directory {
		return os.ErrPermission
	}
	return instances.RequireWorkspaceWrite(ctx, h.scope, number(h.p, "authorityId") == system.MedAIAdminAuthority)
}

func (h *transfers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	name := strings.TrimPrefix(r.Filepath, "/")
	// OpenSSH scp creates without TRUNC. Both clients send full replacements.
	flags := r.Pflags()
	if !flags.Write || !flags.Creat || flags.Append || flags.Read {
		return nil, h.audit(name, "transfer.upload", os.ErrPermission)
	}
	if err := h.allowWrite(); err != nil {
		return nil, h.audit(name, "transfer.upload", err)
	}
	actor, _, _ := GetUserFromPermissions(h.p)
	u, err := transfer.OpenLegacy(r.Context(), actor, h.directory, name)
	if err != nil {
		return nil, h.audit(name, "transfer.upload", err)
	}
	return &transferHandle{h: h, name: name, upload: u}, nil
}

type transferHandle struct {
	h      *transfers
	name   string
	reader *os.File
	upload *transfer.LegacyUpload
	mu     sync.Mutex
	err    error
}

func (t *transferHandle) TransferError(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err == nil {
		t.err = err
	}
}
func (t *transferHandle) ReadAt(b []byte, off int64) (int, error) {
	n, err := t.reader.ReadAt(b, off)
	if err != nil && err != io.EOF {
		t.TransferError(err)
	}
	return n, publicError(err)
}
func (t *transferHandle) WriteAt(b []byte, off int64) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return 0, publicError(t.err)
	}
	n, err := t.upload.WriteAt(b, off)
	t.err = err
	return n, publicError(err)
}
func (t *transferHandle) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reader != nil {
		return t.h.audit(t.name, "transfer.download", errors.Join(t.err, t.reader.Close()))
	}
	if t.err == nil {
		t.err = t.h.allowWrite()
	}
	if t.err == nil {
		t.err = t.upload.Finish()
	}
	return t.h.audit(t.name, "transfer.upload", t.err)
}

func (h *transfers) Filecmd(r *sftp.Request) error { return os.ErrPermission }

type fileList []os.FileInfo

func (l fileList) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off < 0 || off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[off:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}
func (h *transfers) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	name := strings.TrimPrefix(r.Filepath, "/")
	switch r.Method {
	case "Stat", "Lstat":
		info, err := h.scope.Stat(name)
		if err != nil {
			return nil, publicError(err)
		}
		return fileList{info}, nil
	case "List":
		listing, err := h.scope.List(name, true, false)
		if err != nil {
			return nil, publicError(err)
		}
		var rows fileList
		for _, entry := range listing.Entries {
			if info, err := h.scope.Stat(entry.Path); err == nil {
				rows = append(rows, info)
			}
		}
		return rows, nil
	}
	return nil, os.ErrPermission
}
