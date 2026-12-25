package main

import (
	"bytes"
	"encoding/binary"
	"log"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/atotto/clipboard"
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
	past, err := openHistory(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		showError(err.Error())
		return
	}
	server := &webServer{}
	windowsOf := &pages{dir: dir, url: server.url}
	events := make(chan event, 16)
	keys := newHotkeys(events, windowsOf.toggleHistory)
	set := &settings{cfg: cfg, apply: keys.Apply}
	eng := newEngine(set.Get, logs)
	play := func(s sound) {
		if set.Get().Sounds {
			playSound(s)
		}
	}
	*server = webServer{
		settings: set, history: past, microphones: microphones, listen: microphoneLevel,
		capture: captureChord, copyText: clipboard.WriteAll,
		pasteTarget: windowsOf.targetTitle, closePage: closePage,
		pasteBack: func() {
			paste := set.Get().Paste
			if paste == "none" { // here the user did ask to paste
				paste = defaultConfig().Paste
			}
			if err := windowsOf.pasteBack(paste); err != nil {
				log.Printf("paste from history: %v", err)
				play(soundError)
			}
		},
	}
	if err := server.start(); err != nil {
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
		play:         play,
		remember: func(text string) {
			if err := past.Add(text, set.Get().HistoryLimit); err != nil {
				log.Printf("history: %v", err)
			}
		},
	}

	systray.Run(func() {
		status := systray.AddMenuItem("", "")
		status.Disable()
		systray.AddSeparator()
		openHistory := systray.AddMenuItem("History", "")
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

		systray.SetOnTapped(func() { go windowsOf.open("settings") })
		if err := keys.Apply(cfg); err != nil {
			a.setState(stateIdle, err.Error())
			log.Printf("shortcuts: %v", err)
			go func() {
				windowsOf.open("settings")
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
				case <-openHistory.ClickedCh:
					windowsOf.setTarget(0) // the last window was the taskbar
					windowsOf.open("history")
				case <-openSettings.ClickedCh:
					windowsOf.open("settings")
				case <-openLogFile.ClickedCh:
					startProgram("notepad.exe", filepath.Join(dir, appName+".log"))
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}, func() {
		closePage("settings")
		closePage("history")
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

// microphoneLevel records for a moment and returns the peak level. The sound is not kept.
func microphoneLevel(microphone string) (float64, error) {
	r, err := startRecording(microphone)
	if err != nil {
		return 0, err
	}
	time.Sleep(2500 * time.Millisecond)
	return peak(r.Stop()), nil
}
