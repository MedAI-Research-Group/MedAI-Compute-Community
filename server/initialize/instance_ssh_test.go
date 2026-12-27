package initialize

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/computenode"
	"github.com/flipped-aurora/gin-vue-admin/server/model/imageregistry"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func testInstanceSSHCredentials(t *testing.T, db *gorm.DB, id uint, call func(string, string, string) *httptest.ResponseRecorder, renewSession func()) {
	t.Helper()
	const reset = "/instance/resetPassword"
	const reveal = "/instance/revealPassword"
	const create = "/instance/createInstance"
	const custom = "ComputeAuditSecret!31"
	type envelope struct {
		Code int
		Msg  string
		Data json.RawMessage
	}
	request := func(method, path, body string) envelope {
		t.Helper()
		w := call(method, path, body)
		var result envelope
		if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != 200 || err != nil {
			t.Fatalf("%s %s: HTTP %d, decode error %v", method, path, w.Code, err)
		}
		return result
	}
	detail := fmt.Sprintf("/instance/findInstance?ID=%d", id)
	assertProjection := func(path string, want bool) {
		t.Helper()
		result := request("GET", path, "")
		data := string(result.Data)
		if result.Code != 0 || !strings.Contains(data, fmt.Sprintf(`"hasSshPassword":%t`, want)) ||
			!strings.Contains(data, fmt.Sprintf(`"canRevealSshPassword":%t`, want)) ||
			strings.Contains(data, "initialSshPassword") || strings.Contains(strings.ToLower(data), "sshpasswordhash") || strings.Contains(strings.ToLower(data), "ciphertext") || strings.Contains(data, custom) {
			t.Fatalf("incorrect password projection for %s", path)
		}
	}
	assertCredential := func(result envelope, instanceID uint, expected string) string {
		t.Helper()
		var data struct {
			ID                 uint
			SSHUsername        string
			SSHCommand         string
			InitialSshPassword string
			HasSshPassword     bool
		}
		username := fmt.Sprintf("inst-%d", instanceID)
		if err := json.Unmarshal(result.Data, &data); result.Code != 0 || err != nil ||
			data.ID != instanceID || data.SSHUsername != username || !data.HasSshPassword ||
			!strings.HasPrefix(data.SSHCommand, "ssh -p 2026 "+username+"@") {
			t.Fatalf("invalid credentials response: code %d, message %q, decode error %v", result.Code, result.Msg, err)
		}
		if expected != "" && data.InitialSshPassword != expected {
			t.Fatal("custom password was not returned")
		}
		if expected == "" && (!regexp.MustCompile(`^[A-Za-z0-9]{16}$`).MatchString(data.InitialSshPassword) ||
			!regexp.MustCompile(`[A-Za-z]`).MatchString(data.InitialSshPassword) ||
			!regexp.MustCompile(`[0-9]`).MatchString(data.InitialSshPassword)) {
			t.Fatal("generated password does not meet the policy")
		}
		var hash string
		if err := db.Model(&instance.Instance{}).Where("id = ?", instanceID).Select("ssh_password_hash").Scan(&hash).Error; err != nil {
			t.Fatal(err)
		}
		cost, err := bcrypt.Cost([]byte(hash))
		if err != nil || cost != bcrypt.DefaultCost || bcrypt.CompareHashAndPassword([]byte(hash), []byte(data.InitialSshPassword)) != nil {
			t.Fatal("database does not contain the expected bcrypt hash")
		}
		reopened := request("POST", reveal, fmt.Sprintf(`{"id":%d}`, instanceID))
		var current struct{ SSHPassword string }
		if reopened.Code != 0 || json.Unmarshal(reopened.Data, &current) != nil || current.SSHPassword != data.InitialSshPassword {
			t.Fatal("reveal did not return the current password")
		}
		return data.InitialSshPassword
	}
	assertProjection(detail, false)
	modeOnly := func(mode string) envelope {
		return request("POST", reset, fmt.Sprintf(`{"ID":%d,"modeOnly":true,"sshAuthMode":%q}`, id, mode))
	}
	if data := request("GET", detail, "").Data; !strings.Contains(string(data), `"sshAuthMode":"both"`) {
		t.Fatal("legacy instance lost its default login methods")
	}
	for _, invalid := range []string{"", "password", "both", "invalid"} {
		if modeOnly(invalid).Code == 0 {
			t.Fatalf("accepted mode %q without a password", invalid)
		}
	}
	resetBody := fmt.Sprintf(`{"id":%d,"sshPassword":%q}`, id, custom)
	assertCredential(request("POST", reset, resetBody), id, custom)
	if result := modeOnly("key"); result.Code != 0 || !strings.Contains(string(result.Data), `"sshAuthMode":"key"`) || strings.Contains(strings.ToLower(string(result.Data)), "password") {
		t.Fatal("mode change failed or returned credentials")
	}
	if data := request("POST", reveal, fmt.Sprintf(`{"id":%d}`, id)).Data; !strings.Contains(string(data), custom) {
		t.Fatal("mode change rotated the password")
	}
	assertProjection(detail, true)
	assertProjection("/instance/getInstanceList?page=1&pageSize=10", true)
	var secrets = []string{custom}
	rotated := request("POST", reset, fmt.Sprintf(`{"id":%d}`, id))
	secrets = append(secrets, assertCredential(rotated, id, ""))
	if !strings.Contains(string(rotated.Data), `"sshAuthMode":"key"`) {
		t.Fatal("implicit password reset changed the login method")
	}
	for _, mode := range []string{"password", "both"} {
		if modeOnly(mode).Code != 0 || !strings.Contains(string(request("GET", detail, "").Data), `"sshAuthMode":"`+mode+`"`) {
			t.Fatalf("failed to switch to %s", mode)
		}
	}
	for _, weak := range []string{"aA1!", "lettersOnly", "12345678", "space 123", "control1\n", strings.Repeat("a", 64) + "1"} {
		for _, route := range []string{reset, create} {
			result := request("POST", route, fmt.Sprintf(`{"id":%d,"name":"weak-test","imageId":9999,"specId":9999,"nodeId":9999,"sshPassword":%q}`, id, weak))
			if result.Code == 0 || !strings.Contains(result.Msg, "密码") {
				t.Errorf("%s did not reject an invalid password before provisioning: %q", route, result.Msg)
			}
		}
	}
	if result := request("POST", reset, `{"id":99999999}`); result.Code == 0 {
		t.Fatal("reset succeeded for an unknown instance")
	}

	t.Run("create with custom and generated passwords", func(t *testing.T) {
		imageTag := os.Getenv("MEDAI_TEST_SSH_DOCKER_IMAGE")
		if imageTag == "" {
			t.Skip("MEDAI_TEST_SSH_DOCKER_IMAGE is required to exercise Docker provisioning")
		}
		t.Setenv("EVAL_WORKSPACE_ROOT", t.TempDir())
		image := imageregistry.ImageRegistry{Name: &imageTag, Address: &imageTag, IsOnShelf: ptr(true)}
		spec := cpuSpec("password-test", 1, 1)
		node := computenode.ComputeNode{
			Name: ptr("password-test"), Cpu: ptr(int64(8)), Memory: ptr(int64(16)),
			DockerAddress: ptr("unix:///var/run/docker.sock"), UseTls: ptr(false),
			IsOnShelf: ptr(true), DockerStatus: ptr("connected"),
		}
		for _, record := range []any{&image, &spec, &node} {
			if err := db.Create(record).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, password := range []string{custom, "", "key-only"} {
			name := "ssh-test-" + uuid.NewString()[:12]
			containerName := ""
			t.Cleanup(func() {
				if containerName != "" {
					output, err := exec.Command("docker", "rm", "-f", containerName).CombinedOutput()
					if err != nil {
						t.Errorf("remove test container: %v (%s)", err, output)
					}
				}
			})
			body := fmt.Sprintf(`{"imageId":%d,"specId":%d,"nodeId":%d,"name":%q,"sshPassword":%q}`, image.ID, spec.ID, node.ID, name, password)
			if password == "key-only" {
				body = fmt.Sprintf(`{"imageId":%d,"specId":%d,"nodeId":%d,"name":%q,"sshAuthMode":"key"}`, image.ID, spec.ID, node.ID, name)
			}
			result := request("POST", create, body)
			var created struct {
				ID                  uint
				Name, ContainerName string
			}
			if err := json.Unmarshal(result.Data, &created); result.Code != 0 || err != nil || created.ID == 0 || created.Name != name || created.ContainerName == "" {
				t.Fatalf("create did not return instance fields: code %d, message %q, decode error %v", result.Code, result.Msg, err)
			}
			containerName = created.ContainerName
			if password == "key-only" {
				var row instance.Instance
				if db.First(&row, created.ID).Error != nil || row.SshAuthMode != "key" || row.SshPasswordHash != "" || len(row.SshPasswordCiphertext) != 0 ||
					!strings.Contains(string(result.Data), `"hasSshPassword":false`) || !strings.Contains(string(result.Data), `"initialSshPassword":""`) {
					t.Fatal("key-only creation issued a password")
				}
				continue
			}
			if !strings.Contains(string(result.Data), `"sshAuthMode":"password"`) {
				t.Fatal("new instance did not default to password login")
			}
			secrets = append(secrets, assertCredential(result, created.ID, password))
			if password == custom {
				path := fmt.Sprintf("/instance/files/list?id=%d", created.ID)
				if res := request("GET", path, ""); res.Code != 0 {
					t.Fatalf("initial workspace read: %s", res.Msg)
				}
				renewSession()
				if res := request("GET", path, ""); res.Code != 0 {
					t.Fatalf("same account lost its workspace after session rotation: %s", res.Msg)
				}
			}
		}
	})
	var records []system.SysOperationRecord
	if err := db.Where("path IN ?", []string{create, reset, reveal}).Find(&records).Error; err != nil || len(records) == 0 {
		t.Fatalf("missing operation records: %v", err)
	}
	for _, record := range records {
		for _, secret := range secrets {
			if strings.Contains(record.Body+record.Resp+record.ErrorMessage, secret) {
				t.Errorf("operation %d leaked a credential", record.ID)
			}
		}
	}
}
