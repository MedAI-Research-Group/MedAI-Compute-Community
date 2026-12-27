package instance

import (
	"fmt"
	"slices"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/audit"
	"github.com/moby/moby/api/types/container"
	"gorm.io/gorm"
)

func trainingDevicesMatch(r *model.TrainingRun, inst *model.Instance, info container.InspectResponse) bool {
	// Older runs have no snapshot. Still check the current assignment against
	// the original container generation and the requested card count.
	ids := inst.GPUDeviceIDs
	if r.LaunchDevices != nil && !slices.Equal(r.LaunchDevices, ids) || r.Cards > 0 && len(ids) != r.Cards {
		return false
	}
	h := info.HostConfig
	return h != nil && len(h.Devices) == 0 && len(h.DeviceCgroupRules) == 0 && verifiedSwitchDevices(h.DeviceRequests, ids)
}

// Persist a transition and its audit event together. Repeated polls of the
// same evidence do not generate new events or move the training clock.
func trainingObservation(db *gorm.DB, r *model.TrainingRun, status, reason, message string) error {
	result := "success"
	if status == "unknown" {
		result = "denied"
		message += "，已撤销自动动作，等待核对"
		if r.Status == status && r.Result == message && r.Action == "keep" {
			return nil
		}
		r.Action = "keep"
	}
	previous, detail := r.Status, r.Result
	r.Status, r.Result = status, message
	return db.Transaction(func(tx *gorm.DB) error {
		// An observation must never replace a later start acknowledgement,
		// cancellation or terminal decision.
		update := tx.Model(r).Where("finished_at IS NULL AND claimed = ? AND cancel_requested = ?", false, r.CancelRequested).
			Where("status = ? AND COALESCE(result, '') = ? AND COALESCE(exec_id, '') = ?", previous, detail, r.ExecID).
			Select("Status", "Result", "Action", "StartedAt").Updates(r)
		if update.Error != nil || update.RowsAffected != 1 {
			return update.Error
		}
		return audit.RecordSystemTx(tx, system.ComputeEvent{
			Action: "training.reconcile", Target: fmt.Sprintf("training/%d", r.ID),
			OwnerID: r.OwnerID, InstanceID: r.InstanceID, Policy: "training.v1", Reason: reason, Result: result,
		})
	})
}
