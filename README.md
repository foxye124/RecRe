# RecRe

Records your mouse (movement, all buttons, scroll wheel) and keyboard, then
replays it. Dark interface, Windows 10 and 11 (64-bit), one portable .exe.

## Use

1. Run `RecRe.exe`. It is not code-signed, so Windows SmartScreen may
   warn you: click **More info**, then **Run anyway**.
2. Press **F8**, do the actions, press **F8** again.
3. Press **F9** to replay. Press **F9** again to stop at any time.

| Control | What it does |
|---|---|
| Record start / stop | Hotkey, default F8. Click it, then press a new key or Ctrl/Shift/Alt combination (Esc cancels). |
| Play start / stop | Hotkey, default F9. Changed the same way. |
| Repeat | Number of loops. Go below 1 for ∞ (until you stop it). |
| Speed | 0.1× to 100×. **−** / **+** jump between common values. Click the value to type one such as 1.23 (Enter applies, Esc cancels), or scroll over it to change by 0.01. Very high speeds can make programs miss input. |
| Open / Save / Clear | Keep macros as `.mrec` files. |

Hotkeys work in any window. While the program is running, the two hotkeys are
reserved for it and are not passed on to other programs.

## Good to know

* **Pauses are replayed.** To wait between loops, wait before you stop recording.
* **Positions are screen pixels.** Keep target windows where they were, with the
  same resolution and scaling.
* **Keep RecRe out of the way** so replayed clicks don't land on it.
* **Administrator programs** ignore input from normal ones. To automate one,
  right-click the .exe and choose *Run as administrator*.
* **Games** with anti-cheat, or that read raw mouse movement, may ignore or ban
  macros. Check the game's rules first.
* **Antivirus** tools sometimes flag macro recorders, because they watch the
  keyboard. This one has no network code; you can read the source and build it.
* A saved macro contains everything you typed while recording. Don't record
  passwords.

Settings are stored in `%APPDATA%\RecRe\settings.json`.

## Build from source

Install [Go](https://go.dev/dl/) 1.23 or newer, then double-click `build.bat`
(Windows) or run `./build.sh` (Linux/macOS). No third-party packages are needed.

| File | Contents |
|---|---|
| `core.go` | Macro model, playback timing, hotkeys, settings, file format |
| `ui.go` | Layout and drawing of the dark interface |
| `main_windows.go` | Window, buttons, file dialogs |
| `input_windows.go` | Keyboard/mouse capture and replay |
| `win_windows.go` | Windows API declarations |
| `core_test.go` | Tests (`go test`) |
| `assets/` | Icon, its generator script, manifest, resource script |
| `rsrc_windows_amd64.syso` | Compiled icon and manifest, picked up by `go build` |

To change the icon, replace `assets/icon.ico`, then from `assets/` run
`llvm-rc /FO app.res app.rc` and
`llvm-cvtres /MACHINE:X64 /OUT:../rsrc_windows_amd64.syso app.res`.
