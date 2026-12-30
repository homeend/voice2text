# voice2text

Press a key, speak, press it again. The text is pasted into the window you're in and stays in
the clipboard. Everything runs on your own computer.
Works on Windows and on Ubuntu.

## Set up on Windows

Download [voice2text.exe](https://github.com/homeend/voice2text/releases/latest/download/voice2text.exe),
and start it. It asks which shortcuts you want, installs itself for your user (no administrator
rights needed), and downloads the speech model (2.4 GB, once). You can cancel the download and
continue later. On an up-to-date Windows 11 it can also ask Windows to pin it to the taskbar.

To update, download the new version and start it: it finds the installed one and offers to update
it. Settings, history and model stay. The settings show which version you have.

Windows may warn about an unknown publisher, because the program is not signed: choose
**More info**, then **Run anyway**.

To remove it, use **Installed apps** in the Windows settings. It asks whether to delete your
settings, history and model too. [remove.cmd](windows/remove.cmd) also removes copies from before
version 0.1.3, which had no installer.

## Set up on Ubuntu

For Ubuntu 22.04 or newer on a 64-bit Intel or AMD computer:

    curl -L https://github.com/homeend/voice2text/releases/latest/download/voice2text-linux.tar.gz | tar xz
    bash voice2text-linux/install.sh

It asks for your password to install packages and to allow pasting, and downloads the speech
model (2.4 GB, once). You can also just start `voice2text-linux/voice2text`: it opens a window
that does the same, but doesn't add the app to your programs.

To update, or to repair a setup that failed, run the same two lines again. Your settings, history
and the speech model stay.

If something doesn't work, run `~/.local/bin/voice2text check`. It tells you what's missing.
To remove the program, run `bash voice2text-linux/install.sh --uninstall`. To delete the settings,
history and model too, run [remove.sh](linux/remove.sh).

What's different from Windows:

- The keys use Super, which is the Windows key: Super+F9 starts and stops, Super+F8 opens the
  history, and **Super+F11** cancels, because Ubuntu can't lend out Esc only while recording.
- There is no hold mode, because Ubuntu's shortcuts don't report when you let go.
- It pastes with Shift+Insert, which works in terminals too. For that, the text also replaces
  what the middle mouse button pastes.
- The app puts its shortcuts into Ubuntu's keyboard settings and removes them when you quit. On
  desktops other than GNOME, add shortcuts by hand that run `voice2text record`, `stop`,
  `cancel` and `history`.
- To paste, it creates a virtual keyboard. The installer allows this for whoever is logged in at
  the computer, so other programs you run could do the same.
- Settings, history, log and models are in `~/.local/share/voice2text`.

## Use

| Key | What it does |
|---|---|
| **Win+F9** | Starts recording. Press it again to stop and paste the text |
| **Esc** | While recording: throws the recording away |
| **Win+F8** | Opens the history |

The icon near the clock shows what's happening: white on red is ready, red on white is recording,
and white on blue is transcribing. If something goes wrong, you hear a low tone, and for a minute
hovering over the icon tells you why. A recording stops by itself after 5 minutes.

**Without the keyboard:** a small button at the bottom of the screen starts a dictation when you
click it. While you speak, it shows a red dot with buttons to stop and to cancel; while it
transcribes, blue dots and a button to cancel. The window you type in stays active, so the text goes there.
In the settings you can move the button to another edge or a corner, show it only while
dictating, or turn it off. It stays out of the way of full-screen programs until you dictate.
The menu of the icon near the clock has the same actions.

**History:** type to search, use the arrows to choose, and press Enter to paste into the window
you came from. Ctrl+C only copies. You can also select part of a text with the mouse. New texts
show up by themselves.

Every dictation is a file of its own. In the settings you choose the folder, the type and the
names:

- **Obsidian:** choose a folder in your vault and the type Markdown. The notes have the date and
  the computer as properties. You can rename and edit them in Obsidian; the history shows the
  changes. The app leaves all other notes alone.
- **Several computers:** let them share a folder, for example with Obsidian Sync, Syncthing,
  OneDrive or a network drive. The app doesn't sync by itself. File names contain the date, the
  time, the computer's name and a short code that is different on every computer, such as
  `2026-12-25 22.15.03 HOME-PC-a3f9c1.md`, so they never clash. The history shows the texts from
  all computers.
- **Deleting** a text in the history deletes its file, so with syncing it goes away everywhere.
  **Delete all** and the setting **Keep** only delete files of the computer you're on.
- If the folder can't be reached, new texts wait next to the settings and move there later.

**Other sound** is muted while you record and comes back when you stop. You can turn that off in the
settings.

**Opening the app** shows the history: click the icon near the clock, or start voice2text again from the Start
menu, the desktop or the taskbar. **Settings** is at the top of that window, and in the menu you get
by right-clicking the icon.

**Settings:** you can change every key, use separate keys for start and stop,
hold a key instead, choose and test the microphone, start the app when you log in, and more. Changes apply right away.

## Good to know

- Windows doesn't let normal programs paste into ones running as administrator. The text is
  still in the clipboard.
- Pasting replaces what was in the clipboard.
- On Windows, the program is in `%LOCALAPPDATA%\Programs\voice2text`, and settings, history, log
  and models are in `%LOCALAPPDATA%\voice2text`. The history is plain text
  that is not encrypted. The log has no dictated text.
- On Windows, the settings and history windows use Microsoft Edge, or your default browser
  without it. They talk only to the app on this computer.

## Command line

    voice2text install                (Windows: installs or updates without asking)
    voice2text uninstall              (Windows: --quiet asks nothing and keeps your data, --data deletes it too)
    voice2text start                  (runs without installing, and gets what is missing)
    voice2text setup                  (gets what is missing, without a window)
    voice2text version
    voice2text mics
    voice2text transcribe file.wav    (16 kHz, mono, 16-bit)
    voice2text check                  (Ubuntu only)

## Build it yourself

You need Go, but no C compiler. On Windows, `setup.ps1` builds `dist\voice2text.exe` and
installs it. `build.ps1 -System linux` builds the Linux package.

GitHub builds and tests every change, then sets both downloads up on empty computers and
transcribes a sentence there. To publish a new version:

    git tag v1.2.3
    git push origin v1.2.3

## How it works

The app starts itself a second time as a worker, which loads
[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) (MIT). The engine is part of
the program file and is unpacked next to the settings on the first start. If the engine runs out
of GPU memory and crashes, only the worker dies, and the same recording is retried on the CPU.

| File | What it does |
|---|---|
| `app.go` | Turns key presses into recordings, and recordings into pasted text |
| `engine.go` | Starts, replaces and stops the worker |
| `setup.go`, `setup_*.go` | Unpacks the engine and installs what a new computer lacks |
| `install_windows.go` | Installs, updates and uninstalls on Windows |
| `pin_windows.go` | Asks Windows to pin the app to the taskbar |
| `bar.go`, `bar_*` | The button on the screen |
| `worker.go` | Calls the engine: finds speech, splits long recordings, transcribes |
| `history.go`, `note.go` | Stores past transcriptions as files, and names them |
| `web.go`, `ui/` | The settings and history windows |
| `*_windows.go`, `*_linux.go` | Shortcuts, microphone, pasting, sounds, windows and tray icon |

Tests: `go test .` For the ones that use the real keyboard and microphone, see `desktop_windows_test.go`.

## Licence

[MIT](LICENSE). The speech model is downloaded separately and has its own licence (Apache 2.0).
