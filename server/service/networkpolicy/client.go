package networkpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"time"
)

func Query(ctx context.Context, method string, c Change) (Status, error) {
	var s Status
	socket := os.Getenv("MEDAI_NETWORK_SOCKET")
	if socket == "" {
		return s, errors.New("网络隔离服务未配置")
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	payload, _ := json.Marshal(c)
	req, err := http.NewRequestWithContext(ctx, method, "http://guard/", bytes.NewReader(payload))
	if err != nil {
		return s, err
	}
	resp, err := (&http.Client{Transport: tr, Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return s, errors.New("网络隔离服务不可用")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&s) != nil {
		return Status{}, errors.New("策略请求失败，请核对目标、端口和隔离服务")
	}
	return s, nil
}
