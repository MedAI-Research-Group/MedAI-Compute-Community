package instance

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	instanceModel "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestSavedSSHPassword(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	previous := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = previous })
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.AutoMigrate(&instanceModel.Instance{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "key")
	t.Setenv("MEDAI_SSH_PASSWORD_KEY_FILE", path)
	if _, err := PrepareSSHPassword(""); !errors.Is(err, errSSHPasswordKey) {
		t.Fatal("missing configured key must not silently disable encryption")
	}
	key := make([]byte, 32)
	rand.Read(key)
	if err := os.WriteFile(path, key, 0600); err != nil {
		t.Fatal(err)
	}
	password, err := PrepareSSHPassword("")
	if err != nil {
		t.Fatal(err)
	}
	owner := int64(12)
	row := instanceModel.Instance{UserId: &owner}
	if err := password.createRecord(db, &row); err != nil {
		t.Fatal(err)
	}
	var stored instanceModel.Instance
	if err := db.First(&stored, row.ID).Error; err != nil || len(stored.SshPasswordCiphertext) == 0 || bytes.Contains(stored.SshPasswordCiphertext, []byte(password.plaintext)) {
		t.Fatal("creation did not store an encrypted copy")
	}
	service := &InstanceService{}
	ctx := context.Background()
	read := func(want string) {
		t.Helper()
		got, err := service.RevealSSHPassword(ctx, row.ID, uint(owner))
		if got != want || (err != nil) != (want == "") {
			t.Fatal("unexpected password reveal result")
		}
	}
	read(password.plaintext)
	if _, err := service.UpdateSSHCredentials(ctx, row.ID, 13, instanceModel.SSHAuthPassword, nil); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("another user could change the authentication mode")
	}
	if mode, err := service.UpdateSSHCredentials(ctx, row.ID, 12, instanceModel.SSHAuthKey, nil); err != nil || mode != instanceModel.SSHAuthKey {
		t.Fatal("could not enable key login")
	}
	row.SshAuthMode = instanceModel.SSHAuthPassword
	row.SshAuthVersion = 99
	if err := service.UpdateInstance(ctx, row); err != nil {
		t.Fatal(err)
	}
	var after instanceModel.Instance
	if err := db.First(&after, row.ID).Error; err != nil || after.SshAuthMode != instanceModel.SSHAuthKey || after.SshAuthVersion != 1 ||
		after.SshPasswordHash != stored.SshPasswordHash || !bytes.Equal(after.SshPasswordCiphertext, stored.SshPasswordCiphertext) {
		t.Fatal("generic edit changed login mode or credentials")
	}
	read(password.plaintext)
	for _, aad := range [][]byte{
		passwordContext(13, row.ID, password.hash),
		passwordContext(12, row.ID+1, password.hash),
		passwordContext(12, row.ID, "different hash"),
	} {
		if _, err := password.aead.Open(nil, nil, stored.SshPasswordCiphertext, aad); err == nil {
			t.Fatal("accepted a password with a different owner, instance or hash")
		}
	}
	stored.SshPasswordCiphertext[0] ^= 1
	if err := db.Model(&row).UpdateColumn("ssh_password_ciphertext", stored.SshPasswordCiphertext).Error; err != nil {
		t.Fatal(err)
	}
	read("")
	t.Setenv("MEDAI_SSH_PASSWORD_KEY_FILE", "")
	legacy, err := PrepareSSHPassword("")
	if err != nil || legacy.CanReveal() {
		t.Fatal("hash-only mode unavailable")
	}
	if mode, err := service.UpdateSSHCredentials(ctx, row.ID, 12, instanceModel.SSHAuthBoth, &legacy); err != nil || mode != instanceModel.SSHAuthBoth {
		t.Fatal("could not reset password and switch login mode together")
	}
	t.Setenv("MEDAI_SSH_PASSWORD_KEY_FILE", path)
	read("")
	if err := db.First(&stored, row.ID).Error; err != nil || len(stored.SshPasswordCiphertext) != 0 || stored.SshPasswordHash != legacy.hash {
		t.Fatal("hash-only reset did not clear the old encrypted password")
	}
}
