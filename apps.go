package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shogo82148/androidbinary/apk"
	xdraw "golang.org/x/image/draw"
)

type AppInfo struct {
	Pkg        string `json:"pkg"`
	Label      string `json:"label"`
	Version    string `json:"version"`
	HasIcon    bool   `json:"hasIcon"`
	Landscape  bool   `json:"landscape"`
	MainScreen bool   `json:"mainScreen"`
	Open       bool   `json:"open"`
	Shortcut   bool   `json:"shortcut"`
}

var pkgRe = regexp.MustCompile(`^[A-Za-z0-9_.]+$`)

func (a *App) appList() []AppInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []AppInfo
	for pkg, m := range a.meta {
		if !m.Installed {
			continue
		}
		label := m.Label
		if label == "" {
			label = prettyPkg(pkg)
		}
		_, open := a.windows[pkg]
		out = append(out, AppInfo{Pkg: pkg, Label: label, Version: m.Version, HasIcon: m.HasIcon,
			Landscape: m.Landscape, MainScreen: m.MainScreen, Open: open, Shortcut: m.Shortcut != ""})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label) })
	return out
}

func prettyPkg(pkg string) string {
	parts := strings.Split(pkg, ".")
	s := parts[len(parts)-1]
	if len(s) > 0 {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

// refreshApps reads the user-installed apps from Android and learns the
// names/icons of any it hasn't seen (apps installed from Google Play).
func (a *App) refreshApps() {
	out, err := a.adb(20*time.Second, "shell", "pm", "list", "packages", "-3")
	if err != nil {
		return
	}
	present := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if pkg := strings.TrimSpace(strings.TrimPrefix(line, "package:")); pkgRe.MatchString(pkg) {
			present[pkg] = true
		}
	}
	a.mu.Lock()
	var unknown []string
	for pkg := range present {
		m := a.meta[pkg]
		if m == nil {
			m = &AppMeta{}
			a.meta[pkg] = m
		}
		m.Installed = true
		if !m.Probed {
			unknown = append(unknown, pkg)
		}
	}
	for pkg, m := range a.meta {
		if !present[pkg] {
			m.Installed = false
		}
	}
	a.saveMeta()
	probing := a.probing
	if len(unknown) > 0 && !probing {
		a.probing = true
	}
	a.mu.Unlock()
	if len(unknown) == 0 || probing {
		return
	}
	defer func() { a.mu.Lock(); a.probing = false; a.mu.Unlock() }()
	for _, pkg := range unknown {
		a.probe(pkg)
	}
}

// probe copies an installed app's APK off the device to read its name and icon.
func (a *App) probe(pkg string) {
	out, err := a.adb(15*time.Second, "shell", "pm", "path", pkg)
	if err != nil {
		return
	}
	var remote string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(l, "package:"))
		if strings.HasSuffix(l, "/base.apk") || remote == "" {
			remote = l
		}
	}
	if remote == "" {
		return
	}
	local := filepath.Join(a.p.Cache, "probe-"+pkg+".apk")
	defer os.Remove(local)
	if _, err := a.adb(5*time.Minute, "pull", remote, local); err != nil {
		logger.Printf("probe %s: %v", pkg, err)
		return
	}
	info, err := a.readAPK(local)
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.meta[pkg]
	if m == nil {
		return
	}
	m.Probed = true
	if err == nil {
		m.Label, m.Version, m.HasIcon = info.label, info.version, info.hasIcon || m.HasIcon
	}
	a.saveMeta()
}

type apkInfo struct {
	pkg, label, version string
	hasIcon             bool
}

// readAPK reads the package name, app name and version, and saves the icon.
func (a *App) readAPK(path string) (apkInfo, error) {
	var info apkInfo
	k, err := apk.OpenFile(path)
	if err != nil {
		return info, err
	}
	defer k.Close()
	info.pkg = k.PackageName()
	info.label, _ = k.Label(nil)
	info.version, _ = k.Manifest().VersionName.String()
	if info.pkg != "" {
		if img, err := apkIcon(path); err == nil && img != nil {
			if a.saveIcon(info.pkg, img) == nil {
				info.hasIcon = true
			}
		}
	}
	return info, nil
}

