//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	createNoWindow        = 0x08000000
	createNewProcessGroup = 0x00000200
	uninstallKey          = `Software\Microsoft\Windows\CurrentVersion\Uninstall\APKRunner`
	progID                = "APKRunner.Package"
)

// hideWindow stops console tools (adb, emulator, scrcpy) from flashing a black
// console. It does not use SW_HIDE, which would also hide scrcpy's app window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}
}

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	procMessageBox = user32.NewProc("MessageBoxW")
)

const (
	mbOK          = 0x0
	mbYesNo       = 0x4
	mbIconInfo    = 0x40
	mbIconWarning = 0x30
	mbIconError   = 0x10
	idYes         = 6
)

func messageBox(text string, flags uintptr) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("APK Runner")
	r, _, _ := procMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}

func fatal(msg string) {
	logger.Print(msg)
	messageBox(msg, mbOK|mbIconError)
}

func installedExe(p Paths) string { return filepath.Join(p.Bin, "APKRunner.exe") }

// selfInstall copies the downloaded exe into %LOCALAPPDATA%\APKRunner\bin,
// registers it, and restarts from there. Returns true if this process should exit.
func selfInstall(p Paths) bool {
	if os.Getenv("APKRUNNER_PORTABLE") != "" {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	target := installedExe(p)
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(target)) {
		return false
	}
	// A newer exe is replacing a running one: ask the old one to close first.
	if inst := findInstance(p); inst != nil {
		inst.post("/api/quit", nil)
		for i := 0; i < 40 && findInstance(p) != nil; i++ {
			time.Sleep(250 * time.Millisecond)
		}
	}
	var cerr error
	for i := 0; i < 20; i++ {
		if cerr = copyFile(self, target); cerr == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if cerr != nil {
		fatal("APK Runner couldn't install itself:\n" + cerr.Error())
		return true
	}
	register(p)
	cmd := exec.Command(target, os.Args[1:]...)
	cmd.Dir, _ = os.Getwd()
	if err := cmd.Start(); err != nil {
		fatal("APK Runner couldn't start: " + err.Error())
	}
	return true
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	out.Close()
	os.Remove(dst + ".old")
	os.Rename(dst, dst+".old") // a running exe can be renamed but not overwritten
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	os.Remove(dst + ".old")
	return nil
}

// ensureIntegration re-registers after an update (version changed).
func ensureIntegration(p Paths) {
	self, _ := os.Executable()
	if !strings.EqualFold(filepath.Clean(self), filepath.Clean(installedExe(p))) {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE)
	if err == nil {
		v, _, _ := k.GetStringValue("DisplayVersion")
		k.Close()
		if v == version {
			if _, err := os.Stat(filepath.Join(p.Icons, "apkrunner.ico")); err == nil {
				return
			}
		}
	}
	register(p)
}

func appIcon(p Paths) string {
	ico := filepath.Join(p.Icons, "apkrunner.ico")
	if b, err := uiFS.ReadFile("ui/icon.png"); err == nil {
		os.WriteFile(ico, pngToICO(b), 0o644)
	}
	return ico
}

func startMenuDir() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
}

