package gpuguard

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const quietTime = 45 * time.Second

type visit struct {
	user          uint
	name, label   string
	at            time.Time
	poll, control bool
}

type visits struct {
	mu     sync.Mutex
	active map[*visit]bool
	recent map[uint]visit
	probe  string
	actor  uint
	until  time.Time
}

func newVisits() *visits {
	return &visits{active: make(map[*visit]bool), recent: make(map[uint]visit)}
}

var activity = newVisits()

// Only keep coarse categories. Paths, parameters and request bodies can contain private data.
func category(method, route string) string {
	switch route {
	case "/system/hostMetrics", "/hostSystem/memberContainers":
		return "仪表盘刷新"
	case "/instance/idle":
		if method == "GET" {
			return "闲置状态刷新"
		}
	case "/instance/terminal":
		return "网页终端"
	case "/instance/getInstanceList":
		return "实例列表刷新"
	case "/instance/gpuQueue":
		if method == "GET" {
			return "GPU 排队状态刷新"
		}
	case "/hostSystem/gpuMaintenance":
		return "维护操作"
	}
	switch {
	case strings.HasPrefix(route, "/instance/transfer"):
		return "文件传输"
	case strings.HasPrefix(route, "/instance/training"):
		return "训练管理"
	case strings.HasPrefix(route, "/datasets/"):
		return "数据集访问"
	case strings.HasPrefix(route, "/models/"):
		return "模型库访问"
	case method == "GET":
		return "读取平台数据"
	default:
		return "平台操作"
	}
}

func Enter(user uint, name, method, route string) func() {
	return activity.enter(user, name, method, route)
}

func (v *visits) enter(user uint, name, method, route string) func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if strings.TrimSpace(name) == "" {
		name = "未设置姓名"
	}
	req := &visit{user: user, name: name, label: category(method, route), at: time.Now(),
		poll:    method == "GET" && (route == "/system/hostMetrics" || route == "/hostSystem/memberContainers"),
		control: method == "POST" && route == "/hostSystem/gpuMaintenance"}
	v.active[req] = true
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		delete(v.active, req)
		req.at = time.Now()
		v.recent[user] = *req
	}
}

type Visitor struct {
	UserID    uint   `json:"userId"`
	Name      string `json:"name"`
	Action    string `json:"action"`
	Self      bool   `json:"self"`
	Active    bool   `json:"active"`
	Remaining int    `json:"remaining"`
	Reminded  bool   `json:"reminded"`
}

// The admission decision and the administrator's explanation use the same snapshot.
// Exempt at most one maintenance POST, and only for a manual check.
func (v *visits) blockers(actor uint, now time.Time) ([]Visitor, bool) {
	seen := make(map[uint]visit)
	control := false
	for req := range v.active {
		if actor != 0 && req.user == actor {
			if req.poll {
				continue
			}
			if req.control && !control {
				control = true
				continue
			}
		}
		prev, ok := seen[req.user]
		if !ok || req.at.Before(prev.at) {
			seen[req.user] = *req
		}
	}
	var out []Visitor
	for id, req := range seen {
		out = append(out, Visitor{UserID: id, Name: req.name, Action: req.label, Self: id == actor, Active: true})
	}
	for id, req := range v.recent {
		age := now.Sub(req.at)
		if age >= quietTime {
			delete(v.recent, id)
			continue
		}
		if _, ok := seen[id]; ok || actor != 0 && actor == id {
			continue
		}
		out = append(out, Visitor{UserID: id, Name: req.name, Action: req.label, Remaining: max(1, int(math.Ceil((quietTime - age).Seconds())))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out, control
}

func Visitors(actor uint) []Visitor {
	activity.mu.Lock()
	rows, _ := activity.blockers(actor, time.Now())
	activity.mu.Unlock()
	for i := range rows {
		rows[i].Reminded = Reminder(rows[i].UserID) != ""
	}
	return rows
}

func (v *visits) idle(probe string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	var actor uint
	if probe != "idle" {
		if probe == "" || probe != v.probe || v.actor == 0 || !now.Before(v.until) {
			return false
		}
		actor = v.actor
	}
	rows, control := v.blockers(actor, now)
	return len(rows) == 0 && (actor == 0 || control)
}
