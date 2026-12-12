package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed ui
var uiFS embed.FS

const version = "1.0.0"

type instanceFile struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// serve starts the local control server on 127.0.0.1 only. Every API call
// needs the per-run token so web pages in other browsers can't drive it.
func (a *App) serve() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:47821")
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
	}
	port := ln.Addr().(*net.TCPAddr).Port
	writeJSON(filepath.Join(a.p.Home, "instance.json"), instanceFile{Port: port, Token: a.token, PID: os.Getpid()})

	mux := http.NewServeMux()
	static, _ := fs.Sub(uiFS, "ui")
	files := http.FileServer(http.FS(static))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.URL.Query().Get("t") != a.token {
			http.Error(w, "Open APK Runner from its shortcut.", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /icons/{pkg}", func(w http.ResponseWriter, r *http.Request) {
		pkg := strings.TrimSuffix(r.PathValue("pkg"), ".png")
		if !pkgRe.MatchString(pkg) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, a.iconPath(pkg, ".png"))
	})

	api := func(pattern string, h func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Token") != a.token {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			a.mu.Lock()
			a.lastPing = time.Now()
			a.mu.Unlock()
			v, err := h(w, r)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			if v == nil {
				v = map[string]bool{"ok": true}
			}
			json.NewEncoder(w).Encode(v)
		})
	}
	taskRef := func(t *Task) any { return map[string]int{"task": t.ID} }

	// /api/events stays open while the main window exists.
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != a.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		a.mu.Lock()
		a.uiConns++
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.uiConns--
			a.lastPing = time.Now()
			a.mu.Unlock()
		}()
		fmt.Fprint(w, "retry: 2000\n\n")
		fl.Flush()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-a.quit:
				fmt.Fprint(w, "event: quit\ndata: bye\n\n")
				fl.Flush()
				return
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			}
		}
	})

	api("GET /api/ping", func(w http.ResponseWriter, r *http.Request) (any, error) { return nil, nil })
	api("GET /api/status", func(w http.ResponseWriter, r *http.Request) (any, error) { return a.status(), nil })
	api("POST /api/setup", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return taskRef(a.enqueue("Setting up Android", false, a.runSetup)), nil
	})
	api("POST /api/android/start", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return taskRef(a.enqueue("Starting Android", true, a.ensureBooted)), nil
	})
	api("POST /api/android/stop", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return taskRef(a.enqueue("Stopping Android", true, func(t *Task) error { a.stopAndroid(); return nil })), nil
	})
	api("POST /api/android/remove", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return taskRef(a.enqueue("Removing Android", false, a.removeAndroid)), nil
	})
	api("POST /api/screen", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return taskRef(a.enqueue("Opening Android", true, a.openScreen)), nil
	})
	api("POST /api/refresh", func(w http.ResponseWriter, r *http.Request) (any, error) {
		go a.refreshApps()
		return nil, nil
	})
	api("POST /api/apps/{pkg}/{action}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		pkg := r.PathValue("pkg")
		if !pkgRe.MatchString(pkg) {
			return nil, fmt.Errorf("bad app id")
		}
		label := a.label(pkg)
		switch r.PathValue("action") {
		case "open":
			return taskRef(a.enqueue("Opening "+label, true, func(t *Task) error { return a.openApp(t, pkg) })), nil
		case "close":
			a.closeWindow(pkg)
			return nil, nil
		case "uninstall":
			return taskRef(a.enqueue("Uninstalling "+label, false, func(t *Task) error { return a.uninstall(t, pkg) })), nil
		case "landscape":
			a.mu.Lock()
			if m := a.meta[pkg]; m != nil {
				m.Landscape = !m.Landscape
				a.saveMeta()
			}
			a.mu.Unlock()
			return nil, nil
		case "mainscreen":
			a.mu.Lock()
			if m := a.meta[pkg]; m != nil {
				m.MainScreen = !m.MainScreen
				a.saveMeta()
			}
			a.mu.Unlock()
			return nil, nil
		case "shortcut":
			return nil, createAppShortcut(a, pkg)
		}
		return nil, fmt.Errorf("unknown action")
	})
	api("POST /api/install", func(w http.ResponseWriter, r *http.Request) (any, error) {
		name := filepath.Base(r.URL.Query().Get("name"))
		if name == "." || name == "/" || name == "" {
			return nil, fmt.Errorf("missing file name")
		}
		dir, err := os.MkdirTemp(a.p.Cache, "upload-")
		if err != nil {
			return nil, err
		}
		dst := filepath.Join(dir, name)
		f, err := os.Create(dst)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(f, r.Body)
		f.Close()
		if err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		return taskRef(a.enqueue("Installing "+name, false, func(t *Task) error {
			defer os.RemoveAll(dir)
			return a.installFile(t, dst)
		})), nil
	})
	api("POST /api/install-path", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct{ Path string }
		json.NewDecoder(r.Body).Decode(&body)
		if body.Path == "" {
			return nil, fmt.Errorf("missing path")
		}
		return taskRef(a.installPath(body.Path)), nil
	})
	api("POST /api/launch", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct{ Pkg string }
		json.NewDecoder(r.Body).Decode(&body)
		if !pkgRe.MatchString(body.Pkg) {
			return nil, fmt.Errorf("bad app id")
		}
		pkg := body.Pkg
		return taskRef(a.enqueue("Opening "+a.label(pkg), true, func(t *Task) error { return a.openApp(t, pkg) })), nil
	})
	api("POST /api/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var s Settings
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			return nil, err
		}
		if s.RAMMB < 2048 || s.RAMMB > 16384 || s.Cores < 1 || s.Cores > 16 {
			return nil, fmt.Errorf("memory must be 2–16 GB and cores 1–16")
		}
		a.mu.Lock()
		a.settings = s
		a.saveSettings()
		a.mu.Unlock()
		return nil, nil
	})
	api("POST /api/show", func(w http.ResponseWriter, r *http.Request) (any, error) {
		a.mu.Lock()
		recent := time.Since(a.lastUI) < 4*time.Second
		a.mu.Unlock()
		if !recent {
			go a.openUI()
		}
		return nil, nil
	})
	api("POST /api/quit", func(w http.ResponseWriter, r *http.Request) (any, error) {
		go func() {
			time.Sleep(300 * time.Millisecond)
			a.mu.Lock()
			stop := a.settings.StopOnExit
			a.mu.Unlock()
			if stop || r.URL.Query().Get("stop") == "1" {
				a.stopAndroid()
			} else {
				a.closeAllWindows()
			}
			a.shutdown()
		}()
		return nil, nil
	})
	api("POST /api/logs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return nil, openFolder(a.p.Logs)
	})
	api("POST /api/hypervisor", func(w http.ResponseWriter, r *http.Request) (any, error) {
		err := enableHypervisor()
		a.mu.Lock()
		a.accel = nil
		a.mu.Unlock()
		return nil, err
	})
	api("POST /api/accel-recheck", func(w http.ResponseWriter, r *http.Request) (any, error) {
		a.mu.Lock()
		a.accel = nil
		a.mu.Unlock()
		return a.checkAccel(), nil
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return fmt.Sprintf("http://127.0.0.1:%d/?t=%s", port, a.token), nil
}

func (a *App) label(pkg string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if m := a.meta[pkg]; m != nil && m.Label != "" {
		return m.Label
	}
	return prettyPkg(pkg)
}

func (a *App) installPath(path string) *Task {
	return a.enqueue("Installing "+filepath.Base(path), false, func(t *Task) error { return a.installFile(t, path) })
}

type statusResp struct {
	Version    string       `json:"version"`
	Platform   string       `json:"platform"`
	SetupDone  bool         `json:"setupDone"`
	Components []Component  `json:"components"`
	Android    string       `json:"android"`
	AndroidMsg string       `json:"androidMsg"`
	Accel      *accelResult `json:"accel"`
	Apps       []AppInfo    `json:"apps"`
	Tasks      []*Task      `json:"tasks"`
	Settings   Settings     `json:"settings"`
	ScreenOpen bool         `json:"screenOpen"`
	DiskFreeGB float64      `json:"diskFreeGB"`
	Home       string       `json:"home"`
}

func (a *App) status() statusResp {
	s := statusResp{Version: version, Platform: runtime.GOOS, Components: a.components(), Home: a.p.Home}
	s.SetupDone = a.setupDone()
	if s.SetupDone {
		a.mu.Lock()
		s.Accel = a.accel
		a.mu.Unlock()
	}
	s.Apps = a.appList()
	s.DiskFreeGB = diskFreeGB(a.p.Home)
	a.mu.Lock()
	defer a.mu.Unlock()
	s.Android, s.AndroidMsg, s.Settings = a.android, a.androidM, a.settings
	_, s.ScreenOpen = a.windows[screenKey]
	for _, t := range a.tasks {
		if time.Since(t.updated) < 2*time.Minute || t.State == "running" || t.State == "queued" {
			cp := *t
			s.Tasks = append(s.Tasks, &cp)
		}
	}
	return s
}