func (a *App) iconPath(pkg, ext string) string { return filepath.Join(a.p.Icons, pkg+ext) }

func (a *App) saveIcon(pkg string, img image.Image) error {
	dst := image.NewRGBA(image.Rect(0, 0, 256, 256))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return err
	}
	if err := os.WriteFile(a.iconPath(pkg, ".png"), buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.WriteFile(a.iconPath(pkg, ".ico"), pngToICO(buf.Bytes()), 0o644)
}

// pngToICO wraps a 256x256 PNG in an .ico container (Vista+ reads PNG icons).
func pngToICO(p []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, []uint16{0, 1, 1})
	b.Write([]byte{0, 0, 0, 0}) // 256x256, no palette, reserved
	binary.Write(&b, binary.LittleEndian, []uint16{1, 32})
	binary.Write(&b, binary.LittleEndian, []uint32{uint32(len(p)), 22})
	b.Write(p)
	return b.Bytes()
}

// installFile installs an .apk, or a split bundle (.xapk / .apks / .apkm).
func (a *App) installFile(t *Task, path string) error {
	name := filepath.Base(path)
	ext := strings.ToLower(filepath.Ext(name))
	if err := a.ensureBooted(t); err != nil {
		return err
	}
	a.step(t, "Installing "+name+"…")
	var info apkInfo
	switch ext {
	case ".apk":
		var err error
		info, err = a.readAPK(path)
		if err != nil {
			return fmt.Errorf("%s isn't a valid Android app (%v)", name, err)
		}
		out, err := a.adb(10*time.Minute, "install", "-r", "-d", "-g", path)
		if err != nil || !strings.Contains(out, "Success") {
			return installError(out)
		}
	case ".xapk", ".apks", ".apkm", ".zip":
		var err error
		info, err = a.installBundle(t, path)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s isn't an APK. Use .apk, .xapk or .apks files", name)
	}
	if info.label == "" {
		info.label = strings.TrimSuffix(name, filepath.Ext(name))
	}
	a.mu.Lock()
	m := a.meta[info.pkg]
	if m == nil {
		m = &AppMeta{}
		a.meta[info.pkg] = m
	}
	m.Label, m.Version, m.Installed, m.Probed = info.label, info.version, true, true
	m.HasIcon = m.HasIcon || info.hasIcon
	a.saveMeta()
	a.mu.Unlock()
	t.Result = info.label + " installed."
	return nil
}

func installError(out string) error {
	hints := map[string]string{
		"INSTALL_FAILED_NO_MATCHING_ABIS":     "this app wasn't built for this kind of Android",
		"INSTALL_FAILED_UPDATE_INCOMPATIBLE":  "a different version of this app is installed with another signature. Uninstall it first",
		"INSTALL_FAILED_INSUFFICIENT_STORAGE": "Android is out of storage. Uninstall some apps",
		"INSTALL_FAILED_OLDER_SDK":            "this app needs a newer Android version",
		"INSTALL_PARSE_FAILED":                "the file is damaged or not a real APK",
		"INSTALL_FAILED_INVALID_APK":          "the file is damaged or not a real APK",
		"INSTALL_FAILED_MISSING_SPLIT":        "this app comes in several parts. Use the full .xapk/.apks bundle",
	}
	for code, hint := range hints {
		if strings.Contains(out, code) {
			return fmt.Errorf("Install failed: %s (%s)", hint, code)
		}
	}
	if out == "" {
		out = "unknown error"
	}
	return fmt.Errorf("Install failed: %s", out)
}

