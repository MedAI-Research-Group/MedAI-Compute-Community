package transfer

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
)

// SSH is a client upload, with its own authenticated stream. Neither the
// browser chunk API nor the server-side source worker may transmit its bytes.
func (j *Job) clientUpload() bool { return j.Source == "local" || j.Source == "ssh" }

func (j *Job) canUseSSH() bool {
	if j.Source != "ssh" || j.Kind != "dataset" {
		return false
	}
	switch j.State {
	case "preparing", "pending":
		return true
	case "waiting", "running", "paused", "failed":
		return j.admitted()
	}
	return false
}

func sshGrant(u *system.SysUser) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%d/%d", u.ID, u.UUID, u.AuthorityId, u.SessionVersion))))
}

func (r *Record) issueSSHCode(u *system.SysUser) {
	until := time.Now().UTC().Add(24 * time.Hour)
	r.Job.SSHCodeExpiresAt = &until
	r.Job.SSHCode = rand.Text()
	r.SSHBinding = fmt.Sprintf("%x", sha256.Sum256([]byte(r.Job.SSHCode)))
	r.SSHGrant = sshGrant(u)
}

// ResetSSHCode is an owner-only operation, including for administrators.
func ResetSSHCode(ctx context.Context, actor, id uint) (string, error) {
	mu := jobLock(id)
	mu.Lock()
	defer mu.Unlock()
	r, err := load(ctx, actor, false, id)
	if err != nil || actor == 0 || !r.Job.canUseSSH() || !r.Job.authorized(ctx) {
		return "", errDenied
	}
	var u system.SysUser
	if global.GVA_DB.WithContext(ctx).First(&u, actor).Error != nil {
		return "", errDenied
	}
	r.issueSSHCode(&u)
	r.Job.transition(actor, r.State, "已重置 SSH 上传码，旧码失效")
	if err := r.save(ctx); err != nil {
		return "", err
	}
	return r.Job.SSHCode, nil
}

// A session only identifies one task. The binding is a one-way digest, never
// the password. Recheck it under the job lock before every durable mutation.
type SSHSession struct {
	ID, OwnerID, AuthorityID uint
	Binding                  string
	nextRefresh              time.Time
}

func AuthenticateSSH(ctx context.Context, id uint, secret []byte) (*SSHSession, error) {
	if id == 0 || len(secret) == 0 || len(secret) > 128 {
		return nil, errDenied
	}
	var r Record
	// Do not load multi-megabyte manifests or reconcile external grants on bad passwords.
	digest := fmt.Sprintf("%x", sha256.Sum256(secret))
	if global.GVA_DB.WithContext(ctx).Select("owner_id", "ssh_binding").First(&r, id).Error != nil ||
		subtle.ConstantTimeCompare([]byte(digest), []byte(r.SSHBinding)) != 1 {
		return nil, errDenied
	}
	s := &SSHSession{ID: id, OwnerID: r.OwnerID, Binding: digest}
	if _, err := s.current(ctx); err != nil {
		return nil, errDenied
	}
	return s, nil
}

func (s *SSHSession) current(ctx context.Context) (*Record, error) {
	r, err := load(ctx, s.OwnerID, false, s.ID)
	j := &r.Job
	if err != nil || s.OwnerID == 0 || s.OwnerID != j.OwnerID || s.Binding == "" || s.Binding != r.SSHBinding ||
		!j.canUseSSH() || j.SSHCodeExpiresAt == nil || !time.Now().Before(*j.SSHCodeExpiresAt) {
		return nil, errors.New("上传码已失效或任务已结束，请检查任务详情")
	}
	var u system.SysUser
	if global.GVA_DB.WithContext(ctx).First(&u, s.OwnerID).Error != nil {
		return nil, errDenied
	}
	if u.ExternalSub != nil && time.Now().After(s.nextRefresh) {
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if utils.ReconcileComputeGrant(check, &u) != nil {
			return nil, errDenied
		}
		s.nextRefresh = time.Now().Add(15 * time.Second)
	}
	if !u.ComputeAccessEnabled() || sshGrant(&u) != r.SSHGrant ||
		s.AuthorityID != 0 && s.AuthorityID != u.AuthorityId ||
		u.AuthorityId != system.MedAIAdminAuthority && (j.Visibility != "private" || u.AuthorityId != system.MedAIMemberAuthority || u.ComputeRole != "member" || u.SessionVersion == 0) {
		return nil, errDenied
	}
	s.AuthorityID = u.AuthorityId
	return &r, nil
}

type sshManifest struct {
	Folder bool   `json:"folder"`
	Files  []File `json:"files"`
}

