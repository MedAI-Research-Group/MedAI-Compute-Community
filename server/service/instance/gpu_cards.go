package instance

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type GPUCard struct {
	RequestsPaused      bool `json:"requestsPaused,omitempty"`
	hostPhase           string
	hostAccount         string
	HostReason          string    `json:"hostReason,omitempty"`
	HostUntil           time.Time `json:"hostUntil,omitzero"`
	NextCheckAt         time.Time `json:"nextCheckAt,omitzero"`
	ConsecutiveFailures int       `json:"consecutiveFailures"`
	CanRelease          bool      `json:"canRelease"`
	Isolated            bool      `json:"isolated"`
	IsolationReason     string    `json:"isolationReason,omitempty"`
	ProbeFailure        string    `json:"probeFailure,omitempty"`
	Probe               string    `json:"probe,omitempty"`

	Verification string        `json:"verification"`
	Proof        *GPUCardProof `json:"proof,omitempty"`
	Utilization  int           `json:"utilization"`
	container    string
	instanceID   uint
	Index        int    `json:"index"`
	UUID         string `json:"uuid"`
	Name         string `json:"name"`
	Health       string `json:"health"`
	Engine       bool   `json:"engine"`
	State        string `json:"state"`
	Reason       string `json:"reason"`
	UsedMiB      int    `json:"usedMiB"`
	TotalMiB     int    `json:"totalMiB"`

	probeAttempt    string
	probeStarted    time.Time
	verifiedAttempt string
}

func (c GPUCard) matchesVerifiedAttempt() bool {
	return c.Proof != nil && c.Proof.Attempt == c.verifiedAttempt && c.verifiedAttempt == c.probeAttempt &&
		(c.Proof.Policy != "single-v2" || c.verifiedAttempt != "")
}

// The verifier can write a failure before closing the socket. Never report a
// previous attempt's result as the reason for a missing reply.
func (c *GPUCard) probeFailureReason(attempt string) string {
	if c != nil && c.Proof != nil && attempt != "" && c.Proof.Attempt == attempt &&
		c.Proof.Result == "failed" && strings.EqualFold(c.Proof.UUID, c.UUID) {
		if reason := strings.TrimSpace(c.Proof.Reason); reason != "" {
			return reason
		}
	}
	return "探针超时、未通过或未返回有效结果"
}

var gpuUUID = regexp.MustCompile("^GPU-[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$")
var invalidGPU = errors.New("设备身份或采样格式异常")

func parseGPUCards(sample string) ([]GPUCard, error) {
	reader := csv.NewReader(strings.NewReader(sample))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = 8
	rows, err := reader.ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, invalidGPU
	}
	var cards []GPUCard
	seen := map[string]bool{}
	for _, row := range rows {
		index, e := strconv.Atoi(row[0])
		if e != nil || index < 0 || index >= len(rows) || !gpuUUID.MatchString(row[1]) || seen[strings.ToLower(row[1])] || seen[strconv.Itoa(index)] || row[2] == "" {
			return nil, invalidGPU
		}
		seen[strings.ToLower(row[1])], seen[strconv.Itoa(index)] = true, true
		card := GPUCard{Index: index, UUID: row[1], Name: row[2], Health: "正常", State: "available", Reason: "设备空闲"}
		used, a := strconv.Atoi(row[3])
		total, b := strconv.Atoi(row[4])
		util, c := strconv.Atoi(row[5])
		temp, d := strconv.ParseFloat(row[6], 64)
		ecc, f := strconv.Atoi(row[7])
		card.UsedMiB, card.TotalMiB, card.Utilization = used, total, util
		switch {
		case a != nil || b != nil || c != nil || d != nil || f != nil || used < 0 || total <= 0 || used > total || util < 0 || util > 100 || math.IsNaN(temp) || math.IsInf(temp, 0) || temp < 0 || ecc < 0:
			card.Health, card.State, card.Reason = "未知", "unknown", "健康指标不完整"
		case ecc > 0 || temp >= 85:
			card.Health, card.State, card.Reason = "异常", "unhealthy", "温度过高或存在不可纠正 ECC 错误"
		case used > 0 || util > 0:
			card.State, card.Reason = "external", "检测到显存或计算占用"
		}
		cards = append(cards, card)
	}
	return cards, nil
}

func gpuFile(path string, maxAge time.Duration) (string, error) {
	data, _, err := gpuFileSnapshot(path, maxAge)
	return data, err
}

