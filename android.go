package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	consolePort = "5584"
	serial      = "emulator-" + consolePort
)

type emuProc struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

type accelResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Fixable bool   `json:"fixable"`
}

func (a *App) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = a.p.env()
	cmd.Dir = a.p.Home
	hideWindow(cmd)
	return cmd
}

// adb runs an adb command against our device and returns its output.
func (a *App) adb(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	defer cancel()
	full := append([]string{"-s", serial}, args...)
	out, err := a.command(ctx, a.p.adb(), full...).CombinedOutput()
	s := strings.TrimSpace(string(bytes.ReplaceAll(out, []byte("\r"), nil)))
	if ctx.Err() == context.DeadlineExceeded {
		return s, fmt.Errorf("adb %s timed out", args[0])
	}
	if err != nil {
		if s == "" {
			s = err.Error()
		}
		return s, errors.New(s)
	}
	return s, nil
}

func (a *App) booted() bool {
	if _, err := os.Stat(a.p.adb()); err != nil {
		return false
	}
	out, err := a.adb(8*time.Second, "shell", "getprop", "sys.boot_completed")
	return err == nil && strings.TrimSpace(out) == "1"
}

// checkAccel asks the emulator whether hardware virtualization works. On
// Windows that means the Windows Hypervisor Platform feature is turned on.
func (a *App) checkAccel() *accelResult {
	a.mu.Lock()
	if a.accel != nil {
		r := a.accel
		a.mu.Unlock()
		return r
	}
	a.mu.Unlock()
	if _, err := os.Stat(a.p.emulator()); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	out, err := a.command(ctx, a.p.emulator(), "-accel-check").CombinedOutput()
	text := strings.TrimSpace(string(out))
	r := &accelResult{OK: err == nil, Message: text}
	if !r.OK && runtime.GOOS == "windows" {
		r.Fixable = true
		r.Message = "Android needs hardware virtualization. Turn on “Windows Hypervisor Platform” (button below, then restart Windows). " +
			"If it is already on, enable Virtualization (Intel VT-x / AMD-V / SVM) in the BIOS. Details: " + text
	}
	a.mu.Lock()
	a.accel = r
	a.mu.Unlock()
	return r
}

func (a *App) ensureBooted(t *Task) error {
	if !a.setupDone() {
		return errors.New("Android isn't set up yet. Click “Set up Android” first")
	}
	if a.booted() {
		a.setAndroid("running", "")
		return nil
	}
	return a.startAndroid(t)
}

func (a *App) startAndroid(t *Task) error {
	if r := a.checkAccel(); r != nil && !r.OK {
		return errors.New(r.Message)
	}
	a.setAndroid("starting", "Starting Android…")
	a.step(t, "Starting Android…")
	_ = a.writeAVD()

	a.mu.Lock()
	running := a.emu != nil
	a.mu.Unlock()
	// adb server first, on our private port
	a.command(a.ctx, a.p.adb(), "start-server").Run()

	if !running && !a.deviceListed() {
		logf, _ := os.Create(filepath.Join(a.p.Logs, "emulator.log"))
		a.mu.Lock()
		s := a.settings
		a.mu.Unlock()
		args := []string{"-avd", avdName, "-port", consolePort, "-no-window", "-no-boot-anim",
			"-memory", fmt.Sprint(s.RAMMB), "-cores", fmt.Sprint(s.Cores),
			"-netdelay", "none", "-netspeed", "full"}
		cmd := a.command(context.Background(), a.p.emulator(), args...)
		cmd.Stdout, cmd.Stderr = logf, logf
		detach(cmd)
		logger.Printf("starting emulator %v", args)
		if err := cmd.Start(); err != nil {
			a.setAndroid("stopped", err.Error())
			return fmt.Errorf("couldn't start the emulator: %v", err)
		}
		ep := &emuProc{cmd: cmd, done: make(chan struct{})}
		a.mu.Lock()
		a.emu = ep
		a.mu.Unlock()
		go func() {
			ep.err = cmd.Wait()
			if logf != nil {
				logf.Close()
			}
			close(ep.done)
			a.mu.Lock()
			if a.emu == ep {
				a.emu = nil
				if a.android != "stopping" {
					a.android, a.androidM = "stopped", "Android stopped"
				}
			}
			a.mu.Unlock()
			logger.Printf("emulator exited: %v", ep.err)
		}()
	}

	deadline := time.Now().Add(6 * time.Minute)
	start := time.Now()
	for time.Now().Before(deadline) {
		a.mu.Lock()
		ep := a.emu
		a.mu.Unlock()
		if ep != nil {
			select {
			case <-ep.done:
				msg := tailFile(filepath.Join(a.p.Logs, "emulator.log"), 6)
				a.setAndroid("stopped", "Android failed to start")
				return fmt.Errorf("Android stopped while starting:\n%s", msg)
			default:
			}
		}
		if a.booted() {
			a.adb(10*time.Second, "shell", "svc", "power", "stayon", "true")
			a.adb(10*time.Second, "shell", "settings", "put", "global", "package_verifier_user_consent", "-1")
			a.setAndroid("running", "")
			logger.Printf("android booted in %s", time.Since(start).Round(time.Second))
			go a.refreshApps()
			return nil
		}
		el := time.Since(start).Round(time.Second)
		msg := fmt.Sprintf("Starting Android… %s", el)
		if el > 40*time.Second {
			msg += " (the first start takes a few minutes)"
		}
		a.setAndroid("starting", msg)
		a.step(t, msg)
		time.Sleep(2 * time.Second)
	}
	a.setAndroid("stopped", "Android took too long to start")
	return errors.New("Android took too long to start. Try again, or give it more memory in Settings")
}

func (a *App) deviceListed() bool {
	ctx, cancel := context.WithTimeout(a.ctx, 8*time.Second)
	defer cancel()
	out, _ := a.command(ctx, a.p.adb(), "devices").Output()
	return strings.Contains(string(out), serial)
}

func (a *App) stopAndroid() {
	a.closeAllWindows()
	if _, err := os.Stat(a.p.adb()); err != nil {
		return
	}
	a.setAndroid("stopping", "Stopping Android…")
	a.adb(20*time.Second, "emu", "kill")
	a.mu.Lock()
	ep := a.emu
	a.mu.Unlock()
	if ep != nil {
		select {
		case <-ep.done:
		case <-time.After(30 * time.Second):
			ep.cmd.Process.Kill()
		}
	} else {
		for i := 0; i < 15 && a.deviceListed(); i++ {
			time.Sleep(time.Second)
		}
	}
	a.setAndroid("stopped", "")
}

func tailFile(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")), "\n")
	var keep []string
	for _, l := range lines {
		if strings.Contains(l, "ERROR") || strings.Contains(l, "FATAL") || strings.Contains(l, "PANIC") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		keep = lines
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}
