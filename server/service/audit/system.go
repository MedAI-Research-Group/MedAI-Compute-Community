package audit

import (
	"errors"
	"regexp"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var code = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,63}$")
var target = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,63}(/[0-9]+)?$")

// RecordSystem writes a policy decision without a user session. Callers supply
// server-defined codes and numeric resource IDs only, never raw input or errors.
func RecordSystem(event system.ComputeEvent) error {
	return RecordSystemTx(global.GVA_DB, event)
}

// RecordSystemTx commits the policy event with the state transition it describes.
func RecordSystemTx(db *gorm.DB, event system.ComputeEvent) error {
	if !code.MatchString(event.Policy) || !code.MatchString(event.Action) || !target.MatchString(event.Target) ||
		(event.Reason != "" && !code.MatchString(event.Reason)) || (event.Result != "success" && event.Result != "failure" && event.Result != "denied") {
		return errors.New("invalid system audit metadata")
	}
	if event.RequestID == "" {
		event.RequestID = uuid.NewString()
	} else if err := uuid.Validate(event.RequestID); err != nil {
		return err
	}
	event.ActorID, event.ActorKind = 0, "system"
	return db.Create(&system.SysOperationRecord{ComputeEvent: event}).Error
}
