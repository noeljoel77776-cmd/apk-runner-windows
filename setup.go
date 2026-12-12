package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Component struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

const marker = ".apkrunner-ok"

func (a *App) componentDir(id string) string {
	switch id {
	case "emulator":
		return filepath.Join(a.p.SDK, "emulator")
	case "platform-tools":
		return filepath.Join(a.p.SDK, "platform-tools")
	case "sysimg":
		return filepath.Join(a.p.SDK, "system-images", fmt.Sprintf("android-%d", apiLevel), imageTag, imageABI())
	case "scrcpy":
		return a.p.Scrcpy
	}
	return ""
}

func (a *App) componentVersion(id string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(a.componentDir(id), marker))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

func (a *App) components() []Component {
	names := []struct{ id, name string }{
		{"emulator", "Android Emulator"},
		{"platform-tools", "Android platform tools"},
		{"sysimg", "Android 15 with Google Play"},
		{"scrcpy", "App windows (scrcpy)"},
	}
	var out []Component
	for _, n := range names {
		v, ok := a.componentVersion(n.id)
		out = append(out, Component{ID: n.id, Name: n.name, Installed: ok, Version: v})
	}
	return out
}

func (a *App) setupDone() bool {
	for _, c := range a.components() {
		if !c.Installed {
			return false
		}
	}
	_, err := os.Stat(filepath.Join(a.p.AVD, avdName+".ini"))
	return err == nil
}

func (a *App) runSetup(t *Task) error {
	a.step(t, "Checking what to download…")
	pkgs, err := resolveSDK(a.ctx)
	if err != nil {
		return err
	}
	pkgs["scrcpy"] = resolveScrcpy(a.ctx)
	order := []string{"platform-tools", "scrcpy", "emulator", "sysimg"}
	for i, id := range order {
		p := pkgs[id]
		if _, ok := a.componentVersion(id); ok {
			continue
		}
		label := fmt.Sprintf("(%d/%d) Downloading %s", i+1, len(order), p.Name)
		a.step(t, label)
		archive := filepath.Join(a.p.Cache, p.Archive)
		if err := download(a.ctx, p, archive, a.progress(t)); err != nil {
			return err
		}
		a.step(t, fmt.Sprintf("(%d/%d) Unpacking %s", i+1, len(order), p.Name))
		dir := a.componentDir(id)
		if err := extractInto(archive, dir, a.progress(t)); err != nil {
			return fmt.Errorf("unpacking %s: %v", p.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, marker), []byte(p.Version), 0o644); err != nil {
			return err
		}
		os.Remove(archive)
		logger.Printf("installed %s %s", id, p.Version)
	}
	a.step(t, "Creating the Android device…")
	if err := a.writeAVD(); err != nil {
		return err
	}
	a.mu.Lock()
	a.accel = nil
	a.mu.Unlock()
	t.Result = "Android is ready. Drop an APK to install your first app."
	return nil
}

// writeAVD creates (or updates) the virtual device files by hand so no Java
// SDK manager is needed. Settings like RAM are re-applied on every start.
func (a *App) writeAVD() error {
	dir := filepath.Join(a.p.AVD, avdName+".avd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ini := fmt.Sprintf("avd.ini.encoding=UTF-8\npath=%s\npath.rel=avd/%s.avd\ntarget=android-%d\n", dir, avdName, apiLevel)
	if err := os.WriteFile(filepath.Join(a.p.AVD, avdName+".ini"), []byte(ini), 0o644); err != nil {
		return err
	}
	a.mu.Lock()
	s := a.settings
	a.mu.Unlock()
	arch := "x86_64"
	if imageABI() == "arm64-v8a" {
		arch = "arm64"
	}
	cfg := []string{
		"AvdId=" + avdName,
		"PlayStore.enabled=true",
		"abi.type=" + imageABI(),
		"avd.ini.displayname=APK Runner",
		"avd.ini.encoding=UTF-8",
		"disk.dataPartition.size=8G",
		"fastboot.forceColdBoot=no",
		"hw.accelerometer=yes",
		"hw.audioInput=no",
		"hw.battery=yes",
		"hw.camera.back=none",
		"hw.camera.front=none",
		"hw.cpu.arch=" + arch,
		fmt.Sprintf("hw.cpu.ncore=%d", s.Cores),
		"hw.dPad=no",
		"hw.gps=yes",
		"hw.gpu.enabled=yes",
		"hw.gpu.mode=auto",
		"hw.keyboard=yes",
		"hw.lcd.density=320",
		"hw.lcd.width=1080",
		"hw.lcd.height=1920",
		"hw.mainKeys=no",
		fmt.Sprintf("hw.ramSize=%d", s.RAMMB),
		"hw.sdCard=no",
		"hw.sensors.orientation=yes",
		"hw.sensors.proximity=no",
		"hw.trackBall=no",
		fmt.Sprintf("image.sysdir.1=system-images/android-%d/%s/%s/", apiLevel, imageTag, imageABI()),
		"showDeviceFrame=no",
		"skin.dynamic=yes",
		"tag.display=Google Play",
		"tag.id=" + imageTag,
		"vm.heapSize=256",
	}
	return os.WriteFile(filepath.Join(dir, "config.ini"), []byte(strings.Join(cfg, "\n")+"\n"), 0o644)
}

// removeAndroid deletes the device and downloaded Android files (frees ~10 GB).
func (a *App) removeAndroid(t *Task) error {
	a.step(t, "Stopping Android…")
	a.stopAndroid()
	a.step(t, "Deleting Android files…")
	for _, d := range []string{a.p.SDK, a.p.AVD, a.p.Scrcpy, a.p.Cache} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
		os.MkdirAll(d, 0o755)
	}
	a.mu.Lock()
	for _, m := range a.meta {
		m.Installed = false
	}
	a.saveMeta()
	a.accel = nil
	a.mu.Unlock()
	t.Result = "Android removed."
	return nil
}
