package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Request struct {
	Node           string `json:"node"`
	Target         string `json:"target_version"`
	ExpectedSHA256 string `json:"expected_sha256"`
}
type Snapshot struct {
	ID      string    `json:"job_id"`
	Target  string    `json:"target_version"`
	Stage   string    `json:"stage"`
	Node    string    `json:"node"`
	Attempt int       `json:"attempt"`
	Bytes   int64     `json:"downloaded_bytes"`
	Total   int64     `json:"total_bytes"`
	Speed   int64     `json:"speed_bps"`
	ETA     *int64    `json:"eta_seconds"`
	Idle    int64     `json:"idle_seconds"`
	Updated time.Time `json:"updated_at"`
	Reason  string    `json:"reason_code"`
	Logs    []string  `json:"logs"`
}
type sample struct {
	at time.Time
	n  int64
}
type job struct {
	mu           sync.Mutex
	req          Request
	s            Snapshot
	window       []sample
	last, logged time.Time
	tenth        int64
	stalled      bool
	done         chan struct{}
}

var tasks struct {
	sync.Mutex
	current *job
	loaded  bool
}

func marker() string {
	dir := os.Getenv("MOONCAST_DATA")
	if dir == "" {
		dir = "./data"
	}
	return filepath.Join(dir, "update-state.json")
}
func (j *job) record() error {
	s := j.snapshot()
	b, e := json.Marshal(Snapshot{ID: s.ID, Target: s.Target, Stage: s.Stage, Reason: s.Reason})
	if e != nil {
		return e
	}
	p := marker()
	f, e := os.CreateTemp(filepath.Dir(p), ".update-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), p)
}
func loadLocked() {
	if tasks.loaded {
		return
	}
	tasks.loaded = true
	var s Snapshot
	b, e := os.ReadFile(marker())
	if e != nil || json.Unmarshal(b, &s) != nil || s.ID == "" {
		return
	}
	if s.Stage != "failed" && s.Target == Version {
		s.Stage = "success"
		s.Logs = []string{"目标版本已启动"}
	} else {
		s.Stage = "failed"
		if s.Reason == "" {
			s.Reason = "restart_unconfirmed"
		}
		s.Logs = []string{"升级未完成，请重新检查版本"}
	}
	tasks.current = &job{s: s}
}
func (j *job) log(msg string) {
	j.s.Updated = time.Now()
	j.s.Logs = append(j.s.Logs, msg)
	if len(j.s.Logs) > 100 {
		j.s.Logs = j.s.Logs[1:]
	}
}
func (j *job) stage(stage, msg, reason string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.s.Stage = stage
	j.s.Reason = reason
	j.log(msg)
}
func (j *job) snapshot() Snapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := j.s
	s.Logs = append([]string{}, s.Logs...)
	if s.Stage == "download" || s.Stage == "connecting" {
		s.Idle = int64(time.Since(j.last).Seconds())
		if s.Idle >= 5 {
			s.Speed = 0
			if !j.stalled {
				j.log("下载暂停，等待节点响应")
				j.stalled = true
			}
		}
		if s.Speed > 0 {
			v := (s.Total - s.Bytes + s.Speed - 1) / s.Speed
			s.ETA = &v
		}
	} else {
		s.Speed = 0
	}
	return s
}
func Current() Snapshot {
	tasks.Lock()
	defer tasks.Unlock()
	loadLocked()
	if tasks.current == nil {
		return Snapshot{}
	}
	return tasks.current.snapshot()
}
func (j *job) begin(c *CheckResult) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.s.Node = c.SelectedNode
	j.s.Attempt++
	j.s.Total = c.AssetSize
	j.s.Bytes = 0
	j.s.Speed = 0
	j.s.Stage = "connecting"
	j.last = time.Now()
	j.logged = j.last
	j.tenth = 0
	j.stalled = false
	j.window = []sample{{j.last, 0}}
	j.log("连接 " + c.SelectedNode + " · " + c.AssetName)
}
func (j *job) Write(b []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	if j.stalled {
		j.log("下载已恢复")
		j.stalled = false
	}
	j.last = now
	j.s.Stage = "download"
	j.s.Updated = now
	j.s.Bytes += int64(len(b))
	w := j.window
	for len(w) > 1 && now.Sub(w[1].at) >= 3*time.Second {
		w = w[1:]
	}
	if now.Sub(w[len(w)-1].at) >= time.Second {
		w = append(w, sample{now, j.s.Bytes})
	}
	j.window = w
	if dt := now.Sub(w[0].at).Seconds(); dt > 0 {
		j.s.Speed = int64(float64(j.s.Bytes-w[0].n) / dt)
	}
	if t := j.s.Bytes * 10 / j.s.Total; t > j.tenth && (now.Sub(j.logged) >= time.Second || t == 10) {
		j.log(fmt.Sprintf("已接收 %d%% · %.2f MB/s", t*10, float64(j.s.Speed)/1048576))
		j.logged = now
		j.tenth = t
	}
	return len(b), nil
}
func Start(r Request) (Snapshot, <-chan struct{}, error) {
	r.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(r.ExpectedSHA256))
	if !validVersion.MatchString(r.Target) || !validSHA.MatchString(r.ExpectedSHA256) {
		return Snapshot{}, nil, fmt.Errorf("缺少有效的版本或 SHA-256 校验值，请重新检查更新")
	}
	tasks.Lock()
	defer tasks.Unlock()
	loadLocked()
	if cur := tasks.current; cur != nil {
		s := cur.snapshot()
		if s.Stage != "failed" && s.Stage != "success" {
			if cur.req.Target == r.Target && cur.req.ExpectedSHA256 == r.ExpectedSHA256 {
				return s, cur.done, nil
			}
			return Snapshot{}, nil, fmt.Errorf("已有其他安装任务")
		}
	}
	j := &job{req: r, done: make(chan struct{}), s: Snapshot{ID: fmt.Sprint(time.Now().UnixNano()), Target: r.Target, Node: r.Node}}
	j.stage("checking", "正在核对版本与 SHA-256 校验信息", "")
	tasks.current = j
	go func() {
		defer close(j.done)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if e := j.run(ctx); e != nil {
			j.stage("failed", e.Error(), "update_failed")
			_ = j.record()
		}
	}()
	return j.snapshot(), j.done, nil
}
