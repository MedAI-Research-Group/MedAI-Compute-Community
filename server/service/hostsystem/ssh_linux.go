package hostsystem

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type SSHSession struct {
	Local  string `json:"local"`
	Remote string `json:"remote"`
}

type SSHD struct {
	Running     bool         `json:"running"`
	Ports       []int        `json:"ports"`
	Sessions    []SSHSession `json:"sessions"`
	Unavailable string       `json:"unavailable,omitempty"`
}

func SSHOverview(ctx context.Context) SSHD {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ports := configuredSSHPorts()
	if listeners, err := exec.CommandContext(ctx, "systemctl", "show", "ssh.socket", "sshd.socket", "--property=Listen", "--value").Output(); err == nil {
		for _, field := range strings.Fields(string(listeners)) {
			if port := endpointPort(field); port > 0 && !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	slices.Sort(ports)
	result := SSHD{Ports: ports, Sessions: []SSHSession{}}
	output, err := exec.CommandContext(ctx, "ss", "-Hant").Output()
	if err != nil {
		result.Unavailable = "暂时无法读取宿主机 SSH 监听端口和连接"
		return result
	}
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !slices.Contains(ports, endpointPort(fields[3])) {
			continue
		}
		switch fields[0] {
		case "LISTEN":
			result.Running = true
		case "ESTAB":
			result.Sessions = append(result.Sessions, SSHSession{Local: fields[3], Remote: fields[4]})
		}
	}
	return result
}

func endpointPort(endpoint string) int {
	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return 0
	}
	value, _ := strconv.Atoi(port)
	if value < 1 || value > 65535 {
		return 0
	}
	return value
}

func configuredSSHPorts() []int {
	ports := []int{}
	readSSHConfig("/etc/ssh/sshd_config", 0, &ports)
	if len(ports) == 0 {
		return []int{22}
	}
	return ports
}

func readSSHConfig(name string, depth int, ports *[]int) {
	if depth >= 8 {
		return
	}
	file, err := os.Open(name)
	if err != nil {
		return
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		line, _, _ := strings.Cut(lines.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "match":
			return
		case "port":
			port, _ := strconv.Atoi(fields[1])
			if port >= 1 && port <= 65535 && !slices.Contains(*ports, port) {
				*ports = append(*ports, port)
			}
		case "include":
			for _, pattern := range fields[1:] {
				if !filepath.IsAbs(pattern) {
					pattern = filepath.Join("/etc/ssh", pattern)
				}
				files, _ := filepath.Glob(pattern)
				for _, included := range files {
					readSSHConfig(included, depth+1, ports)
				}
			}
		}
	}
}
