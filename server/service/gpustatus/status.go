// Package gpustatus projects scheduler observations onto the group dashboard.
// Inventory and allocation identifiers stay on the server.
package gpustatus

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/service/hostmetrics"
	"gorm.io/gorm"
)

const (
	idleWindow = 30 * time.Minute
	maxGap     = 55 * time.Second
	// Historical labels are display-only. They never extend the idle window.
	dashboardHistory = 2 * time.Minute
)

type Device struct {
	ControlKey        string
	CanVerify         bool
	RequestsPaused    bool
	ObservedSince     time.Time
	HostPhase         string
	HostAccount       string
	Contributed       bool
	UnavailableHint   string
	HostReason        string
	HostUntil         time.Time
	State             string
	InstanceID        uint
	Requestable       bool
	NeedsVerification bool
}

type Snapshot struct {
	Updating     bool
	Switching    []string
	At           time.Time
	NodeID       uint
	Devices      map[string]Device
	PrivatePools map[uint]bool
	idle         map[uint]string
	quiet        map[uint]quietPeriod
}

type quietPeriod struct {
	start, last time.Time
	run         string
	lowerBound  bool
}

// Status is the only per-card object exposed to clients.
type Status struct {
	ControlKey      string `json:"controlKey,omitempty"`
	CanVerify       bool   `json:"canVerify,omitempty"`
	ControlNode     uint   `json:"controlNode,omitempty"`
	RequestsPaused  bool   `json:"requestsPaused,omitempty"`
	ObservedSeconds *int64 `json:"observedSeconds,omitempty"`
	IdleSeconds     *int64 `json:"idleSeconds,omitempty"`
	IdleLowerBound  bool   `json:"idleLowerBound,omitempty"`
	IdleWait        *int64 `json:"idleWait,omitempty"`
	HostPhase       string `json:"hostPhase,omitempty"`
	HostAccount     string `json:"hostAccount,omitempty"`
	Contributed     bool   `json:"contributed,omitempty"`
	UnavailableHint string `json:"unavailableHint,omitempty"`
	HostReason      string `json:"hostReason,omitempty"`
	HostSeconds     *int64 `json:"hostSeconds,omitempty"`
	State           string `json:"state"`
	Previous        string `json:"previous,omitempty"`
	Owner           string `json:"owner,omitempty"`
	Seconds         *int64 `json:"seconds,omitempty"`
	IdleCandidate   string `json:"idleCandidate,omitempty"`
	IdleHint        string `json:"idleHint,omitempty"`
	NodeID          uint   `json:"nodeId,omitempty"`
}

// The fingerprint identifies an observation, never grants permission.
func CandidateToken(a model.GPUAllocation, run string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d/%s/%s", a.NodeID, a.ID, a.InstanceID, a.OwnerID, a.Device, run))))
}

// IdleRun is empty when the latest continuous window is not idle.
func (s *Snapshot) IdleRun(allocation uint) string { return s.idle[allocation] }

// MeasureIdle runs once per inventory refresh, independently of viewer count.
// A gap, a different run or a nonzero sample starts a new observation window.
func (s *Snapshot) MeasureIdle(db *gorm.DB) error {
	active := db.Model(&model.GPUAllocation{}).Select("id").Where("node_id = ? AND released_at IS NULL AND pending = ?", s.NodeID, false)
	var samples []model.GPUReading
	if err := db.Where("allocation_id IN (?) AND at BETWEEN ? AND ?", active, s.At.Add(-idleWindow-2*maxGap), s.At).Order("allocation_id, at").Find(&samples).Error; err != nil {
		return err
	}
	s.idle = make(map[uint]string)
	s.quiet = make(map[uint]quietPeriod)
	var prev model.GPUReading
	var start time.Time
	var truncated bool
	for _, r := range samples {
		if r.AllocationID != prev.AllocationID || r.Run != prev.Run || r.At.Sub(prev.At) > maxGap {
			start = time.Time{}
		}
		if r.Run == "" || r.Utilization == nil || r.Memory == nil || *r.Utilization != 0 || *r.Memory != 0 {
			start = time.Time{}
		} else if start.IsZero() {
			start = r.At
			truncated = r.AllocationID != prev.AllocationID && s.At.Sub(start) >= idleWindow+maxGap
		}
		if !start.IsZero() && s.At.Sub(r.At) <= maxGap {
			s.quiet[r.AllocationID] = quietPeriod{start, r.At, r.Run, truncated}
		} else {
			delete(s.quiet, r.AllocationID)
		}
		if !start.IsZero() && r.At.Sub(start) >= idleWindow && s.At.Sub(r.At) <= maxGap {
			s.idle[r.AllocationID] = r.Run
		} else {
			delete(s.idle, r.AllocationID)
		}
		prev = r
	}
	return nil
}

