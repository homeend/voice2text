# voice2text

Press a key, speak, press it again. The text is pasted into the window you're in and stays in
the clipboard. Everything runs on your own computer. Windows only for now.

## Set up

You need Go, but no C compiler.

    powershell -ExecutionPolicy Bypass -File setup.ps1

This builds `dist\voice2text.exe` and gets the speech engine and models (2.2 GB, reused from
T3 Code if you have it). Then start `dist\voice2text.exe`.

To start it with Windows, press Win+R, open `shell:startup` and put a shortcut to it there.

## Use

| Key | What it does |
|---|---|
| **Win+F9** | Starts recording. Press it again to stop and paste the text |
| **Esc** | While recording: throws the recording away |
| **Win+F8** | Opens the history |

The round icon near the clock shows what's happening: grey is ready, red is recording, blue is
transcribing. If something goes wrong, you hear a low tone, and hovering over the icon tells you
why. A recording stops by itself after 5 minutes.

**History:** type to search, use the arrows to choose, and press Enter to paste into the window
you came from. Ctrl+C only copies. You can also select part of a text with the mouse.

**Settings:** click the icon. You can change every key, use separate keys for start and stop,
hold a key instead, choose and test the microphone, and more. Changes apply right away.

## Good to know

- Windows doesn't let normal programs paste into ones running as administrator. The text is
  still in the clipboard.
- Pasting replaces what was in the clipboard.
- Settings, history, log and models are in `%LOCALAPPDATA%\voice2text`. The history is plain text
  that is not encrypted. The log has no dictated text.
- The windows use Microsoft Edge, or your default browser without it. They talk only to the app
  on this computer.

## Command line

    voice2text mics
    voice2text transcribe file.wav    (16 kHz, mono, 16-bit)

## How it works

The app starts itself a second time as a worker, which loads
[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) (MIT). If the engine runs out
of GPU memory and crashes, only the worker dies, and the same recording is retried on the CPU.

| File | What it does |
|---|---|
| `app.go` | Turns key presses into recordings, and recordings into pasted text |
| `engine.go` | Starts, replaces and stops the worker |
| `worker.go` | Calls the engine: finds speech, splits long recordings, transcribes |
| `history.go` | Stores past transcriptions |
| `web.go`, `ui/` | The settings and history windows |
| `*_windows.go` | Shortcuts, microphone, pasting, sounds, windows and tray icon |

Tests: `go test .` For the ones that use the real keyboard and microphone, see `desktop_windows_test.go`.
