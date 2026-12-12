package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
)

// Paths holds every location APK Runner reads or writes. Everything lives
// under one folder so the app never touches the user's own Android setup.
type Paths struct {
	Home     string // %LOCALAPPDATA%\APKRunner on Windows
	SDK      string // emulator, platform-tools, system image
	AVD      string // the virtual device
	UserHome string // ANDROID_USER_HOME (adb keys, emulator prefs)
	Scrcpy   string // scrcpy binaries
	Logs     string
	Cache    string // downloads + uploaded APKs
	Icons    string // app icons (png + ico)
	Bin      string // installed copy of APKRunner.exe
	UI       string // browser profile for the app window
}

func newPaths() Paths {
	home := os.Getenv("APKRUNNER_HOME")
	if home == "" {
		if runtime.GOOS == "windows" {
			base := os.Getenv("LOCALAPPDATA")
			if base == "" {
				base, _ = os.UserConfigDir()
			}
			home = filepath.Join(base, "APKRunner")
		} else {
			base, _ := os.UserConfigDir()
			home = filepath.Join(base, "APKRunnerWin")
		}
	}
	p := Paths{
		Home:     home,
		SDK:      filepath.Join(home, "sdk"),
		AVD:      filepath.Join(home, "avd"),
		UserHome: filepath.Join(home, "android-user"),
		Scrcpy:   filepath.Join(home, "scrcpy"),
		Logs:     filepath.Join(home, "logs"),
		Cache:    filepath.Join(home, "cache"),
		Icons:    filepath.Join(home, "icons"),
		Bin:      filepath.Join(home, "bin"),
		UI:       filepath.Join(home, "ui-profile"),
	}
	for _, d := range []string{p.Home, p.SDK, p.AVD, p.UserHome, p.Logs, p.Cache, p.Icons, p.Bin} {
		_ = os.MkdirAll(d, 0o755)
	}
	return p
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (p Paths) adb() string      { return filepath.Join(p.SDK, "platform-tools", exe("adb")) }
func (p Paths) emulator() string { return filepath.Join(p.SDK, "emulator", exe("emulator")) }
func (p Paths) scrcpy() string   { return filepath.Join(p.Scrcpy, exe("scrcpy")) }

// adbPort keeps our adb server apart from any other Android tools on the PC,
// so a different adb version elsewhere never kills ours (or theirs).
const adbPort = "5038"

func (p Paths) env() []string {
	return append(os.Environ(),
		"ANDROID_SDK_ROOT="+p.SDK,
		"ANDROID_HOME="+p.SDK,
		"ANDROID_AVD_HOME="+p.AVD,
		"ANDROID_USER_HOME="+p.UserHome,
		"ANDROID_EMULATOR_HOME="+p.UserHome,
		"ANDROID_ADB_SERVER_PORT="+adbPort,
		"ADB="+p.adb(),
		"SCRCPY_SERVER_PATH="+filepath.Join(p.Scrcpy, "scrcpy-server"),
	)
}

var logger *log.Logger

func initLog(p Paths) {
	f, err := os.OpenFile(filepath.Join(p.Logs, "apkrunner.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
		return
	}
	// File first: with -H windowsgui there is no stderr and MultiWriter stops at the first error.
	logger = log.New(io.MultiWriter(f, os.Stderr), "", log.LstdFlags)
}