func (a *App) installBundle(t *Task, path string) (apkInfo, error) {
	var info apkInfo
	zr, err := zip.OpenReader(path)
	if err != nil {
		return info, fmt.Errorf("can't open bundle: %v", err)
	}
	defer zr.Close()
	dir, err := os.MkdirTemp(a.p.Cache, "bundle-")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(dir)
	var apks []string
	var obbs []*zip.File
	var manifest struct {
		Package string `json:"package_name"`
		Name    string `json:"name"`
		Version string `json:"version_name"`
	}
	for _, f := range zr.File {
		lower := strings.ToLower(f.Name)
		switch {
		case strings.HasSuffix(lower, ".apk"):
			dst := filepath.Join(dir, fmt.Sprintf("%02d-%s", len(apks), filepath.Base(f.Name)))
			if err := copyZipEntry(f, dst); err != nil {
				return info, err
			}
			apks = append(apks, dst)
		case strings.HasSuffix(lower, ".obb"):
			obbs = append(obbs, f)
		case lower == "manifest.json":
			if rc, err := f.Open(); err == nil {
				json.NewDecoder(rc).Decode(&manifest)
				rc.Close()
			}
		}
	}
	if len(apks) == 0 {
		return info, errors.New("no APK files inside this bundle (.apkm files from APKMirror are encrypted and not supported)")
	}
	// base APK = the one that has the app's name and isn't a config split
	for _, p := range apks {
		if strings.Contains(strings.ToLower(filepath.Base(p)), "config.") || strings.Contains(strings.ToLower(filepath.Base(p)), "split_") {
			continue
		}
		if i, err := a.readAPK(p); err == nil && i.pkg != "" {
			info = i
			break
		}
	}
	if info.pkg == "" {
		info.pkg = manifest.Package
	}
	if manifest.Name != "" && info.label == "" {
		info.label = manifest.Name
	}
	if info.version == "" {
		info.version = manifest.Version
	}
	if info.pkg == "" {
		return info, errors.New("couldn't find the app's package name in this bundle")
	}
	a.step(t, fmt.Sprintf("Installing %s (%d parts)…", info.label, len(apks)))
	args := append([]string{"install-multiple", "-r", "-d", "-g"}, apks...)
	out, err := a.adb(15*time.Minute, args...)
	if err != nil || !strings.Contains(out, "Success") {
		return info, installError(out)
	}
	for i, f := range obbs {
		a.step(t, fmt.Sprintf("Copying game data %d/%d…", i+1, len(obbs)))
		local := filepath.Join(dir, filepath.Base(f.Name))
		if err := copyZipEntry(f, local); err != nil {
			return info, err
		}
		remote := "/sdcard/Android/obb/" + info.pkg + "/" + filepath.Base(f.Name)
		a.adb(30*time.Second, "shell", "mkdir", "-p", "/sdcard/Android/obb/"+info.pkg)
		if out, err := a.adb(20*time.Minute, "push", local, remote); err != nil {
			return info, fmt.Errorf("copying game data failed: %s", out)
		}
		os.Remove(local)
	}
	return info, nil
}

func copyZipEntry(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, rc)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func (a *App) uninstall(t *Task, pkg string) error {
	if err := a.ensureBooted(t); err != nil {
		return err
	}
	a.closeWindow(pkg)
	a.mu.Lock()
	label := pkg
	if m := a.meta[pkg]; m != nil && m.Label != "" {
		label = m.Label
	}
	a.mu.Unlock()
	a.step(t, "Uninstalling "+label+"…")
	out, err := a.adb(2*time.Minute, "uninstall", pkg)
	if err != nil || !strings.Contains(out, "Success") {
		return fmt.Errorf("Uninstall failed: %s", out)
	}
	removeShortcut(a, pkg)
	a.mu.Lock()
	if m := a.meta[pkg]; m != nil {
		m.Installed = false
		m.Shortcut = ""
	}
	a.saveMeta()
	a.mu.Unlock()
	t.Result = label + " uninstalled."
	return nil
}