func desktopDir() string {
	out, err := exec.Command("powershell", "-NoProfile", "-Command", "[Environment]::GetFolderPath('Desktop')").Output()
	if d := strings.TrimSpace(string(out)); err == nil && d != "" {
		return d
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func makeShortcut(lnk, target, args, icon, desc string) error {
	os.MkdirAll(filepath.Dir(lnk), 0o755)
	script := fmt.Sprintf(`$s=(New-Object -ComObject WScript.Shell).CreateShortcut(%s);$s.TargetPath=%s;$s.Arguments=%s;$s.IconLocation=%s;$s.Description=%s;$s.WorkingDirectory=%s;$s.Save()`,
		psQuote(lnk), psQuote(target), psQuote(args), psQuote(icon+",0"), psQuote(desc), psQuote(filepath.Dir(target)))
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("shortcut: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func register(p Paths) {
	exe := installedExe(p)
	icon := appIcon(p)
	if err := makeShortcut(filepath.Join(startMenuDir(), "APK Runner.lnk"), exe, "", icon, "Run Android apps on Windows"); err != nil {
		logger.Print(err)
	}
	if err := makeShortcut(filepath.Join(desktopDir(), "APK Runner.lnk"), exe, "", icon, "Run Android apps on Windows"); err != nil {
		logger.Print(err)
	}
	// "Open with APK Runner" for Android app files (per-user, no admin needed).
	setStr := func(path, name, val string) {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			logger.Printf("registry %s: %v", path, err)
			return
		}
		k.SetStringValue(name, val)
		k.Close()
	}
	cls := `Software\Classes\`
	setStr(cls+progID, "", "Android app")
	setStr(cls+progID+`\DefaultIcon`, "", icon)
	setStr(cls+progID+`\shell\open`, "", "Install with APK Runner")
	setStr(cls+progID+`\shell\open\command`, "", fmt.Sprintf(`"%s" --install "%%1"`, exe))
	for _, ext := range []string{".apk", ".xapk", ".apks"} {
		setStr(cls+ext+`\OpenWithProgids`, progID, "")
		k, err := registry.OpenKey(registry.CURRENT_USER, cls+ext, registry.QUERY_VALUE)
		cur := ""
		if err == nil {
			cur, _, _ = k.GetStringValue("")
			k.Close()
		}
		if cur == "" {
			setStr(cls+ext, "", progID)
		}
	}
	// Entry in Settings › Apps so it can be removed like any program.
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err == nil {
		k.SetStringValue("DisplayName", "APK Runner")
		k.SetStringValue("DisplayVersion", version)
		k.SetStringValue("DisplayIcon", icon)
		k.SetStringValue("Publisher", "APK Runner")
		k.SetStringValue("InstallLocation", p.Home)
		k.SetStringValue("UninstallString", fmt.Sprintf(`"%s" --uninstall-self`, exe))
		k.SetDWordValue("NoModify", 1)
		k.SetDWordValue("NoRepair", 1)
		k.SetDWordValue("EstimatedSize", 12*1024*1024) // KB, with Android downloaded
		k.Close()
	}
	logger.Printf("registered shortcuts and file types")
}

func shortcutName(label string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return -1
		}
		return r
	}, label)
	name = strings.TrimSpace(strings.TrimRight(name, ". "))
	if name == "" {
		name = "Android app"
	}
	return name + ".lnk"
}

func createAppShortcut(a *App, pkg string) error {
	label := a.label(pkg)
	icon := a.iconPath(pkg, ".ico")
	if _, err := os.Stat(icon); err != nil {
		icon = appIcon(a.p)
	}
	exe := installedExe(a.p)
	if self, _ := os.Executable(); os.Getenv("APKRUNNER_PORTABLE") != "" {
		exe = self
	}
	desk := filepath.Join(desktopDir(), shortcutName(label))
	if err := makeShortcut(desk, exe, "--launch "+pkg, icon, label+" (Android app)"); err != nil {
		return err
	}
	makeShortcut(filepath.Join(startMenuDir(), "APK Runner apps", shortcutName(label)), exe, "--launch "+pkg, icon, label+" (Android app)")
	a.mu.Lock()
	if m := a.meta[pkg]; m != nil {
		m.Shortcut = desk
		a.saveMeta()
	}
	a.mu.Unlock()
	return nil
}

func removeShortcut(a *App, pkg string) {
	a.mu.Lock()
	m := a.meta[pkg]
	var desk string
	if m != nil {
		desk = m.Shortcut
	}
	a.mu.Unlock()
	if desk != "" {
		os.Remove(desk)
		os.Remove(filepath.Join(startMenuDir(), "APK Runner apps", filepath.Base(desk)))
	}
}

func openAppWindow(p Paths, url string) error {
	var cands []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		if base := os.Getenv(env); base != "" {
			cands = append(cands,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`))
		}
	}
	for _, b := range cands {
		if _, err := os.Stat(b); err == nil {
			return exec.Command(b, "--app="+url, "--user-data-dir="+p.UI, "--no-first-run",
				"--no-default-browser-check", "--window-size=1180,820", "--disable-features=Translate").Start()
		}
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func openFolder(path string) error { return exec.Command("explorer", path).Start() }

// enableHypervisor turns on Windows Hypervisor Platform (shows the admin prompt).
func enableHypervisor() error {
	script := `Start-Process -FilePath dism.exe -ArgumentList '/online','/enable-feature','/featurename:HypervisorPlatform','/all','/norestart' -Verb RunAs -Wait`
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("couldn't turn it on (%v) %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func diskFreeGB(path string) float64 {
	var free uint64
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0
	}
	return float64(free) / (1 << 30)
}

func runUninstall(p Paths) {
	if messageBox("Remove APK Runner, Android and all the apps installed in it from this PC?", mbYesNo|mbIconWarning) != idYes {
		return
	}
	if inst := findInstance(p); inst != nil {
		inst.post("/api/quit?stop=1", nil)
		for i := 0; i < 120 && findInstance(p) != nil; i++ {
			time.Sleep(250 * time.Millisecond)
		}
	} else if _, err := os.Stat(p.adb()); err == nil {
		cmd := exec.Command(p.adb(), "-s", serial, "emu", "kill")
		cmd.Env = p.env()
		hideWindow(cmd)
		cmd.Run()
		time.Sleep(3 * time.Second)
		k := exec.Command(p.adb(), "kill-server")
		k.Env = p.env()
		hideWindow(k)
		k.Run()
	}
	// app shortcuts
	meta := map[string]*AppMeta{}
	readJSON(filepath.Join(p.Home, "apps.json"), &meta)
	for _, m := range meta {
		if m.Shortcut != "" {
			os.Remove(m.Shortcut)
		}
	}
	os.RemoveAll(filepath.Join(startMenuDir(), "APK Runner apps"))
	os.Remove(filepath.Join(startMenuDir(), "APK Runner.lnk"))
	os.Remove(filepath.Join(desktopDir(), "APK Runner.lnk"))
	cls := `Software\Classes\`
	for _, ext := range []string{".apk", ".xapk", ".apks"} {
		if k, err := registry.OpenKey(registry.CURRENT_USER, cls+ext+`\OpenWithProgids`, registry.SET_VALUE); err == nil {
			k.DeleteValue(progID)
			k.Close()
		}
		if k, err := registry.OpenKey(registry.CURRENT_USER, cls+ext, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
			if v, _, _ := k.GetStringValue(""); v == progID {
				k.DeleteValue("")
			}
			k.Close()
		}
	}
	for _, key := range []string{cls + progID + `\shell\open\command`, cls + progID + `\shell\open`, cls + progID + `\shell`, cls + progID + `\DefaultIcon`, cls + progID, uninstallKey} {
		registry.DeleteKey(registry.CURRENT_USER, key)
	}
	// The exe lives inside the folder being deleted, so delete after we exit.
	cmd := exec.Command("cmd", "/c", fmt.Sprintf(`ping 127.0.0.1 -n 4 >nul & rmdir /s /q "%s"`, p.Home))
	hideWindow(cmd)
	cmd.Start()
	messageBox("APK Runner has been removed.", mbOK|mbIconInfo)
}