// The first connection freezes the file list for review. Later connections
// must reproduce it exactly, including order, before receiving any offsets.
func (s *SSHSession) prepare(ctx context.Context, m sshManifest) error {
	req := Request{Files: m.Files, Folder: m.Folder}
	size, err := validateFiles(&req)
	if err != nil {
		return err
	}
	mu := jobLock(s.ID)
	mu.Lock()
	defer mu.Unlock()
	r, err := s.current(ctx)
	if err != nil {
		return err
	}
	j := &r.Job
	if j.State == "preparing" {
		j.Size, j.Files, j.Folder = size, req.Files, req.Folder
		j.transition(s.OwnerID, "pending", "已收到 SSH 文件清单，等待审批")
		return r.save(ctx)
	}
	mismatch := errors.New("文件清单有变化，请选择原文件或重新申请")
	if j.Folder != m.Folder || len(j.Files) != len(m.Files) {
		return mismatch
	}
	for i, f := range j.Files {
		f.Received = 0
		if f != m.Files[i] {
			return mismatch
		}
	}
	return nil
}

func (s *SSHSession) begin(ctx context.Context) (*Job, error) {
	mu := jobLock(s.ID)
	mu.Lock()
	defer mu.Unlock()
	r, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	j := &r.Job
	switch j.State {
	case "pending":
		return nil, nil
	case "waiting":
		j.transition(s.OwnerID, "running", "源服务器已开始 SSH 直传")
		if err := r.save(ctx); err != nil {
			return nil, err
		}
	case "running":
	default:
		return nil, errors.New("请先在网页恢复传输，再重新运行命令")
	}
	return j, nil
}

// No job lock is held while waiting for the network, even during approval.
func (s *SSHSession) receive(ctx context.Context, total int64, first *int, b []byte) error {
	mu := jobLock(s.ID)
	mu.Lock()
	defer mu.Unlock()
	r, err := s.current(ctx)
	if err != nil {
		return err
	}
	j := &r.Job
	if j.State != "running" || !j.admitted() || j.Received != total {
		return errState
	}
	if len(b) == 0 {
		if j.Size != total {
			return errInvalid
		}
		return r.finish(ctx)
	}
	if len(b) > ChunkSize || int64(len(b)) > j.Size-total {
		return errInvalid
	}
	for *first < len(j.Files) && j.Files[*first].Received == j.Files[*first].Size {
		(*first)++
	}
	if *first >= len(j.Files) {
		return errInvalid
	}
	return r.stageBytes(ctx, *first, j.Files[*first].Received, b)
}

var activeSSH sync.Map

type sshReply struct {
	Status  string  `json:"status"`
	Offsets []int64 `json:"offsets,omitempty"`
	Message string  `json:"message,omitempty"`
}

// Serve implements medai-dataset-v1. The client waits for the ready message,
// streams precisely the missing bytes in manifest order, then sends SSH EOF.
func (s *SSHSession) Serve(ctx context.Context, stream io.ReadWriter) (err error) {
	enc := json.NewEncoder(stream)
	defer func() {
		if err != nil {
			_ = enc.Encode(sshReply{Status: "error", Message: err.Error()})
		}
	}()
	if _, busy := activeSSH.LoadOrStore(s.Binding, struct{}{}); busy {
		return errors.New("该任务已有连接，请勿重复运行")
	}
	defer activeSSH.Delete(s.Binding)
	const limit = 32 << 20
	limited := &io.LimitedReader{R: stream, N: limit}
	reader := bufio.NewReader(limited)
	line, err := reader.ReadBytes('\n')
	limited.N = 1 << 62
	var m sshManifest
	if err != nil || !utf8.Valid(line) || json.Unmarshal(line, &m) != nil {
		return errInvalid
	}
	if err := s.prepare(ctx, m); err != nil {
		return err
	}
	var j *Job
	for {
		j, err = s.begin(ctx)
		if err != nil {
			return err
		}
		if j != nil {
			break
		}
		if err := enc.Encode(sshReply{Status: "waiting"}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	ready := sshReply{Status: "ready", Offsets: make([]int64, len(j.Files))}
	for i, f := range j.Files {
		ready.Offsets[i] = f.Received
	}
	if err := enc.Encode(ready); err != nil {
		return err
	}
	total, first := j.Received, 0
	buf := make([]byte, min(int64(ChunkSize), j.Size-total))
	for total < j.Size {
		n, readErr := io.ReadFull(reader, buf[:min(int64(len(buf)), j.Size-total)])
		if n > 0 {
			if err := s.receive(ctx, total, &first, buf[:n]); err != nil {
				return err
			}
			total += int64(n)
		}
		if readErr != nil {
			return errors.New("上传中断，请重跑命令续传")
		}
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return errors.New("传输长度不匹配，请重新核对文件")
	}
	if err := s.receive(ctx, total, &first, nil); err != nil {
		return err
	}
	return enc.Encode(sshReply{Status: "done"})
}
