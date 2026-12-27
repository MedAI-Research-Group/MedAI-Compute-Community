package jumpbox

import (
	"net"
	"sync"
	"time"
)

var passwordLimits passwordWindow

// Count outstanding attempts as failures until bcrypt succeeds, including
// attempts across separate connections. Bound both maps for untrusted IDs.
type passwordWindow struct {
	mu      sync.Mutex
	until   time.Time
	hosts   map[string]int
	targets map[uint]int
}

func (w *passwordWindow) reserve(addr net.Addr, target uint, now time.Time) (func(), bool) {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return nil, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !now.Before(w.until) {
		w.until = now.Add(time.Minute)
		w.hosts = make(map[string]int)
		w.targets = make(map[uint]int)
	}
	if w.hosts[host] >= 40 || w.targets[target] >= 10 ||
		(len(w.hosts) >= 8192 && w.hosts[host] == 0) || (len(w.targets) >= 8192 && w.targets[target] == 0) {
		return nil, false
	}
	w.hosts[host]++
	w.targets[target]++
	until := w.until
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if until == w.until {
			w.hosts[host]--
			w.targets[target]--
			if w.hosts[host] == 0 {
				delete(w.hosts, host)
			}
			if w.targets[target] == 0 {
				delete(w.targets, target)
			}
		}
	}, true
}
