package instance

import (
	"path"
	"slices"
	"strings"
)

func residentTools(rows [][]string, pid, cmd string, init bool, helpers, labs map[string]bool) bool {
	if len(labs) == 0 {
		return residentEditor(rows, pid, cmd, init, helpers)
	}
	var remaining, keep [][]string
	found := false
	for _, row := range rows {
		if len(row) != 4 {
			return false
		}
		if row[2] == "python3" {
			if labs[row[0]] && strings.HasPrefix(row[3], "python3 -P -c ") {
				found = true
				continue
			}
			if helpers[row[0]] && strings.HasPrefix(row[3], "python3 -I -c ") {
				continue
			}
		}
		remaining = append(remaining, row)
		keep = append(keep, row[:3])
	}
	return found && (onlyKeepalive(keep, pid, cmd, init) || residentEditor(remaining, pid, cmd, init, helpers))
}

// Docker top with args is consulted only in memory. A terminal, a user script,
// an unfamiliar helper or an incomplete process list vetoes the exception.
func residentEditor(rows [][]string, pid, cmd string, init bool, helpers map[string]bool) bool {
	var keep [][]string
	server := false
	for _, row := range rows {
		if len(row) != 4 {
			return false
		}
		if row[0] == pid || init && row[1] == pid && row[2] == cmd {
			keep = append(keep, row[:3])
			continue
		}
		if relay, ok := helpers[row[0]]; ok {
			if relay && row[2] == "python3" && strings.HasPrefix(row[3], "python3 -I -c ") {
				continue
			}
			if !relay && (row[2] == "sh" || row[2] == "bash") && path.Base(row[3]) == row[2] && slices.ContainsFunc(rows, func(child []string) bool {
				return len(child) == 4 && child[1] == row[0] && strings.Contains(child[3], "/.vscode-server/code-") && strings.Contains(child[3], "command-shell")
			}) {
				continue
			}
		}
		args := strings.Fields(row[3])
		if len(args) < 2 || !path.IsAbs(args[0]) || path.Clean(args[0]) != args[0] || !strings.Contains(args[0], "/.vscode-server/") {
			return false
		}
		if strings.HasPrefix(path.Base(args[0]), "code-") && slices.Contains(args, "command-shell") {
			continue
		}
		if row[2] != "node" || path.Base(args[0]) != "node" {
			return false
		}
		i := 1
		for i < len(args) && (args[i] == "--dns-result-order=ipv4first" || args[i] == "--use-env-proxy" || args[i] == "--disable-webassembly-trap-handler" || args[i] == "--experimental-network-inspection") {
			i++
		}
		if i >= len(args) {
			return false
		}
		switch strings.TrimSuffix(args[i], ".js") {
		case path.Join(path.Dir(args[0]), "out/server-main"):
			server = true
		case path.Join(path.Dir(args[0]), "out/bootstrap-fork"):
			if !slices.Contains(args, "--type=fileWatcher") && !slices.Contains(args, "--type=ptyHost") && !slices.Contains(args, "--type=extensionHost") {
				return false
			}
		default:
			return false
		}
	}
	return server && onlyKeepalive(keep, pid, cmd, init)
}

func onlyKeepalive(rows [][]string, pid, cmd string, init bool) bool {
	if !init {
		return len(rows) == 1 && len(rows[0]) == 3 && rows[0][0] == pid && rows[0][2] == cmd
	}
	// --init wraps the main process. Require the actual init PID and exactly
	// one matching direct child. Never discard extra processes by name.
	if len(rows) != 2 || len(rows[0]) != 3 || len(rows[1]) != 3 {
		return false
	}
	parent, child := rows[0], rows[1]
	if child[0] == pid {
		parent, child = child, parent
	}
	return parent[0] == pid && parent[2] == "docker-init" && child[0] != pid && child[1] == pid && child[2] == cmd
}
