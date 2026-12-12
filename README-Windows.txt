APK Runner for Windows
======================

Run Android apps (.apk / .xapk / .apks) on Windows 10 or 11, each in its own window.

FIRST TIME
1. Double-click APKRunner.exe.
   - Windows may say "Windows protected your PC" because the app isn't code-signed.
     Click "More info" -> "Run anyway".
   - APK Runner installs itself (Start menu + desktop shortcut) and opens.
2. Click "Set up Android". It downloads Android 15 with Google Play (about 2.3 GB,
   needs about 12 GB of free disk space). This happens only once.
3. If it says "Virtualization is off": click "Turn on Windows Hypervisor Platform",
   accept the admin prompt, then RESTART Windows. If it still fails, turn on
   virtualization (Intel VT-x / AMD-V / SVM) in your PC's BIOS settings.

INSTALLING APPS
- Drag an APK onto the APK Runner window, or click "choose a file".
- Or right-click an .apk file -> Open with -> APK Runner.
- Split apps (.xapk / .apks) are supported, including game data (OBB).

USING APPS
- Click "Open" on an app. It appears in its own window.
- "..." menu on an app:
    Landscape window     - for TV / video apps and games
    Open on the main Android screen - for the few apps that close right away
                           in their own window (APK Runner also switches this
                           on by itself when it notices a crash)
    Add desktop shortcut - start the app straight from the desktop
    Uninstall
- "Android screen" shows the whole Android phone: Google Play, Settings, etc.
- In an app window: right-click = Back, Alt+H = Home, Alt+F = full screen,
  Alt+Left/Right = rotate.

GOOD TO KNOW
- Android keeps running while any APK Runner window is open. When you close them
  all, Android stops after about 30 seconds to free memory (change in Settings).
- Settings (gear icon): Android memory, CPU cores, sharper 1080p windows.
- Needs: Windows 10/11 64-bit (Intel/AMD), 8 GB RAM or more recommended.
  Windows on ARM PCs are not supported (Google has no Android emulator for them).
- Everything is stored in %LOCALAPPDATA%\APKRunner.
- Remove it like any program: Settings -> Apps -> APK Runner -> Uninstall.
  This deletes Android and all the apps inside it.
- Problems? Settings -> "Open logs folder" and send the files in it.
