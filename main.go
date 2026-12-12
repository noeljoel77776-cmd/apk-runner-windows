package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	launch := flag.String("launch", "", "open an installed app by package name")
	install := flag.String("install", "", "install an .apk/.xapk/.apks file")
	noUI := flag.Bool("no-ui", false, "don't open the main window")
	uninstallSelf := flag.Bool("uninstall-self", false, "remove APK Runner from this PC")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion {
		fmt.Println("APK Runner", version)
		return
	}
	// "Open with" passes the file as a bare argument.
	if *install == "" && flag.NArg() > 0 {
		arg := flag.Arg(0)
		switch strings.ToLower(filepath.Ext(arg)) {
		case ".apk", ".xapk", ".apks", ".apkm":
			*install = arg
		}
	}
	if *install != "" {
		if abs, err := filepath.Abs(*install); err == nil {
			*install = abs
		}
	}

	p := newPaths()
	initLog(p)
	logger.Printf("APK Runner %s start args=%q", version, os.Args[1:])

	if *uninstallSelf {
		runUninstall(p)
		return
	}
	if selfInstall(p) { // first run from Downloads: installed and relaunched
		return
	}
	ensureIntegration(p)

	if inst := findInstance(p); inst != nil {
		switch {
		case *launch != "":
			inst.post("/api/launch", map[string]string{"Pkg": *launch})
		case *install != "":
			inst.post("/api/install-path", map[string]string{"Path": *install})
			inst.post("/api/show", nil)
		default:
			inst.post("/api/show", nil)
		}
		return
	}

	a := newApp(p)
	a.token = newToken()
	url, err := a.serve()
	if err != nil {
		fatal("APK Runner couldn't start: " + err.Error())
		return
	}
	a.uiURL = url
	logger.Printf("control server %s", strings.Split(url, "?")[0])
	go a.syncAndroidState()
	go a.idleWatch()

	switch {
	case *launch != "":
		pkg := *launch
		a.enqueue("Opening "+a.label(pkg), true, func(t *Task) error { return a.openApp(t, pkg) })
	case *install != "":
		a.installPath(*install)
	}
	if *launch == "" && !*noUI && os.Getenv("APKRUNNER_NO_UI") == "" {
		a.openUI()
	}
	<-a.quit
	os.Remove(filepath.Join(p.Home, "instance.json"))
	logger.Printf("exit")
}

func (a *App) openUI() {
	a.mu.Lock()
	a.lastUI = time.Now()
	a.lastPing = time.Now()
	a.mu.Unlock()
	if err := openAppWindow(a.p, a.uiURL); err != nil {
		logger.Printf("open UI: %v", err)
	}
}

// syncAndroidState notices when Android is already running (left on by an
// earlier session) or was closed from outside.
func (a *App) syncAndroidState() {
	for {
		a.mu.Lock()
		st := a.android
		a.mu.Unlock()
		if (st == "stopped" || st == "running") && a.setupDone() {
			up := a.booted()
			if up && st == "stopped" {
				a.setAndroid("running", "")
				go a.refreshApps()
			} else if !up && st == "running" {
				a.setAndroid("stopped", "")
			}
			a.checkAccel() // cached; fills the warning shown in the window
		}
		select {
		case <-a.quit:
			return
		case <-time.After(8 * time.Second):
		}
	}
}

type instance struct {
	instanceFile
}

func findInstance(p Paths) *instance {
	var f instanceFile
	readJSON(filepath.Join(p.Home, "instance.json"), &f)
	if f.Port == 0 {
		return nil
	}
	i := &instance{f}
	if i.get("/api/ping") != nil {
		return nil
	}
	return i
}

func (i *instance) req(method, path string, body any) error {
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", i.Port, path), &buf)
	req.Header.Set("X-Token", i.Token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (i *instance) get(path string) error            { return i.req("GET", path, nil) }
func (i *instance) post(path string, body any) error { return i.req("POST", path, body) }