// Extend display history across overlapping observations only. Admission
// continues to use the independently verified 30-minute sample window.
func (s *Snapshot) TrackDurations(previous *Snapshot) {
	continuous := previous != nil && s.NodeID == previous.NodeID && !s.At.Before(previous.At) && s.At.Sub(previous.At) <= maxGap
	for id, card := range s.Devices {
		card.ObservedSince = s.At
		if continuous {
			old := previous.Devices[id]
			if old.State == card.State && old.HostPhase == card.HostPhase && old.HostAccount == card.HostAccount && old.HostReason == card.HostReason && !old.ObservedSince.IsZero() {
				card.ObservedSince = old.ObservedSince
			}
		}
		s.Devices[id] = card
	}
	if !continuous {
		return
	}
	for id, q := range s.quiet {
		old, ok := previous.quiet[id]
		if ok && q.lowerBound && q.run == old.run && !q.start.After(old.last) && old.start.Before(q.start) {
			q.start, q.lowerBound = old.start, old.lowerBound
			s.quiet[id] = q
		}
	}
}

type account struct {
	ID                                 uint
	SessionVersion                     uint64
	NickName, ExternalSub, WorkspaceID string
}

// DashboardView may show a short history during a handoff or a missed probe.
// No stale observation is a live free card or an invitation to reclaim one.
// Owner information and application tokens come exclusively from View.
func (s *Snapshot) DashboardView(db *gorm.DB, viewer *request.CustomClaims, now time.Time, workspace func(context.Context, string, uint64) string) (map[string]Status, error) {
	if s == nil || viewer == nil || !viewer.CanUsePersonalTools() || now.Before(s.At) {
		return nil, nil
	}
	age := now.Sub(s.At)
	var err error
	if !s.Updating && age <= maxGap {
		var current map[string]Status
		current, err = s.View(db, viewer, now, workspace)
		if err == nil {
			return current, nil
		}
	}
	result := make(map[string]Status)
	if age <= dashboardHistory {
		for id, card := range s.Devices {
			var previous string
			switch card.State {
			case "available":
				previous = "free"
			case "allocated", "external":
				previous = "occupied"
			case "reserved", "checking", "failed", "paused":
				previous = card.State
			case "unknown":
				continue
			default:
				previous = "unavailable"
			}
			result[id] = Status{State: "updating", Previous: previous}
		}
	}
	for _, id := range s.Switching {
		result[id] = Status{State: "switching"}
	}
	return result, err
}

