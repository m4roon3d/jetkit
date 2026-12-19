<p align="center"><img src="assets/jetkit.png" width="96" alt=""></p>

# Jetkit

Make Windows 10/11 feel fast again. Jetkit is one small `.exe` with nothing to install. It opens in its own window.

| Tab | What it does |
|---|---|
| **Why is it slow?** | Measures CPU, memory, disk and every running app for 1.5 seconds, then tells you in plain words what's slowing the PC down: Defender scans, search indexing, Windows Update, browsers, WSL/Docker memory, low disk space, a long uptime, power saver and more. It can keep checking every 5 seconds. |
| **Startup** | Every app that starts at sign-in, every non-Microsoft service that starts automatically, and every non-Microsoft scheduled task. Each one shows how much memory and CPU it's using right now. Turn any of them off or on with a switch. |
| **Tuning** | 12 Windows settings, each with an on/off status and a plain explanation. They cover the power plan, animations, transparency, menu delay, background Store apps, the startup-app delay, Game Bar recording, Widgets, tips and ads, telemetry, web results in Start search, and search indexing. *Select recommended*, then *Apply*. |
| **Health** | A score out of 100, plus the things no setting can fix: HDD or SSD, disk health, wear and temperature, free space, TRIM, RAM size and channels, a pending restart, uptime, graphics driver age, Windows version and the page file. |

## Run it

1. Download the latest zip from [Releases](../../releases), or from the artifact of the latest Actions run. Unzip it and run `Jetkit.exe`.
2. If Windows says *"Windows protected your PC"*, click **More info**, then **Run anyway**. The exe isn't code-signed yet.
3. Some items are marked **admin**. To change those, click **Restart as administrator** at the top.

Jetkit uses the Microsoft Edge WebView2 runtime, which is built into Windows 10 and 11. If it's missing, Jetkit opens in your browser instead.

## Safety and undo

- Nothing changes until you click **Apply** or flip a switch. Tuning asks you to confirm and lists any trade-offs first.
- Before Jetkit changes anything, it saves the original value to `%LOCALAPPDATA%\Jetkit\undo.json`. **Undo selected** or **Undo all changes** puts back exactly what was there before. That includes deleting a value that didn't exist before.
- Startup apps are turned off the same way Task Manager does it. Nothing is deleted, and they also show as disabled in Task Manager.
- Services are switched from *Automatic* to *Manual*, never deleted. Windows still starts a Manual service when something needs it.
- Jetkit warns before you switch off security, VPN or hardware-driver software. Microsoft's own services aren't listed in Startup at all.
- **Create restore point** in Tuning makes a Windows restore point before you change anything. This needs administrator.
- Jetkit doesn't include registry "cleaners", "RAM boosters" or network "optimisers". They make Windows feel faster without actually doing anything.

## Build

Requires Go 1.24+.

```sh
go mod tidy
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o Jetkit.exe .
```

`-H windowsgui` hides the console window. Leave it out while you're debugging.

`go run .` on Linux or macOS opens the interface in a browser with **demo data**. It never touches the system, so you can work on the interface anywhere. Set `JETKIT_BROWSER=1` on Windows to use a browser tab instead of the window.

## Icon

The logo lives in `assets/` (`jetkit.svg` for large sizes, `jetkit-small.svg` for 16–32 px). `assets/jetkit.ico` and `jetkit.exe.manifest` are built into the exe through `rsrc_windows_amd64.syso` and `rsrc_windows_arm64.syso`. Go picks these up automatically. To regenerate them after changing the icon:

```sh
go install github.com/akavel/rsrc@latest
rsrc -arch amd64 -manifest jetkit.exe.manifest -ico assets/jetkit.ico -o rsrc_windows_amd64.syso
rsrc -arch arm64 -manifest jetkit.exe.manifest -ico assets/jetkit.ico -o rsrc_windows_arm64.syso
```

## How it's put together

- `main.go`: app start-up, the list of actions, and the undo store
- `app_windows.go`: the WebView2 window, administrator relaunch, PowerShell helper
- `perf_windows.go` + `snapshot.go`: process and CPU sampling (one `NtQuerySystemInformation` call), disk activity (PDH), and the "what we found" rules
- `startup_windows.go`: Run keys, startup folders, `StartupApproved` flags, services and scheduled tasks
- `tweaks_windows.go` + `sysutil_windows.go`: the tuning list, plus registry, service and power-plan changes with undo
- `health_windows.go` + `health.go`: system info and checks
- `mock_other.go`: demo backend for non-Windows builds
- `ui.html`: the whole interface

## CI

Every push builds x64 and ARM64 exes on `windows-latest` and runs `scripts/smoke-test.ps1`. The test calls every read-only action. It also applies two per-user tweaks and checks that Undo restores the original values, including a value that didn't exist before. Pushing a tag such as `v0.1.0` publishes a GitHub Release.
