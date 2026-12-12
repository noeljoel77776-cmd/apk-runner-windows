package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Settings struct {
	RAMMB      int  `json:"ramMB"`
	Cores      int  `json:"cores"`
	StopOnExit bool `json:"stopOnExit"`
	HD         bool `json:"hd"`
}

type AppMeta struct {
	Label      string `json:"label"`
	Version    string `json:"version"`
	HasIcon    bool   `json:"hasIcon"`
	Landscape  bool   `json:"landscape"`
	MainScreen bool   `json:"mainScreen"`
	Installed  bool   `json:"installed"`
	Probed     bool   `json:"probed"`
	Shortcut   string `json:"shortcut,omitempty"`
}

type Task struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Step    string `json:"step"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	State   string `json:"state"` // queued, running, done, failed
	Err     string `json:"error,omitempty"`
	Result  string `json:"result,omitempty"`
	Silent  bool   `json:"silent,omitempty"`
	fn      func(t *Task) error
	updated time.Time
}

type App struct {
	p        Paths
	token    string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	settings Settings
	meta     map[string]*AppMeta
	tasks    []*Task
	nextID   int
	queue    chan *Task
	lastPing time.Time
	lastUI   time.Time
	uiConns  int
	uiURL    string
	windows  map[string]*window
	emu      *emuProc
	android  string // stopped, starting, running, stopping
	androidM string
	accel    *accelResult
	probing  bool
	quit     chan struct{}
}

func newApp(p Paths) *App {
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{p: p, ctx: ctx, cancel: cancel, meta: map[string]*AppMeta{},
		queue: make(chan *Task, 64), windows: map[string]*window{}, lastPing: time.Now(),
		android: "stopped", quit: make(chan struct{})}
	a.settings = Settings{RAMMB: 3072, Cores: 4, StopOnExit: true}
	readJSON(filepath.Join(p.Home, "settings.json"), &a.settings)
	readJSON(filepath.Join(p.Home, "apps.json"), &a.meta)
	go a.worker()
	return a
}

func readJSON(path string, v any) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, v)
	}
}

func writeJSON(path string, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	tmp := path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, path)
	}
}

// saveMeta must be called with a.mu held.
func (a *App) saveMeta()     { writeJSON(filepath.Join(a.p.Home, "apps.json"), a.meta) }
func (a *App) saveSettings() { writeJSON(filepath.Join(a.p.Home, "settings.json"), a.settings) }

func (a *App) enqueue(title string, silent bool, fn func(t *Task) error) *Task {
	a.mu.Lock()
	a.nextID++
	t := &Task{ID: a.nextID, Title: title, State: "queued", Silent: silent, fn: fn, updated: time.Now()}
	a.tasks = append(a.tasks, t)
	if len(a.tasks) > 30 {
		a.tasks = a.tasks[len(a.tasks)-30:]
	}
	a.mu.Unlock()
	a.queue <- t
	return t
}

func (a *App) worker() {
	for t := range a.queue {
		a.setTask(t, func() { t.State = "running" })
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					logger.Printf("task %q panic: %v", t.Title, r)
					err = errString("internal error, see the log")
				}
			}()
			return t.fn(t)
		}()
		a.setTask(t, func() {
			if err != nil {
				t.State, t.Err = "failed", err.Error()
				logger.Printf("task %q failed: %v", t.Title, err)
			} else {
				t.State = "done"
			}
		})
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func (a *App) setTask(t *Task, f func()) {
	a.mu.Lock()
	f()
	t.updated = time.Now()
	a.mu.Unlock()
}

func (a *App) step(t *Task, msg string) {
	a.setTask(t, func() { t.Step, t.Done, t.Total = msg, 0, 0 })
}

func (a *App) progress(t *Task) func(done, total int64) {
	var lastPush time.Time
	return func(done, total int64) {
		if time.Since(lastPush) < 200*time.Millisecond && done != total {
			return
		}
		lastPush = time.Now()
		a.setTask(t, func() { t.Done, t.Total = done, total })
	}
}

func (a *App) busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tasks {
		if t.State == "queued" || t.State == "running" {
			return true
		}
	}
	return false
}

func (a *App) setAndroid(state, msg string) {
	a.mu.Lock()
	a.android, a.androidM = state, msg
	a.mu.Unlock()
}

// idleWatch quits once the window and every app window are closed.
func (a *App) idleWatch() {
	for {
		time.Sleep(5 * time.Second)
		a.mu.Lock()
		// The main window holds an event stream open (it survives minimizing,
		// when browsers throttle timers); closing it drops the stream.
		idle := a.uiConns == 0 && time.Since(a.lastPing) > 25*time.Second && len(a.windows) == 0
		stop := a.settings.StopOnExit
		a.mu.Unlock()
		if !idle || a.busy() {
			continue
		}
		logger.Printf("no window open, exiting (stop android: %v)", stop)
		if stop {
			a.stopAndroid()
		}
		a.shutdown()
		return
	}
}

func (a *App) shutdown() {
	select {
	case <-a.quit:
	default:
		close(a.quit)
	}
}
