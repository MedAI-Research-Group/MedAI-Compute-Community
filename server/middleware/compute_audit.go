package middleware

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

var computeActions = map[string]string{
	"/instance/environmentInventory": "environment.inspect",
	"/instance/idleStop":             "idle.stop",
	"/productSpec/updateProductSpec": "spec.update",
	"/instance/createInstance":       "instance.create",
	"/instance/updateInstance":       "instance.update",
	"/instance/deleteInstance":       "instance.delete",
	"/instance/deleteInstanceByIds":  "instance.delete",
	"/instance/resetPassword":        "credential.reset",
	"/instance/revealPassword":       "credential.reveal",
	"/instance/getContainerLogs":     "instance.logs",
	"/instance/terminal":             "terminal.connect",
	"/instance/jupyter":              "jupyter.change",
	"/instance/tensorboard":          "tensorboard.change",
	"/instance/startInstance":        "instance.start",
	"/instance/startContainer":       "instance.start",
	"/instance/stopInstance":         "instance.stop",
	"/instance/stopContainer":        "instance.stop",
	"/instance/restartInstance":      "instance.restart",
	"/instance/restartContainer":     "instance.restart",
	"/workDirectories/delete":        "directory.delete",
	"/workDirectories/copy":          "directory.copy",
	"/workDirectories/owner":         "directory.assign",
}

func auditAction(route, method string) string {
	switch {
	case route == "/instance/datasetDuplicates" && method == "POST":
		return "dataset.duplicate.request"
	case route == "/instance/transfers" && method == "PUT":
		return "transfer.chunk"
	case route == "/instance/transfers" && method == "POST":
		return "transfer.change"
	case route == "/models" && method == "DELETE":
		return "model.delete"
	case route == "/models" && method == "PUT":
		return "model.update"
	case route == "/instance/datasetLibrary" && method == "PUT":
		return "dataset.update"
	case route == "/models/reviews" && method == "POST":
		return "model.apply"
	case route == "/models/reviews/decision":
		return "model.review"
	case route == "/models/reviews/file":
		return "model.verify"
	case route == "/hostSystem/devComponents" && method == "POST":
		return "editor.cache"
	case route == "/hostSystem/devComponents" && method == "DELETE":
		return "editor.prune"
	case route == "/hostSystem/networkPolicy" && method == "POST":
		return "network.allow"
	case route == "/hostSystem/networkPolicy" && method == "DELETE":
		return "network.revoke"
	case method == "POST" && route == "/instance/shutdownPlan":
		return "shutdown.change"
	case method == "POST" && route == "/instance/gpuInventory":
		return "gpu.control"
	case method == "POST" && route == "/instance/gpuQueue":
		return "queue.change"
	case method == "POST" && route == "/instance/switchSpec":
		return "spec.switch"
	case method == "POST" && route == "/instance/gpuGrant":
		return "grant.change"
	case method == "POST" && route == "/instance/gpuUsage":
		return "report.authorize"
	case method == "POST" && route == "/instance/training":
		return "training.change"
	case route == "/instance/dependencies":
		return "dependencies.export"
	case route == "/instance/snapshots" && method == "POST":
		return "snapshot.save"
	case route == "/instance/snapshots" && method == "DELETE":
		return "snapshot.delete"
	case route == "/instance/sshKeys" && method == "POST":
		return "credential.register"
	case route == "/instance/sshKeys" && method == "DELETE":
		return "credential.revoke"

	case route == "/instance/idle" && method == "POST":
		return "idle.confirm"
	case route == "/instance/idle" && method == "PUT":
		return "idle.policy"
	case (route == "/instance/systemDisk" || route == "/instance/storageQuota" || route == "/instance/computeQuota") && method == "PUT":
		return "quota.update"
	case route == "/instance/datasetLibrary" && method == "DELETE":
		return "dataset.delete"
	case route == "/instance/datasetReview":
		return "dataset.review"
	case strings.HasPrefix(route, "/datasets/") && method == "GET":
		return "dataset.access"
	case route == "/instance/files/raw" || route == "/workDirectories/files/raw":
		return "file.download"
	case strings.Contains(route, "/files/") && method != "GET":
		return "file." + route[strings.LastIndex(route, "/")+1:]
	default:
		return computeActions[route]
	}
}

