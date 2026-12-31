package gpuguard

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"time"
)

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
		return errors.New("本次重启已取消。仍有平台访问或并行操作，新访问会重新计时")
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
