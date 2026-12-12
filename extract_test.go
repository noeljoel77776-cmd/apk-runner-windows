package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func makeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
}

func TestExtractStripsTopFolder(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "a.zip")
	makeZip(t, z, map[string]string{"emulator/": "", "emulator/emulator.exe": "x", "emulator/lib/a.dll": "y"})
	target := filepath.Join(dir, "sdk", "emulator")
	if err := extractInto(z, target, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"emulator.exe", "lib/a.dll"} {
		if _, err := os.Stat(filepath.Join(target, p)); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	if _, err := os.Stat(target + ".unpacking"); err == nil {
		t.Error("temp folder left behind")
	}
}

func TestExtractKeepsRootFiles(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "b.zip")
	makeZip(t, z, map[string]string{"readme.txt": "r", "bin/tool": "t"})
	target := filepath.Join(dir, "out")
	if err := extractInto(z, target, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"readme.txt", "bin/tool"} {
		if _, err := os.Stat(filepath.Join(target, p)); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "evil.zip")
	makeZip(t, z, map[string]string{"../evil.txt": "x", "ok.txt": "y"})
	if err := extractInto(z, filepath.Join(dir, "out"), nil); err == nil {
		t.Fatal("expected an error for ../ paths")
	}
}

// Optional: a real release archive, e.g. SCRCPY_ZIP=scrcpy-win64-v5.0.1.zip
func TestExtractRealArchive(t *testing.T) {
	src := os.Getenv("SCRCPY_ZIP")
	if src == "" {
		t.Skip("SCRCPY_ZIP not set")
	}
	target := filepath.Join(t.TempDir(), "scrcpy")
	if err := extractInto(src, target, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "scrcpy.exe")); err != nil {
		t.Fatal("scrcpy.exe not at the top of the folder")
	}
}