// ComputeAudit wraps JWT and Casbin so rejected requests use the same event format.
// Response bodies, streams, headers and arbitrary error text are never captured.
func ComputeAudit(c *gin.Context) {
	route := strings.TrimPrefix(c.FullPath(), global.GVA_CONFIG.System.RouterPrefix)
	action := auditAction(route, c.Request.Method)
	if route == "/instance/training" && c.Query("artifact") != "" {
		action = "training.download"
	}
	c.Set("computeAudit", action != "")
	e := system.ComputeEvent{RequestID: uuid.NewString(), Action: action, ActorKind: "anonymous"}
	c.Header("X-Request-ID", e.RequestID)
	// A terminal may stay open for days. Record its connection as soon as Docker attaches.
	if action == "terminal.connect" {
		c.Set("terminalAttached", func() {
			e.Result = "success"
			recordRequest(c, route, e)
			c.Set("terminalRecorded", true)
		})
	}
	c.Next()
	if c.GetBool("terminalRecorded") {
		e.Action, e.Reason = "terminal.disconnect", c.GetString("terminalReason")
		if e.Reason == "stream_error" {
			e.Result = "failure"
		}
		recordRequest(c, route, e)
		return
	}
	if c.GetBool("sshModeOnly") {
		e.Action = "credential.mode"
	}
	if c.GetBool("snapshotRestore") {
		e.Action = "snapshot.restore"
	}
	if c.GetBool("forceSwitch") {
		e.Action = "spec.force_switch"
	}
	status := c.Writer.Status()
	switch {
	case c.GetString("auditReason") == "directory_unavailable" || c.GetString("auditReason") == "invalid_parameters" || c.GetString("auditReason") == "storage_full" || c.GetString("auditReason") == "storage_quota_unavailable":
		e.Result, e.Reason = "denied", c.GetString("auditReason")
	case status == 401:
		e.Result, e.Reason = "denied", "authentication_required"
	case status == 403 || c.GetBool("permissionDenied"):
		e.Result, e.Reason = "denied", "permission_denied"
	case c.GetString("auditReason") == "quota_exceeded" || c.GetString("auditReason") == "node_capacity":
		e.Result, e.Reason = "denied", c.GetString("auditReason")
	case action == "terminal.connect":
		e.Result, e.Reason = "failure", "terminal_unavailable"
	case status >= 400 || c.GetBool("operationFailed"):
		e.Result, e.Reason = "failure", "operation_failed"
		if status >= 400 {
			e.Reason = fmt.Sprintf("http_%d", status)
		}
		if reason := c.GetString("auditReason"); reason != "" {
			e.Reason = reason
		}
	default:
		e.Result = "success"
	}
	if e.Action == "" {
		if e.Result != "denied" {
			return
		}
		e.Action = "access.denied"
	}
	recordRequest(c, route, e)
}

func auditID(s string) uint {
	id, err := utils.ParseComputeID(s)
	if err != nil {
		return 0
	}
	return id
}

func fingerprint(path string) string {
	sum := sha256.Sum256([]byte(path))
	return fmt.Sprintf("%x", sum[:12])
}

