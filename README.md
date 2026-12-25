# voice2text

Hold a key, speak, let go. The text is pasted into the window you're in and stays in the
clipboard. Everything runs on your own computer. Windows only for now.

## Set up

You need Go, but no C compiler.

    powershell -ExecutionPolicy Bypass -File setup.ps1

This builds `dist\voice2text.exe` and gets the speech engine and models (2.2 GB, reused from
T3 Code if you have it). Then start `dist\voice2text.exe`.

To start it with Windows, press Win+R, open `shell:startup` and put a shortcut to it there.

## Use

Hold **Win+F9**, speak, and let go. The round icon near the clock shows what's happening:
grey is ready, red is recording, blue is transcribing. If something goes wrong, you hear a low
tone, and hovering over the icon tells you why.

A recording stops by itself after 5 minutes.

## Settings

Right-click the icon and choose **Edit settings**, then quit and start the app again.

| Setting | Values |
|---|---|
| `hotkey` | Such as `win+f9`, `ctrl+shift+d` or `pause`. Avoid `ctrl+alt`, which is AltGr on Polish keyboards |
| `mode` | `hold`, or `toggle` to press once to start and again to stop |
| `language` | `auto`, or a code such as `pl` or `en` |
| `microphone` | Part of a name from `voice2text mics`. Empty means the Windows default |
| `device` | `auto`, `gpu` or `cpu`. `auto` uses the CPU when Windows is short of memory |
| `paste` | `ctrl+v`, `ctrl+shift+v`, `shift+insert`, or `none` for clipboard only |
| `append_space` | Adds a space after the text, so dictations don't run together |
| `sounds` | `true` or `false` |
| `unload_after_minutes` | Frees the model's memory after this long unused. `0` keeps it loaded |
| `model` | A file in the `models` folder, or a full path |

The settings, log and models are in `%LOCALAPPDATA%\voice2text`. The log has no dictated text.

## Limits

- Windows doesn't let normal programs paste into ones running as administrator. The text is
  still in the clipboard.
- Pasting replaces what was in the clipboard.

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
| `*_windows.go` | Shortcut, microphone, pasting, sounds and tray icon |

Tests: `go test .` For the ones that use the real keyboard and microphone, see `desktop_test.go`.
