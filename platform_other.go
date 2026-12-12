//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// The Mac/Linux build exists so the app can be tested end-to-end on a Mac;
// shortcuts and self-install are Windows features.

func hideWindow(cmd *exec.Cmd) {}

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func fatal(msg string) { fmt.Fprintln(os.Stderr, msg) }

func selfInstall(p Paths) bool  { return false }
func ensureIntegration(p Paths) {}
func runUninstall(p Paths)      { fmt.Println("uninstall is Windows-only; delete", p.Home) }

func createAppShortcut(a *App, pkg string) error {
	return errors.New("desktop shortcuts are created on Windows")
}
func removeShortcut(a *App, pkg string) {}

func openAppWindow(p Paths, url string) error {
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/Applications/Google Chrome.app"); err == nil {
			return exec.Command("open", "-na", "Google Chrome", "--args", "--app="+url, "--user-data-dir="+p.UI, "--window-size=1180,820").Start()
		}
		return exec.Command("open", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}

func openFolder(path string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", path).Start()
	}
	return exec.Command("xdg-open", path).Start()
}

func enableHypervisor() error { return errors.New("only needed on Windows") }

func diskFreeGB(path string) float64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0
	}
	return float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
}
