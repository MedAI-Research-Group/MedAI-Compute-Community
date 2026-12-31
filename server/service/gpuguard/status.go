// Package gpuguard connects the local scheduler to the optional host watchdog.
// The host publishes facts. The web process can only request fixed actions.
package gpuguard

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

const (
	marker    = "/etc/medai-tianqi/gpu-guardian.enabled"
	directory = "/run/medai-gpu-guardian/"
)

type Event struct {
	At      int64  `json:"at"`
	Message string `json:"message"`
}

type Container struct {
	ID     string `json:"id"`
	Engine string `json:"engine"`
	Status string `json:"status"`
}

type Status struct {
	At         int64       `json:"at"`
	State      string      `json:"state"`
	Reason     string      `json:"reason"`
	Count      int         `json:"count"`
	Expected   int         `json:"expected"`
	Driver     string      `json:"driver,omitempty"`
	Library    string      `json:"library,omitempty"`
	Blocker    string      `json:"blocker,omitempty"`
	Scheduled  bool        `json:"scheduled"`
	RebootOnly bool        `json:"rebootOnly"`
	Paused     bool        `json:"paused"`
	Hour       int         `json:"hour"`
	Idle       int         `json:"idle"`
	History    []Event     `json:"history,omitempty"`
	Active     []Container `json:"-"`
}

func enabled() bool {
	_, err := os.Stat(marker)
	return !os.IsNotExist(err)
}

func decode(data []byte, now time.Time, admin bool) *Status {
	var raw struct {
		Status
		Containers []Container `json:"activeContainers"`
	}
	s := &raw.Status
	if json.Unmarshal(data, &raw) != nil || s.At > now.Unix() || now.Unix()-s.At > 90 || s.State == "" ||
		(s.State == "healthy" && (s.Expected <= 0 || s.Count != s.Expected || s.Driver == "" || s.Driver != s.Library)) {
		return &Status{State: "offline", Reason: "GPU 自检服务失联，已暂停新分配"}
	}
	if !admin {
		s.Driver, s.Library, s.Blocker, s.History = "", "", "", nil
	} else {
		s.Active = raw.Containers
	}
	return s
}

func Read(admin bool) *Status {
	if !enabled() {
		return nil
	}
	data, _ := os.ReadFile(directory + "status.json")
	return decode(data, time.Now(), admin)
}

func Request(action string) error {
	switch action {
	case "check", "schedule2", "schedule3", "schedule4", "update2", "update3", "update4", "pause":
	default:
		return errors.New("无效的维护选项")
	}
	if !enabled() {
		return errors.New("未启用 GPU 自检")
	}
	conn, err := net.DialTimeout("unixgram", directory+"request.sock", time.Second)
	if err == nil {
		defer conn.Close()
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, err = conn.Write([]byte(action))
	}
	if err != nil {
		return errors.New("无法联系 GPU 自检服务")
	}
	return nil
}

// Count authenticated requests, including long-running streams. The guardian
// polls /health privately. Each busy sample restarts the host's idle timer.
var active atomic.Int64
var last atomic.Int64

func Enter() func() {
	active.Add(1)
	return func() {
		last.Store(time.Now().Unix())
		active.Add(-1)
	}
}

func Idle(db *gorm.DB) bool {
	if !enabled() || db == nil || active.Load() != 0 || time.Now().Unix()-last.Load() <= 45 {
		return false
	}
	var busy int
	err := db.Raw(`SELECT CASE WHEN
 EXISTS (SELECT 1 FROM instance WHERE deleted_at IS NULL AND COALESCE(container_status,'') NOT IN ('stopped','exited','created','failed')) OR
 EXISTS (SELECT 1 FROM training_runs WHERE finished_at IS NULL) OR
 EXISTS (SELECT 1 FROM gpu_requests WHERE finished_at IS NULL) OR
 EXISTS (SELECT 1 FROM work_directory_copies WHERE finished_at IS NULL AND deleted_at IS NULL) OR
 EXISTS (SELECT 1 FROM transfer_jobs WHERE COALESCE(state,'') NOT IN ('done','failed','canceled','cancelled') OR publishing OR cleanup) OR
 EXISTS (SELECT 1 FROM switch_handoffs) OR EXISTS (SELECT 1 FROM host_gpu_holds) OR
 EXISTS (SELECT 1 FROM gpu_recalls WHERE finished_at IS NULL)
 THEN 1 ELSE 0 END`).Row().Scan(&busy)
	return err == nil && busy == 0 && active.Load() == 0 && time.Now().Unix()-last.Load() > 45
}
