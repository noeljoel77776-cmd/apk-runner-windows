# APK Runner (Windows)

Windows version of the Mac "APK Runner" (Android emulator + scrcpy), rebuilt in Go so it
cross-compiles from macOS. One self-installing `APKRunner.exe`; the UI is an embedded web
page shown in an Edge `--app` window, served on `127.0.0.1` with a per-run token.

## How it works

| Piece | What it does |
|---|---|
| `setup.go`, `sdkrepo.go`, `download.go` | Reads Google's SDK index (dl.google.com, falls back to the redirector.gvt1.com mirror and to www.google.com front-ends when Google IPs are blocked). Downloads emulator, platform-tools, `system-images;android-35;google_apis_playstore;x86_64`, and scrcpy from GitHub. Resumable, stall watchdog, SHA-1/SHA-256 verified. Writes the AVD by hand (no Java/sdkmanager). |
| `android.go` | Headless emulator `-avd APKRunner -port 5584 -no-window` (serial `emulator-5584`), private adb server port 5038, boot wait, `-accel-check` → WHPX hint. |
| `apps.go`, `icon.go` | Install `.apk` (`adb install -r -d -g`) and bundles `.xapk/.apks` (`install-multiple` + OBB push). Name/version/icon read from the APK, including adaptive icons; apps from Google Play are probed by pulling `base.apk`. |
| `windows.go` | Each app = one scrcpy window on its own virtual display (`--new-display --start-app`). If the app crashes in the first 8 s it is reopened on the main display and that choice is saved (`mainScreen`). |
| `platform_windows.go` | Self-install to `%LOCALAPPDATA%\APKRunner\bin`, Start menu/Desktop shortcuts (PowerShell WScript.Shell), `.apk/.xapk/.apks` Open-with (HKCU), Apps & features uninstall entry, per-app desktop shortcuts (`--launch <pkg>`), Hypervisor Platform enable (elevated dism). |
| `server.go`, `ui/` | Local API + UI. `/api/events` (SSE) marks the window as open; the app quits (and stops Android) ~30 s after the window and all app windows close. |

CLI: `APKRunner.exe [--launch <pkg>] [--install <file>] [--no-ui] [--uninstall-self] [file.apk]`.
A second launch forwards to the running instance (`instance.json` holds port + token).

## Build

```
./build.sh --test --mac     # unit tests, dist/APKRunner.exe, dist/APKRunner-Windows.zip, Mac test build
```

## Test on the Mac

The same code runs on macOS (arm64 image, Chrome app window):

```
APKRUNNER_HOME=/tmp/apkhome ./build/apkrunner-mac            # opens the UI in Chrome
APKRUNNER_HOME=/tmp/apkhome APKRUNNER_NO_UI=1 ./build/apkrunner-mac   # API only
```

`APKRUNNER_PORTABLE=1` skips the Windows self-install. Wine 7.7 (GPTK) can run the exe for
install/registry/download checks but lacks `GetFileInformationByHandleEx`, so avoid
`os.ReadDir` in code paths you want to test there.

## Not done / limits

- The `.exe` has no embedded icon resource (shortcuts use a generated `.ico`); add one with
  go-winres if wanted. Not code-signed, so SmartScreen warns on first run.
- Windows on ARM is unsupported (no Windows arm64 emulator from Google).
- Not yet run on a real Windows PC; tested end-to-end on macOS and install/registry/download
  paths under Wine.