func recordRequest(c *gin.Context, route string, e system.ComputeEvent) {
	if claims, ok := c.Get("claims"); ok {
		user := claims.(*request.CustomClaims)
		e.ActorID = user.BaseClaims.ID
		e.ActorKind = "member"
		if user.AuthorityId == system.MedAIAdminAuthority {
			e.ActorKind = "admin"
		}
	}
	if raw, ok := c.Get("idleEvents"); ok {
		for _, item := range raw.([]system.ComputeEvent) {
			item.RequestID, item.ActorID, item.ActorKind = e.RequestID, e.ActorID, e.ActorKind
			saveAudit(c, item)
		}
		return
	}
	id := c.GetUint("auditID")
	// A policy rejection precedes JSON binding. Read only a bounded metadata projection
	// after the handler chain, never a file upload, terminal or credential value.
	if e.Result == "denied" && e.ActorID != 0 && id == 0 && (route == "/instance/systemDisk" || route == "/hostSystem/networkPolicy" || e.Action == "instance.create" || e.Action == "spec.update" || e.Action == "credential.reset" || e.Action == "credential.reveal" || e.Action == "instance.update" || strings.HasPrefix(e.Action, "directory.")) {
		var ref struct {
			ID              uint
			MountedDatasets []string
			ModelVersionIDs []uint
			OwnerID         uint
			IP              string
			Port            uint16
		}
		if json.NewDecoder(io.LimitReader(c.Request.Body, 64<<10)).Decode(&ref) == nil {
			if route == "/instance/systemDisk" {
				id = ref.OwnerID
			} else if route == "/hostSystem/networkPolicy" {
				c.Set("networkTarget", fmt.Sprintf("%s:%d", ref.IP, ref.Port))
			} else if e.Action == "instance.create" {
				c.Set("auditMounts", ref.MountedDatasets)
				c.Set("auditModelVersions", ref.ModelVersionIDs)
			} else {
				id = ref.ID
			}
		}
	}
	e.Target = route
	if strings.HasPrefix(e.Action, "model.") {
		e.OwnerID = c.GetUint("auditOwnerID")
		if target := c.GetString("modelTarget"); target != "" {
			e.Target = target
		} else if id != 0 && (e.Action == "model.review" || e.Action == "model.verify") {
			e.Target = fmt.Sprintf("model/review/%d", id)
		}
		e.Policy = c.GetString("modelDecision")
	}
	isFile := strings.Contains(route, "/files/")
	if isFile {
		id = auditID(c.Query("id"))
	}
	switch {
	case route == "/instance/datasetReview" || route == "/instance/datasetLibrary" || route == "/instance/datasetImpact" || route == "/instance/datasetDuplicates":
		e.OwnerID = c.GetUint("auditOwnerID")
		if target := c.GetString("datasetTarget"); target != "" {
			e.Target = target
		}
		if decision := c.GetString("datasetDecision"); decision != "" {
			e.Policy = decision
			if decision == "approve" || decision == "retry" {
				e.Action = "dataset.publish"
			}
		}
	case route == "/instance/gpuInventory" && e.Action == "gpu.control":
		node, device := c.GetUint("gpuNode"), c.GetString("gpuDevice")
		if e.Result == "denied" && e.ActorID != 0 && node == 0 {
			var ref struct {
				NodeID uint
				UUID   string
			}
			if json.NewDecoder(io.LimitReader(c.Request.Body, 4096)).Decode(&ref) == nil {
				node, device = ref.NodeID, ref.UUID
			}
		}
		if node != 0 && device != "" {
			e.Target = fmt.Sprintf("gpu/%d/%s", node, fingerprint(strings.ToLower(device)))
		}
	case route == "/instance/transfers":
		if id != 0 {
			e.Target = fmt.Sprintf("transfer/%d", id)
		}
		e.OwnerID = c.GetUint("auditOwnerID")
		switch action := c.GetString("transferAction"); action {
		case "submit", "approve", "reject", "withdraw", "start", "pause", "retry", "cancel", "finish", "inspect", "browse", "grant", "revoke", "chunk", "sshCode":
			e.Action = "transfer." + action
		}
	case route == "/instance/gpuUsage":
		// Successful grants and revocations are audited in the permission transaction.
		if c.GetBool("reportAuditRecorded") {
			return
		}
		e.OwnerID = c.GetUint("auditOwnerID")
		if id != 0 {
			e.Target = fmt.Sprintf("viewer/%d", id)
		}
	case route == "/instance/gpuQueue":
		switch {
		case c.GetBool("auditQueuePolicy"):
			e.Target = "queue/policy"
		case id != 0:
			e.Target = fmt.Sprintf("queue/%d", id)
			var row instance.GPURequest
			if global.GVA_DB.Select("owner_id", "instance_id").First(&row, id).Error == nil {
				e.OwnerID, e.InstanceID = row.OwnerID, row.InstanceID
			}
		case c.GetUint("auditInstanceID") != 0:
			recordInstance(c, e, c.GetUint("auditInstanceID"))
			return
		}
	case route == "/instance/gpuGrant":
		switch c.GetString("quotaChange") {
		case "defaults":
			e.Target = "grant/defaults"
		case "grantReviewer", "revokeReviewer":
			e.OwnerID = c.GetUint("auditOwnerID")
			e.Target = fmt.Sprintf("grant/reviewer/%d", c.GetUint("auditViewerID"))
		default:
			if id != 0 {
				e.Target = fmt.Sprintf("grant/%d", id)
				var row instance.GPUGrant
				if global.GVA_DB.Select("owner_id", "instance_id").First(&row, id).Error == nil {
					e.OwnerID, e.InstanceID = row.OwnerID, row.InstanceID
				}
			} else if c.GetString("quotaChange") == "submit" {
				e.OwnerID = e.ActorID
			}
		}
	case e.Action == "training.download":
		e.OwnerID = e.ActorID
		e.Target = "training/" + fingerprint(c.Query("artifact"))
	case route == "/instance/training" || route == "/instance/jupyter" || route == "/instance/tensorboard" || route == "/instance/switchSpec" || route == "/instance/shutdownPlan":
		recordInstance(c, e, id)
		return
	case e.Action == "snapshot.delete":
		e.OwnerID = e.ActorID
		e.Target = "snapshot/" + fingerprint(c.Query("snapshotId"))
	case route == "/hostSystem/devComponents":
		e.Target = "editor/" + fingerprint(c.GetString("componentCommit"))
	case route == "/hostSystem/networkPolicy":
		e.Target = "network/policy"
		if target := c.GetString("networkTarget"); target != "" {
			e.Target = "network/" + fingerprint(target)
		}
	case route == "/instance/systemDisk":
		e.OwnerID = id
		e.Target = fmt.Sprintf("storage/system-disk/%d", id)
		if change := c.GetString("diskChange"); change != "" {
			e.Target += "/" + change
		}
	case route == "/instance/storageQuota":
		e.OwnerID = id
		e.Target = fmt.Sprintf("storage/%s/%d/%s", c.GetString("storageKind"), id, c.GetString("storageChange"))
	case route == "/instance/sshKeys":
		e.Target = fmt.Sprintf("ssh-key/%d", id)
		if e.Result == "success" {
			e.OwnerID = e.ActorID
		}
	case e.Action == "idle.policy":
		e.Target = "idle"
	case e.Action == "quota.update":
		e.OwnerID = id
		e.Target = fmt.Sprintf("quota/%d", id)
		if e.Result == "success" {
			e.Target += "/" + c.GetString("quotaChange")
		}
	case e.Action == "spec.update":
		e.Target = fmt.Sprintf("spec/%d", id)
	case strings.HasPrefix(route, "/instance/"):
		if !isFile && route != "/instance/createInstance" && route != "/instance/resetPassword" && route != "/instance/revealPassword" && route != "/instance/updateInstance" {
			id = auditID(c.Query("ID"))
		}
		if route == "/instance/deleteInstanceByIds" && e.ActorID != 0 {
			seen := map[uint]bool{}
			deleted := map[uint]bool{}
			for _, raw := range c.GetStringSlice("auditDeleted") {
				deleted[auditID(raw)] = true
			}
			for _, raw := range c.QueryArray("IDs[]") {
				n := auditID(raw)
				if !seen[n] {
					seen[n] = true
					item := e
					if deleted[n] {
						item.Result, item.Reason = "success", ""
					}
					recordInstance(c, item, n)
				}
			}
			if len(seen) > 0 {
				return
			}
		}
		recordInstance(c, e, id)
		return
	case strings.HasPrefix(route, "/workDirectories/") && id != 0:
		var dir instance.WorkDirectory
		if global.GVA_DB.Unscoped().Select("owner_id").First(&dir, id).Error == nil && dir.OwnerID != nil {
			e.OwnerID = *dir.OwnerID
		}
		e.Target = fmt.Sprintf("directory/%d", id)
	case strings.HasPrefix(route, "/datasets/"):
		e.Target = "dataset/legacy"
		switch c.Query("visibility") {
		case "private":
			e.Target = "dataset/private"
			e.OwnerID = e.ActorID
		case "public":
			e.Target = "dataset/public"
		}
		if version := auditID(c.Query("versionId")); version != 0 {
			e.Target += fmt.Sprintf("/version/%d", version)
			if review := auditID(c.Query("reviewId")); review != 0 {
				e.OwnerID = c.GetUint("auditOwnerID")
				e.Target += fmt.Sprintf("/review/%d", review)
			}
		}
	}
	saveAudit(c, e)
}

