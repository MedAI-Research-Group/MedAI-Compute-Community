package instance

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Only names and counts are returned to the user. The one-minute hold uses
// process identities to invalidate consent if the observed workload changes.
type SwitchProcess struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type switchProcessID struct{ pid, parent, name string }
type switchProcesses struct {
	idle     int
	blockers []switchProcessID
}

func idleSwitchShell(stat, name, args string) bool {
	// Require a sleeping foreground session leader. A shell script, a shell
	// running -c, or a noninteractive/background process remains protected.
	if !strings.HasPrefix(stat, "S") || !strings.Contains(stat, "s") || !strings.Contains(stat, "+") ||
		(name != "bash" && name != "sh" && name != "zsh") {
		return false
	}
	parts := strings.Fields(args)
	if len(parts) == 0 || !slices.Contains([]string{name, "-" + name, "/bin/" + name, "/usr/bin/" + name}, parts[0]) {
		return false
	}
	for _, flag := range parts[1:] {
		switch flag {
		case "-i", "-l", "-il", "-li", "--login":
		default:
			return false
		}
	}
	return true
}

func (p *switchProcesses) inspect(top, detail [][]string, pid, cmd string, init bool, helpers, labs map[string]bool) bool {
	if len(top) != len(detail) || len(top) == 0 {
		return false
	}
	seen := make(map[string]switchProcessID, len(top))
	parents := map[string]bool{}
	for _, r := range top {
		if len(r) != 3 || r[2] == "" {
			return false
		}
		if n, err := strconv.Atoi(r[0]); err != nil || n <= 0 {
			return false
		}
		seen[r[0]] = switchProcessID{r[0], r[1], r[2]}
		parents[r[1]] = true
	}
	var base, remaining [][]string
	for _, r := range detail {
		if len(r) != 5 || r[2] == "" {
			return false
		}
		id := switchProcessID{r[0], r[1], r[3]}
		if seen[id.pid] != id {
			return false
		}
		delete(seen, id.pid)
		if id.pid == pid || init && id.parent == pid && id.name == cmd {
			base = append(base, []string{id.pid, id.parent, id.name})
		} else if !parents[id.pid] && idleSwitchShell(r[2], id.name, r[4]) {
			p.idle++
			continue
		} else {
			p.blockers = append(p.blockers, id)
		}
		remaining = append(remaining, []string{id.pid, id.parent, id.name, r[4]})
	}
	if len(seen) != 0 || !onlyKeepalive(base, pid, cmd, init) {
		return false
	}
	if residentTools(remaining, pid, cmd, init, helpers, labs) {
		p.blockers = nil
	}
	slices.SortFunc(p.blockers, func(a, b switchProcessID) int { return cmp.Compare(a.pid, b.pid) })
	return true
}

func (p switchProcesses) summary() []SwitchProcess {
	var result []SwitchProcess
	indices := map[string]int{}
	for _, proc := range p.blockers {
		name := proc.name
		if strings.ContainsAny(name, "/\\\n\r\t") || len(name) > 64 {
			name = "其他进程"
		}
		if i, ok := indices[name]; ok {
			result[i].Count++
		} else {
			indices[name] = len(result)
			result = append(result, SwitchProcess{Name: name, Count: 1})
		}
	}
	return result
}
