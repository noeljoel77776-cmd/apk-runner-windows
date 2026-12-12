package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// window is one scrcpy window showing an app (or the whole Android screen).
type window struct {
	cmd  *exec.Cmd
	done chan struct{}
}

const screenKey = "__android__"

// openApp shows an app in its own window: scrcpy creates a separate Android
// display for it, so several apps can be open side by side like PC programs.
// A few apps crash on a second display; those are reopened on the main
// Android screen and remembered.
func (a *App) openApp(t *Task, pkg string) error {
	if err := a.ensureBooted(t); err != nil {
		return err
	}
	a.mu.Lock()
	if _, ok := a.windows[pkg]; ok {
		a.mu.Unlock()
		return nil // already open
	}
	m := a.meta[pkg]
	label, landscape, mainScreen := prettyPkg(pkg), false, false
	if m != nil {
		if m.Label != "" {
			label = m.Label
		}
		landscape, mainScreen = m.Landscape, m.MainScreen
	}
	hd := a.settings.HD
	a.mu.Unlock()
	a.step(t, "Opening "+label+"…")

	if mainScreen {
		return a.openOnMainScreen(pkg, label)
	}
	size := "720x1280/240"
	if hd {
		size = "1080x1920/360"
	}
	if landscape {
		size = "1280x720/200"
		if hd {
			size = "1920x1080/300"
		}
	}
	a.adb(10*time.Second, "logcat", "-c", "-b", "crash")
	args := []string{"--new-display=" + size, "--start-app=" + pkg, "--window-title=" + label}
	if err := a.spawnScrcpy(pkg, label, args); err != nil {
		return err
	}
	// watch the first seconds for a crash caused by the separate display
	for i := 0; i < 8; i++ {
		time.Sleep(time.Second)
		out, _ := a.adb(10*time.Second, "logcat", "-d", "-b", "crash")
		if strings.Contains(out, "Process: "+pkg+",") {
			logger.Printf("%s crashed on a separate display; switching to the main screen", pkg)
			a.closeWindow(pkg)
			a.mu.Lock()
			if m := a.meta[pkg]; m != nil {
				m.MainScreen = true
				a.saveMeta()
			}
			a.mu.Unlock()
			a.step(t, label+" needs the main Android screen, reopening…")
			a.setTask(t, func() {
				t.Result = label + " doesn't work in a separate window, so it now opens on the main Android screen."
			})
			return a.openOnMainScreen(pkg, label)
		}
	}
	return nil
}

// openOnMainScreen starts the app on Android's main screen and shows that
// screen in a window (or reuses the Android screen window if it's open).
func (a *App) openOnMainScreen(pkg, label string) error {
	a.mu.Lock()
	_, screenOpen := a.windows[screenKey]
	var otherMain string
	for k := range a.windows {
		if k != screenKey && a.meta[k] != nil && a.meta[k].MainScreen {
			otherMain = k
		}
	}
	a.mu.Unlock()
	if screenOpen || otherMain != "" {
		// the main screen is already in a window: just switch it to this app
		out, err := a.adb(20*time.Second, "shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
		if err != nil || strings.Contains(out, "No activities found") {
			return fmt.Errorf("%s has no screen to open", label)
		}
		return nil
	}
	return a.spawnScrcpy(pkg, label, []string{"--start-app=" + pkg, "--window-title=" + label})
}

// openScreen mirrors the main Android screen (home screen, Play Store, settings).
func (a *App) openScreen(t *Task) error {
	if err := a.ensureBooted(t); err != nil {
		return err
	}
	a.mu.Lock()
	_, open := a.windows[screenKey]
	a.mu.Unlock()
	if open {
		return nil
	}
	a.step(t, "Opening the Android screen…")
	return a.spawnScrcpy(screenKey, "Android", []string{"--window-title=Android (APK Runner)"})
}

func (a *App) spawnScrcpy(key, label string, extra []string) error {
	args := append([]string{"-s", serial, "--no-audio", "--max-fps=60"}, extra...)
	logPath := filepath.Join(a.p.Logs, "scrcpy-"+safeName(key)+".log")
	logf, _ := os.Create(logPath)
	cmd := a.command(context.Background(), a.p.scrcpy(), args...)
	cmd.Dir = a.p.Scrcpy
	cmd.Stdout, cmd.Stderr = logf, logf
	logger.Printf("scrcpy %v", args)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("couldn't open the window: %v", err)
	}
	w := &window{cmd: cmd, done: make(chan struct{})}
	a.mu.Lock()
	a.windows[key] = w
	a.mu.Unlock()
	started := time.Now()
	go func() {
		err := cmd.Wait()
		if logf != nil {
			logf.Close()
		}
		close(w.done)
		a.mu.Lock()
		if a.windows[key] == w {
			delete(a.windows, key)
		}
		a.lastPing = maxTime(a.lastPing, time.Now().Add(-15*time.Second)) // short grace before idle exit
		a.mu.Unlock()
		logger.Printf("window %s closed after %s: %v", key, time.Since(started).Round(time.Second), err)
	}()
	// A window that dies within a few seconds failed; report why.
	select {
	case <-w.done:
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 0 {
			return fmt.Errorf("%s couldn't open: %s", label, scrcpyError(logPath))
		}
	case <-time.After(4 * time.Second):
	}
	return nil
}

func scrcpyError(logPath string) string {
	b, _ := os.ReadFile(logPath)
	var errs []string
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		if strings.Contains(l, "ERROR") || strings.Contains(l, "Exception") {
			errs = append(errs, strings.TrimSpace(l))
		}
	}
	if len(errs) == 0 {
		return tailFile(logPath, 3)
	}
	if len(errs) > 3 {
		errs = errs[:3]
	}
	return strings.Join(errs, "\n")
}

func maxTime(x, y time.Time) time.Time {
	if x.After(y) {
		return x
	}
	return y
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '.' || r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, s)
}

func (a *App) closeWindow(key string) {
	a.mu.Lock()
	w := a.windows[key]
	a.mu.Unlock()
	if w == nil {
		return
	}
	w.cmd.Process.Kill()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
	}
}

func (a *App) closeAllWindows() {
	a.mu.Lock()
	var keys []string
	for k := range a.windows {
		keys = append(keys, k)
	}
	a.mu.Unlock()
	for _, k := range keys {
		a.closeWindow(k)
	}
}