func recordInstance(c *gin.Context, e system.ComputeEvent, id uint) {
	e.InstanceID = id
	if id != 0 {
		e.Target = fmt.Sprintf("instance/%d", id)
		var inst instance.Instance
		if global.GVA_DB.Unscoped().Select("user_id").First(&inst, id).Error == nil && inst.UserId != nil && *inst.UserId > 0 {
			e.OwnerID = uint(*inst.UserId)
		}
	} else if e.Action == "instance.create" || e.Action == "snapshot.restore" {
		e.OwnerID = e.ActorID
	}
	saveAudit(c, e)
	if e.Action != "instance.create" && e.Action != "snapshot.restore" {
		return
	}
	if directory := c.GetUint("auditDirectory"); directory != 0 {
		child := e
		child.Action = "directory.bind"
		child.Target = fmt.Sprintf("directory/%d", directory)
		var dir instance.WorkDirectory
		if global.GVA_DB.Unscoped().Select("owner_id").First(&dir, directory).Error == nil && dir.OwnerID != nil {
			child.OwnerID = *dir.OwnerID
		}
		saveAudit(c, child)
	}
	versions, _ := c.Get("auditModelVersions")
	ids, _ := versions.([]uint)
	seenModels := make(map[uint]bool)
	for _, id := range ids {
		if id == 0 || seenModels[id] {
			continue
		}
		seenModels[id] = true
		child := e
		child.Action = "model.mount"
		child.Target = fmt.Sprintf("model/version/%d", id)
		saveAudit(c, child)
	}
	seen := map[string]bool{}
	for _, mount := range c.GetStringSlice("auditMounts") {
		if seen[mount] {
			continue
		}
		seen[mount] = true
		child := e
		child.Action = "dataset.mount"
		visibility := "legacy"
		if strings.HasPrefix(mount, "public:") {
			visibility = "public"
		} else if strings.HasPrefix(mount, "private:") {
			visibility = "private"
		}
		child.Target = "dataset/" + visibility + "/" + fingerprint(mount)
		if id, ok := instance.DatasetVersionID(mount); ok {
			child.Target = fmt.Sprintf("dataset/%s/version/%d", visibility, id)
		}
		saveAudit(c, child)
	}
}

func saveAudit(c *gin.Context, e system.ComputeEvent) {
	record := system.SysOperationRecord{Path: c.FullPath(), Method: c.Request.Method, Status: c.Writer.Status(), UserID: int(e.ActorID)}
	if strings.Contains(c.FullPath(), "/files/") || e.Action == "dataset.access" || e.Action == "model.verify" {
		record.Body, record.Resp = "[文件内容已省略]", "[文件内容已省略]"
		name := c.GetString("auditFile")
		if name == "" {
			name = c.Query("path")
		}
		if name != "" {
			e.Target += "/" + fingerprint(name)
		}
	}
	if event := c.GetString("systemDiskEvent"); event != "" && e.Action != "dataset.mount" && e.Action != "model.mount" && e.Action != "directory.bind" {
		record.ErrorMessage = "system-disk: " + event
	}
	record.ComputeEvent = e
	if global.GVA_DB.Create(&record).Error != nil {
		global.GVA_LOG.Error("算力审计写入失败", zap.String("requestId", e.RequestID))
	}
}