// The collector replaces the inventory by rename. Take the timestamp from
// the same open file as the data, even if the next sample arrives mid-read.
func gpuFileSnapshot(path string, maxAge time.Duration) (string, time.Time, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", time.Time{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 || time.Since(info.ModTime()) < 0 || time.Since(info.ModTime()) > maxAge {
		return "", time.Time{}, invalidGPU
	}
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(data) > 65536 {
		return "", time.Time{}, invalidGPU
	}
	return string(data), info.ModTime(), nil
}

// Poll only the file metadata outside the scheduler lock. The full inventory
// check still validates the actual file and its timestamp under the lock.
func waitForGPUInventory(path string, after time.Time, timeout time.Duration) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(after) {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			return
		}
	}
}

type GPUEnvironment struct {
	NodeID     uint   `json:"nodeId"`
	EngineID   string `json:"engineId"`
	Generation string `json:"generation"`
	Driver     string `json:"driver"`
	Runtime    string `json:"runtime"`
	Image      string `json:"image"`
	Policy     string `json:"policy"`
}

type GPUProof struct {
	Cards []GPUCardProof `json:"cards"`
	GPUEnvironment
	CPUIsolated bool      `json:"cpuIsolated"`
	CheckedAt   time.Time `json:"checkedAt"`
}

var gpuDigest = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

func ReadGPUProof(data string, current GPUEnvironment, now time.Time) (GPUProof, error) {
	var p GPUProof
	if json.Unmarshal([]byte(data), &p) != nil || p.GPUEnvironment != current ||
		current.NodeID == 0 || current.EngineID == "" || current.Generation == "" ||
		current.Driver == "" || current.Runtime == "" || current.Policy == "" || !gpuDigest.MatchString(current.Image) ||
		!p.CPUIsolated || now.Before(p.CheckedAt) || !now.Before(p.CheckedAt.Add(24*time.Hour)) {
		return GPUProof{}, errors.New("节点隔离证明缺失、过期或与当前环境不符")
	}
	return p, nil
}

type GPUCardProof struct {
	Attempt string `json:"attempt,omitempty"`
	GPUEnvironment
	UUID      string    `json:"uuid"`
	Result    string    `json:"result"`
	PassedAt  time.Time `json:"passedAt,omitzero"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	Reason    string    `json:"reason,omitempty"`
}

// QualifyGPUCards joins trusted observations by identity. Index is display-only.
func QualifyGPUCards(cards []GPUCard, data string, current GPUEnvironment, now time.Time) error {
	p, err := ReadGPUProof(data, current, now)
	if err != nil {
		return err
	}
	records := map[string]*GPUCardProof{}
	for i := range p.Cards {
		record := &p.Cards[i]
		if record.GPUEnvironment != current {
			continue
		}
		if !gpuUUID.MatchString(record.UUID) || records[strings.ToLower(record.UUID)] != nil {
			return invalidGPU
		}
		records[strings.ToLower(record.UUID)] = record
	}
	for i := range cards {
		c := &cards[i]
		rec := records[strings.ToLower(c.UUID)]
		c.Proof = rec
		c.Verification = "unverified"
		reason := "缺少有效逐卡验证"
		if rec != nil {
			switch rec.Result {
			case "checking", "failed", "isolated":
				c.Verification = rec.Result
				reason = map[string]string{"failed": "复验失败", "checking": "复验中", "isolated": "手动隔离"}[rec.Result]
			case "passed":
				if !rec.PassedAt.IsZero() && !rec.PassedAt.After(now) && rec.ExpiresAt.After(rec.PassedAt) && !rec.ExpiresAt.After(rec.PassedAt.Add(24*time.Hour)) {
					if now.Before(rec.ExpiresAt) {
						c.Verification = "passed"
					} else {
						c.Verification, reason = "expired", "逐卡验证已过期"
					}
				}
			}
		}
		c.Engine = c.Verification == "passed"
		if !c.Engine && c.State == "available" {
			c.State, c.Reason = c.Verification, reason
		}
	}
	return nil
}

// ApplyGPUControl keeps administrative holds independent of proof and occupancy.
func ApplyGPUControl(c *GPUCard, isolated bool, probe, reason string) {
	c.Isolated, c.IsolationReason, c.Probe = isolated, reason, probe
	if !isolated && probe == "" {
		return
	}
	c.Engine = false
	switch c.State {
	case "available", "expired", "failed", "unverified", "isolated", "checking":
		if isolated {
			c.State, c.Reason = "isolated", "手动隔离"
		} else {
			c.State, c.Reason = probe, map[string]string{"checking": "复验中", "failed": "复验失败"}[probe]
		}
	}
}
