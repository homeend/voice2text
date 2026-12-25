package main

import (
	"bytes"
	"encoding/binary"
	"log"
	"os/exec"
	"path/filepath"
	"sync"
	"unsafe"

	"fyne.io/systray"
	"github.com/atotto/clipboard"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func runTray() {
	if !claimSingleInstance() {
		showError("voice2text is already running. Look for its round icon near the clock.")
		return
	}
	dir := dataDir()
	logs, err := openLog(dir)
	if err != nil {
		showError(err.Error())
		return
	}
	defer logs.Close()
	cfg, err := loadConfig(dir)
	if err != nil {
		showError(err.Error())
		return
	}
	events := make(chan event, 16)
	keys := newHotkeys(events)
	set := &settings{cfg: cfg, apply: keys.Apply}
	eng := newEngine(set.Get, logs)
	server := &settingsServer{settings: set, microphones: microphones, capture: captureChord}
	url, err := server.listen()
	if err != nil {
		showError(err.Error())
		return
	}

	a := &app{
		cfg:          set.Get,
		preload:      eng.Preload,
		transcribe:   eng.Transcribe,
		record:       startRecording,
		setRecording: keys.SetRecording,
		copyText:     clipboard.WriteAll,
		paste:        pasteWith,
		play: func(s sound) {
			if set.Get().Sounds {
				playSound(s)
			}
		},
	}

	systray.Run(func() {
		status := systray.AddMenuItem("", "")
		status.Disable()
		systray.AddSeparator()
		openSettings := systray.AddMenuItem("Settings", "")
		openLogFile := systray.AddMenuItem("Open log", "")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "")

		var mu sync.Mutex
		var now state
		var problem string
		refresh := func(cfg Config) { // needs mu
			text := statusText(cfg, now, problem)
			systray.SetIcon(trayIcons[now])
			systray.SetTooltip(truncate("voice2text: "+text, 120))
			status.SetTitle(truncate(text, 120))
		}
		a.setState = func(s state, p string) {
			cfg := set.Get()
			mu.Lock()
			defer mu.Unlock()
			now, problem = s, p
			refresh(cfg)
		}
		set.onChange = func(cfg Config) {
			mu.Lock()
			defer mu.Unlock()
			refresh(cfg)
			go eng.Refresh()
		}
		a.setState(stateIdle, "")

		systray.SetOnTapped(func() { go openSettingsWindow(url, dir) })
		if err := keys.Apply(cfg); err != nil {
			a.setState(stateIdle, err.Error())
			log.Printf("shortcuts: %v", err)
			go func() {
				openSettingsWindow(url, dir)
				showError(err.Error() + ".\n\nChoose another shortcut in the settings.")
			}()
		}
		go func() {
			if err := eng.Preload(); err != nil {
				log.Printf("load model: %v", err)
				showError("The speech model could not be loaded:\n" + err.Error())
			}
		}()
		go a.run(events)
		go func() {
			for {
				select {
				case <-openSettings.ClickedCh:
					openSettingsWindow(url, dir)
				case <-openLogFile.ClickedCh:
					startProgram("notepad.exe", filepath.Join(dir, appName+".log"))
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}, func() {
		closeSettingsWindow()
		eng.Unload()
	})
}

func statusText(cfg Config, s state, problem string) string {
	name := func(key string) string {
		c, err := parseChord(key)
		if err != nil {
			return ""
		}
		return c.label()
	}
	switch {
	case s == stateRecording:
		text := "Recording"
		switch cfg.Mode {
		case "toggle":
			text += ", " + name(cfg.Hotkey) + " to stop"
		case "start_stop":
			text += ", " + name(cfg.StopKey) + " to stop"
		}
		if cancel := name(cfg.CancelKey); cancel != "" {
			text += ", " + cancel + " to cancel"
		}
		return text
	case s == stateWorking:
		return "Transcribing"
	case problem != "":
		return problem
	case cfg.Mode == "hold":
		return "Hold " + name(cfg.Hotkey) + " and speak"
	}
	return "Press " + name(cfg.Hotkey) + " to start"
}

func pasteWith(keys string) error {
	c, err := parseChord(keys)
	if err != nil {
		return err
	}
	return sendChord(c)
}

func settingsWindow() windows.HWND {
	title, err := windows.UTF16PtrFromString(settingsTitle)
	if err != nil {
		return 0
	}
	h, _, _ := user32.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(title)))
	return windows.HWND(h)
}

// openSettingsWindow shows the settings page in an Edge window without browser controls, or
// in the default browser if Edge is missing.
func openSettingsWindow(url, dir string) {
	if h := settingsWindow(); h != 0 {
		const restore = 9
		user32.NewProc("ShowWindow").Call(uintptr(h), restore)
		user32.NewProc("SetForegroundWindow").Call(uintptr(h))
		return
	}
	const appPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, appPath, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if edge, _, err := k.GetStringValue(""); err == nil && startProgram(edge, "--app="+url,
			"--user-data-dir="+filepath.Join(dir, "settings-window"), "--window-size=660,900",
			"--no-first-run", "--no-default-browser-check") {
			return
		}
	}
	startProgram("rundll32.exe", "url.dll,FileProtocolHandler", url)
}

func closeSettingsWindow() {
	if h := settingsWindow(); h != 0 {
		const wmClose = 0x10
		user32.NewProc("PostMessageW").Call(uintptr(h), wmClose, 0, 0)
	}
}

func startProgram(name string, args ...string) bool {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		log.Printf("start %s: %v", name, err)
		return false
	}
	go cmd.Wait()
	return true
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

var trayIcons = map[state][]byte{
	stateIdle:      circleIcon(0x8A, 0x93, 0x9E), // grey
	stateRecording: circleIcon(0xE5, 0x3E, 0x3E), // red
	stateWorking:   circleIcon(0x3B, 0x82, 0xF6), // blue
}

// circleIcon draws a filled circle as a 32x32 .ico file.
func circleIcon(r, g, b byte) []byte {
	const n = 32
	var pixels bytes.Buffer
	for y := range n {
		for x := range n {
			dx, dy := 2*x-n+1, 2*y-n+1
			alpha := byte(0)
			if dx*dx+dy*dy <= 27*27 {
				alpha = 0xFF
			}
			pixels.Write([]byte{b, g, r, alpha})
		}
	}
	pixels.Write(make([]byte, n*n/8)) // the old-style mask, unused with alpha

	var ico bytes.Buffer
	put := func(v any) { _ = binary.Write(&ico, binary.LittleEndian, v) }
	put([]uint16{0, 1, 1})                       // header: one icon
	put([]byte{n, n, 0, 0})                      // size
	put([]uint16{1, 32})                         // planes, bits per pixel
	put([]uint32{uint32(40 + pixels.Len()), 22}) // data length and offset
	put([]uint32{40, n, 2 * n})                  // bitmap header; height covers image and mask
	put([]uint16{1, 32})
	put(make([]uint32, 6))
	ico.Write(pixels.Bytes())
	return ico.Bytes()
}