// Recheck active allocations and current group bindings on every request.
// Never put a viewer's names in shared metrics or the monitor's history.
func (s *Snapshot) View(db *gorm.DB, viewer *request.CustomClaims, now time.Time, workspace func(context.Context, string, uint64) string) (map[string]Status, error) {
	if s == nil || now.Before(s.At) || now.Sub(s.At) > maxGap || viewer == nil || viewer.BaseClaims.ID == 0 {
		return nil, nil
	}
	admin := viewer.AuthorityId == system.MedAIAdminAuthority
	if !viewer.CanUsePersonalTools() {
		return nil, nil
	}
	var rows []model.GPUAllocation
	if err := db.Where("node_id = ? AND released_at IS NULL", s.NodeID).Find(&rows).Error; err != nil {
		return nil, err
	}
	active := make(map[string]model.GPUAllocation)
	ids := []uint{viewer.BaseClaims.ID}
	// Fleet visibility alone never authorizes returning a borrowed GPU.
	checkGroup := make(map[uint]bool)
	for _, a := range rows {
		if _, duplicate := active[a.Device]; duplicate {
			active[a.Device] = model.GPUAllocation{}
			continue
		}
		active[a.Device] = a
		ids = append(ids, a.OwnerID)
		if card := s.Devices[a.Device]; card.Contributed && card.Requestable {
			checkGroup[viewer.BaseClaims.ID], checkGroup[a.OwnerID] = true, true
		}
	}
	accounts := map[uint]account{}
	if len(rows) > 0 {
		q := db.Model(&system.SysUser{}).Select("id, nick_name, external_sub, session_version").
			Where("id IN ? AND enable = 1 AND pulse_disabled = ?", ids, false)
		q = q.Where("id <> ? OR (uuid = ? AND session_version = ? AND authority_id = ?)", viewer.BaseClaims.ID, viewer.UUID, viewer.SessionVersion, viewer.AuthorityId)
		if !admin {
			q = q.Where("compute_role = ? AND authority_id = ? AND session_version > 0 AND external_sub <> ''", "member", system.MedAIMemberAuthority)
		}
		var users []account
		if err := q.Scan(&users).Error; err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Second)
		defer cancel()
		for _, u := range users {
			if (!admin || checkGroup[u.ID]) && u.ExternalSub != "" && u.SessionVersion != 0 {
				u.WorkspaceID = workspace(ctx, u.ExternalSub, u.SessionVersion)
			}
			accounts[u.ID] = u
		}
	}
	group := accounts[viewer.BaseClaims.ID].WorkspaceID
	result := make(map[string]Status, len(s.Devices))
	for uuid, card := range s.Devices {
		status := Status{State: "unavailable", Contributed: card.Contributed, UnavailableHint: card.UnavailableHint}
		a, found := active[uuid]
		switch card.State {
		case "available":
			status.State = "free"
			if found {
				status.State = "unknown"
			}
		case "reserved", "external", "unknown", "checking", "failed", "paused":
			status.State = card.State
		case "allocated":
			status.State = "unknown"
			if found && a.ID != 0 && card.InstanceID != 0 && a.InstanceID == card.InstanceID && !a.Pending && !a.StartedAt.After(s.At) && !a.StartedAt.IsZero() {
				status.State = "occupied"
				owner := accounts[a.OwnerID]
				sameGroup := group != "" && (a.WorkspaceID == "" || group == a.WorkspaceID) && group == owner.WorkspaceID && owner.ExternalSub == a.OwnerSubject
				if admin || sameGroup {
					status.Owner = strings.TrimSpace(owner.NickName)
					seconds := int64(now.Sub(a.StartedAt) / time.Second)
					status.Seconds = &seconds
				}
				visiblePeer := status.Seconds != nil && accounts[viewer.BaseClaims.ID].ID != 0 && owner.ID != 0 && owner.ExternalSub == a.OwnerSubject
				canBorrow := !card.Contributed || (sameGroup && !s.PrivatePools[a.OwnerID])
				if q, ok := s.quiet[a.ID]; ok && status.Seconds != nil && card.HostReason == "" {
					seconds := int64(now.Sub(q.start) / time.Second)
					status.IdleSeconds, status.IdleLowerBound = &seconds, q.lowerBound
					if card.Requestable && canBorrow && visiblePeer && viewer.BaseClaims.ID != a.OwnerID && !s.PrivatePools[viewer.BaseClaims.ID] && s.IdleRun(a.ID) == "" {
						wait := max(int64(0), int64(idleWindow/time.Second)-seconds)
						status.IdleWait = &wait
					}
				}
				if run := s.IdleRun(a.ID); run != "" {
					status.State = "idle"
					switch {
					case !visiblePeer:
						// Fleet visibility alone does not validate the applicant or allocation.
					case viewer.BaseClaims.ID == a.OwnerID:
						status.IdleHint = "你已占用这张卡，可在实例管理中归还"
					case s.PrivatePools[viewer.BaseClaims.ID]:
						status.IdleHint = "贡献者账号使用自己的显卡池"
					case card.Contributed && s.PrivatePools[a.OwnerID]:
						status.IdleHint = "贡献者自用中，暂不可申请"
					case !canBorrow:
						status.IdleHint = "仅限与借用人同组的成员申请"
					case card.Requestable:
						status.IdleCandidate = CandidateToken(a, run)
						status.NodeID = s.NodeID
						if card.NeedsVerification {
							status.IdleHint = "验证已过期，可先申请，归还后自动复验"
						}
					}
				}
			}
		}
		if !card.ObservedSince.IsZero() && (status.State == "free" || status.State == "external" || status.State == "reserved" || status.State == "checking" || status.State == "failed" || status.State == "unavailable" || status.State == "paused") {
			seconds := int64(now.Sub(card.ObservedSince) / time.Second)
			status.ObservedSeconds = &seconds
		}
		if card.HostReason != "" {
			status.HostPhase = card.HostPhase
			if admin {
				status.HostAccount = card.HostAccount
			}
			status.HostReason = card.HostReason
			if !card.HostUntil.IsZero() {
				left := max(int64(0), int64(card.HostUntil.Sub(now).Seconds()))
				status.HostSeconds = &left
			}
			if status.State == "idle" {
				status.State = "occupied"
				status.IdleCandidate, status.NodeID, status.IdleHint = "", 0, ""
			}
		}
		if admin && card.ControlKey != "" {
			status.ControlKey, status.ControlNode = card.ControlKey, s.NodeID
			status.CanVerify = card.CanVerify && !found
		}
		if card.RequestsPaused {
			status.RequestsPaused = true
			status.IdleWait, status.IdleCandidate, status.NodeID, status.IdleHint = nil, "", 0, ""
		}
		result[uuid] = status
	}
	return result, nil
}

// ByIndex joins on hardware identity before dropping it from the response.
// Newer activity overrides an earlier free or idle observation.
func ByIndex(cards []hostmetrics.GPU, states map[string]Status) map[int]Status {
	out := make(map[int]Status)
	for _, c := range cards {
		status, ok := states[c.UUID]
		if !ok || c.UUID == "" {
			continue
		}
		if c.UtilizationPercent == nil || c.MemoryUsedMiB == nil || *c.UtilizationPercent != 0 || *c.MemoryUsedMiB != 0 {
			status.CanVerify = false
			status.IdleSeconds, status.IdleWait, status.IdleLowerBound = nil, nil, false
			switch status.State {
			case "updating":
				if status.Previous == "free" {
					status.Previous = ""
				}
			case "free":
				status.State = "unknown"
				status.ObservedSeconds = nil
			case "idle":
				status.State = "occupied"
				status.IdleCandidate, status.NodeID, status.IdleHint = "", 0, ""
			}
		}
		out[c.Index] = status
	}
	return out
}
