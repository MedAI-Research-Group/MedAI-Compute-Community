package gpuguard

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

type visits struct {
	mu      sync.Mutex
	active  int
	work    int
	pollers map[uint]int
	recent  map[uint]time.Time
	probe   string
	actor   uint
	until   time.Time
}

var activity = visits{recent: make(map[uint]time.Time), pollers: make(map[uint]int)}

func Enter(user uint, poll bool) func() {
	activity.mu.Lock()
	activity.active++
	if !poll {
		activity.work++
	} else {
		activity.pollers[user]++
	}
	activity.mu.Unlock()
	return func() {
		activity.mu.Lock()
		defer activity.mu.Unlock()
		activity.active--
		if !poll {
			activity.work--
		} else {
			activity.pollers[user]--
			if activity.pollers[user] == 0 {
				delete(activity.pollers, user)
			}
		}
		activity.recent[user] = time.Now()
	}
}

// Automatic maintenance still counts every visit. A manual check can ignore
// only the confirming administrator's recent activity and dashboard polling.
// The POST stays open throughout both probes and is the one allowed worker.
func (v *visits) idle(probe string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	manual := probe != "idle"
	if manual {
		if probe == "" || probe != v.probe || v.actor == 0 || !now.Before(v.until) || v.work != 1 || v.active != 1+v.pollers[v.actor] {
			return false
		}
	} else if v.active != 0 {
		return false
	}
	for user, last := range v.recent {
		if now.Sub(last) > 45*time.Second {
			delete(v.recent, user)
			continue
		}
		if !manual || user != v.actor {
			return false
		}
	}
	return true
}

func RestartNow(ctx context.Context, actor uint, confirmation string) error {
	if actor == 0 || confirmation != "确认重启" {
		return errors.New("请输入“确认重启”")
	}
	guard := Read(true)
	if guard == nil || (guard.State != "healthy" && guard.State != "mismatch") {
		return errors.New("当前自检状态不允许重启，请刷新后核对")
	}
	if len(guard.Active) > 0 {
		return errors.New("仍有活动容器，请先确认任务已保存并停止实例，再重新操作")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errors.New("无法创建重启请求")
	}
	probe := "now:" + hex.EncodeToString(nonce[:])
	activity.mu.Lock()
	if activity.probe != "" {
		activity.mu.Unlock()
		return errors.New("已有重启请求正在核查")
	}
	activity.probe, activity.actor, activity.until = probe, actor, time.Now().Add(25*time.Second)
	activity.mu.Unlock()
	defer func() {
		activity.mu.Lock()
		activity.probe, activity.actor = "", 0
		activity.mu.Unlock()
	}()
	if !activity.idle(probe, time.Now()) {
		return errors.New("仍有其他操作或用户访问，请等待 45 秒后再试")
	}
	if err := send(probe); err != nil {
		return err
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(28 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return errors.New("未收到重启结果，请先核对故障记录，勿重复提交")
		case <-ticker.C:
			data, err := os.ReadFile(directory + "result.json")
			var result struct {
				Probe    string
				Accepted bool
				Reason   string
			}
			if err != nil || json.Unmarshal(data, &result) != nil || result.Probe != probe {
				continue
			}
			if result.Accepted {
				return nil
			}
			return errors.New("未重启：" + result.Reason)
		}
	}
}
