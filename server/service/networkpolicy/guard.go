// Package networkpolicy isolates the privileged nftables writer from the web service.
package networkpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const Network = "medai-isolated"
const Bridge = "br-medai17"
const Subnet = "172.30.17.0/24"

type Target struct {
	IP   string `json:"ip"`
	Port uint16 `json:"port"`
}
type Change struct {
	Actor  uint   `json:"actor"`
	Target Target `json:"target"`
}
type Event struct {
	Change
	At      time.Time `json:"at"`
	Action  string    `json:"action"`
	Success bool      `json:"success"`
}
type Policy struct {
	Exceptions []Target `json:"exceptions"`
	Audit      []Event  `json:"audit"`
}
type Status struct {
	Policy
	PublicWeb bool   `json:"publicWeb,omitempty"`
	Ready     bool   `json:"ready"`
	Reason    string `json:"reason"`
	DNS       string `json:"dns"`
	Mirror    string `json:"mirror"`
}
type Guard struct {
	mu                     sync.Mutex
	file, nft, dns, mirror string
	policy                 Policy
	snapshot               []byte
	publicWeb              bool
}

func validIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast() && ip.As4()[0] != 0 && ip.As4()[0] < 224 && !netip.MustParsePrefix(Subnet).Contains(ip)
}
func (t Target) valid() bool {
	return validIP(t.IP) && t.Port != 0 && t.Port != 2375 && t.Port != 2376 && t.Port != 22
}

func Open(dir, nft, dns, mirror string) (*Guard, error) {
	return OpenWithWeb(dir, nft, dns, mirror, false)
}

// OpenWithWeb enables only the dedicated, separately filtered IPv4 uplink.
func OpenWithWeb(dir, nft, dns, mirror string, publicWeb bool) (*Guard, error) {
	if !validIP(dns) || !validIP(mirror) {
		return nil, errors.New("invalid DNS or dependency mirror")
	}
	g := &Guard{file: filepath.Join(dir, "policy.json"), nft: nft, dns: dns, mirror: mirror, publicWeb: publicWeb}
	data, err := os.ReadFile(g.file)
	if err == nil {
		if err = json.Unmarshal(data, &g.policy); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err = g.apply(g.policy.Exceptions); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *Guard) run(input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.nft, args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Output()
}
func (g *Guard) inspect() ([]byte, error) {
	var result []byte
	for _, family := range []string{"inet", "bridge"} {
		data, err := g.run("", "-s", "list", "table", family, "medai17")
		if err != nil || len(data) == 0 {
			return nil, errors.New("missing isolation table")
		}
		result = append(result, data...)
	}
	return result, nil
}

// Replace only our two tables in a single netlink transaction. No established
// outbound shortcut: revocation must also block existing connections.
func (g *Guard) apply(exceptions []Target) error {
	var b strings.Builder
	for _, family := range []string{"inet", "bridge"} {
		fmt.Fprintf(&b, "add table %[1]s medai17\ndelete table %[1]s medai17\nadd table %[1]s medai17\n", family)
	}
	fmt.Fprintf(&b, `add chain bridge medai17 peers { type filter hook forward priority -200; policy accept; }
add rule bridge medai17 peers meta ibrname "%[1]s" drop
add chain inet medai17 host { type filter hook input priority -100; policy accept; }
add rule inet medai17 host iifname "%[1]s" drop
add chain inet medai17 transit { type filter hook forward priority -100; policy accept; }
add chain inet medai17 outbound
add rule inet medai17 transit iifname "%[1]s" jump outbound
add rule inet medai17 transit oifname "%[1]s" ct state established,related accept
add rule inet medai17 transit oifname "%[1]s" drop
add rule inet medai17 outbound ct status dnat drop
add rule inet medai17 outbound oifname "%[1]s" drop
add rule inet medai17 outbound ip daddr %[2]s udp dport 53 accept
add rule inet medai17 outbound ip daddr %[2]s tcp dport 53 accept
`, Bridge, g.dns)
	if g.publicWeb {
		// Never give the engine itself, other bridges or incoming connections
		// access to the link. The host independently filters destinations.
		b.WriteString(`add chain inet medai17 engine_output { type filter hook output priority -100; policy accept; }
add rule inet medai17 engine_output oifname "m17-out" drop
add rule inet medai17 host iifname "m17-out" drop
add rule inet medai17 transit iifname "m17-out" drop
add rule inet medai17 transit oifname "m17-out" iifname != "br-medai17" drop
add rule inet medai17 outbound oifname "m17-out" ip saddr 172.30.17.0/24 tcp dport { 80, 443 } accept
`)
	} else {
		fmt.Fprintf(&b, "add rule inet medai17 outbound ip daddr %s tcp dport 443 accept\n", g.mirror)
	}
	for _, t := range exceptions {
		if !t.valid() {
			return errors.New("invalid service")
		}
		fmt.Fprintf(&b, "add rule inet medai17 outbound ip daddr %s tcp dport %d accept\n", t.IP, t.Port)
	}
	b.WriteString("add rule inet medai17 outbound drop\n")
	g.snapshot = nil
	if _, err := g.run(b.String(), "-f", "-"); err != nil {
		return err
	}
	var err error
	g.snapshot, err = g.inspect()
	return err
}

func (g *Guard) save(p Policy) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(g.file+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(g.file+".tmp", g.file)
}

func (g *Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Method != http.MethodGet {
		var c Change
		if (r.Method != http.MethodPost && r.Method != http.MethodDelete) || json.NewDecoder(r.Body).Decode(&c) != nil || c.Actor == 0 {
			w.WriteHeader(400)
			return
		}
		if _, err := netip.ParseAddr(c.Target.IP); err != nil {
			c.Target.IP = "invalid"
		}
		event := Event{Change: c, Action: r.Method, At: time.Now().UTC()}
		next := slices.Clone(g.policy.Exceptions)
		idx := slices.Index(next, c.Target)
		grant := r.Method == http.MethodPost && idx < 0 && c.Target != (Target{g.dns, 53}) && c.Target != (Target{g.mirror, 443})
		revoke := r.Method == http.MethodDelete && idx >= 0
		if c.Target.valid() && (grant || revoke) {
			if idx < 0 {
				next = append(next, c.Target)
			} else {
				next = slices.Delete(next, idx, idx+1)
			}
			event.Success = g.apply(next) == nil
			if !event.Success {
				// A failed readback after a successful transaction must not leave
				// an unaudited grant active. Reinstall the last committed policy.
				_ = g.apply(g.policy.Exceptions)
			}
		}
		updated := g.policy
		if event.Success {
			updated.Exceptions = next
		}
		updated.Audit = append(updated.Audit, event)
		if err := g.save(updated); err != nil {
			_ = g.apply(g.policy.Exceptions)
			w.WriteHeader(500)
			return
		}
		g.policy = updated
		if !event.Success {
			w.WriteHeader(409)
			return
		}
	}
	data, err := g.inspect()
	status := Status{Policy: g.policy, DNS: g.dns, Mirror: g.mirror, PublicWeb: g.publicWeb, Ready: err == nil && bytes.Equal(data, g.snapshot)}
	if !status.Ready {
		status.Reason = "网络规则缺失或与已应用策略不符"
	}
	json.NewEncoder(w).Encode(status)
}
