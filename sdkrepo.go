package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// Google serves the Android SDK from dl.google.com. Some networks block that
// host but allow the redirector mirror, so every download tries both.
var repoBases = []string{
	"https://dl.google.com/android/repository/",
	"https://redirector.gvt1.com/edgedl/android/repository/",
}

const (
	apiLevel  = 35 // Android 15
	imageTag  = "google_apis_playstore"
	avdName   = "APKRunner"
	scrcpyFix = "v5.0.1" // used when the GitHub API is unreachable
)

type Pkg struct {
	ID      string
	Name    string
	Version string
	URLs    []string
	Size    int64
	SHA1    string
	SHA256  string
	Archive string // file name
}

type xmlRepo struct {
	Packages []xmlPkg `xml:"remotePackage"`
}

type xmlPkg struct {
	Path    string `xml:"path,attr"`
	Channel struct {
		Ref string `xml:"ref,attr"`
	} `xml:"channelRef"`
	Revision struct {
		Major int `xml:"major"`
		Minor int `xml:"minor"`
		Micro int `xml:"micro"`
	} `xml:"revision"`
	Archives []struct {
		Complete struct {
			Size     int64  `xml:"size"`
			Checksum string `xml:"checksum"`
			URL      string `xml:"url"`
		} `xml:"complete"`
		HostOS   string `xml:"host-os"`
		HostArch string `xml:"host-arch"`
	} `xml:"archives>archive"`
}

func fetchRepo(ctx context.Context, rel string) (*xmlRepo, error) {
	var lastErr error
	for _, base := range repoBases {
		c, cancel := context.WithTimeout(ctx, 60*time.Second)
		req, _ := http.NewRequestWithContext(c, "GET", base+rel, nil)
		resp, err := dlClient.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		if err != nil || resp.StatusCode != 200 {
			lastErr = fmt.Errorf("%s: HTTP %d %v", base, resp.StatusCode, err)
			continue
		}
		var r xmlRepo
		if err := xml.Unmarshal(body, &r); err != nil {
			lastErr = err
			continue
		}
		return &r, nil
	}
	return nil, fmt.Errorf("can't reach Google's Android download servers (%v). Check the internet connection", lastErr)
}

func hostOS() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macosx"
	}
	return "linux"
}

func emuArch() string {
	if runtime.GOARCH == "arm64" {
		return "aarch64"
	}
	return "x64"
}

// imageABI is the Android CPU type. On Windows this is x86_64; Android 15's
// x86_64 image translates ARM-only apps, so those still install and run.
func imageABI() string {
	if runtime.GOARCH == "arm64" {
		return "arm64-v8a"
	}
	return "x86_64"
}

func urlsFor(rel, file string) []string {
	var out []string
	for _, b := range repoBases {
		out = append(out, b+rel+file)
	}
	return out
}

func pick(r *xmlRepo, path, rel string, wantArch bool) *Pkg {
	var best *Pkg
	for _, p := range r.Packages {
		if p.Path != path || p.Channel.Ref != "channel-0" { // stable channel only
			continue
		}
		for _, a := range p.Archives {
			if a.HostOS != "" && a.HostOS != hostOS() {
				continue
			}
			if wantArch && a.HostArch != "" && a.HostArch != emuArch() {
				continue
			}
			v := fmt.Sprintf("%d.%d.%d", p.Revision.Major, p.Revision.Minor, p.Revision.Micro)
			best = &Pkg{ID: path, Version: v, URLs: urlsFor(rel, a.Complete.URL),
				Size: a.Complete.Size, SHA1: strings.TrimSpace(a.Complete.Checksum), Archive: a.Complete.URL}
		}
	}
	return best
}

// resolveSDK finds the current download for each Android component.
func resolveSDK(ctx context.Context) (map[string]*Pkg, error) {
	main, err := fetchRepo(ctx, "repository2-3.xml")
	if err != nil {
		return nil, err
	}
	sys, err := fetchRepo(ctx, "sys-img/"+imageTag+"/sys-img2-3.xml")
	if err != nil {
		return nil, err
	}
	out := map[string]*Pkg{}
	if p := pick(main, "emulator", "", true); p != nil {
		p.ID, p.Name = "emulator", "Android Emulator"
		out[p.ID] = p
	}
	if p := pick(main, "platform-tools", "", false); p != nil {
		p.ID, p.Name = "platform-tools", "Android platform tools (adb)"
		out[p.ID] = p
	}
	path := fmt.Sprintf("system-images;android-%d;%s;%s", apiLevel, imageTag, imageABI())
	if p := pick(sys, path, "sys-img/"+imageTag+"/", false); p != nil {
		p.ID, p.Name = "sysimg", "Android 15 with Google Play"
		out[p.ID] = p
	}
	for _, id := range []string{"emulator", "platform-tools", "sysimg"} {
		if out[id] == nil {
			return nil, fmt.Errorf("Google's download list has no %s for this computer", id)
		}
	}
	return out, nil
}

// resolveScrcpy finds the scrcpy build for this computer on GitHub.
func resolveScrcpy(ctx context.Context) *Pkg {
	asset := map[string]string{
		"windows/amd64": "scrcpy-win64-%s.zip",
		"windows/arm64": "scrcpy-winarm64-%s.zip",
		"windows/386":   "scrcpy-win32-%s.zip",
		"darwin/arm64":  "scrcpy-macos-aarch64-%s.tar.gz",
		"darwin/amd64":  "scrcpy-macos-x86_64-%s.tar.gz",
		"linux/amd64":   "scrcpy-linux-x86_64-%s.tar.gz",
	}[runtime.GOOS+"/"+runtime.GOARCH]
	pkg := func(tag string) *Pkg {
		file := fmt.Sprintf(asset, tag)
		return &Pkg{ID: "scrcpy", Name: "scrcpy (app windows)", Version: strings.TrimPrefix(tag, "v"), Archive: file,
			URLs: []string{"https://github.com/Genymobile/scrcpy/releases/download/" + tag + "/" + file}}
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(c, "GET", "https://api.github.com/repos/Genymobile/scrcpy/releases/latest", nil)
	resp, err := dlClient.Do(req)
	if err != nil {
		return pkg(scrcpyFix)
	}
	defer resp.Body.Close()
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	// only move to releases whose flags we know (v3+ has --new-display)
	if resp.StatusCode != 200 || decodeJSON(resp.Body, &rel) != nil || !strings.HasPrefix(rel.Tag, "v") || rel.Tag < "v3" {
		return pkg(scrcpyFix)
	}
	p := pkg(rel.Tag)
	for _, a := range rel.Assets {
		if a.Name == p.Archive {
			p.Size = a.Size
			p.SHA256 = strings.TrimPrefix(a.Digest, "sha256:")
			return p
		}
	}
	return pkg(scrcpyFix)
}
