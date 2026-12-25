package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"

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
	key, err := parseChord(cfg.Hotkey)
	if err != nil {
		showError(err.Error())
		return
	}
	events := make(chan event, 16)
	if err := listenHotkey(key, events); err != nil {
		showError(fmt.Sprintf("The shortcut %s can't be used: %v\n\nAnother program probably has it. Change \"hotkey\" in\n%s",
			cfg.Hotkey, err, configPath(dir)))
		return
	}

	eng := newEngine(cfg, logs)
	a := &app{
		mode:        cfg.Mode,
		appendSpace: cfg.AppendSpace,
		preload:     eng.Preload,
		transcribe:  eng.Transcribe,
		record:      func() (recording, error) { return startRecording(cfg.Microphone) },
		copyText:    clipboard.WriteAll,
		play:        func(sound) {},
	}
	if cfg.Sounds {
		a.play = playSound
	}
	if cfg.Paste != "none" {
		keys, err := parseChord(cfg.Paste)
		if err != nil {
			showError(err.Error())
			return
		}
		a.paste = func() error { return sendChord(keys) }
	}

	systray.Run(func() {
		status := systray.AddMenuItem("", "")
		status.Disable()
		systray.AddSeparator()
		openConfig := systray.AddMenuItem("Edit settings", "Restart voice2text to apply changes")
		openLogFile := systray.AddMenuItem("Open log", "")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "")

		verb := "Hold"
		if cfg.Mode == "toggle" {
			verb = "Press"
		}
		a.setState = func(s state, problem string) {
			text := fmt.Sprintf("%s %s and speak", verb, cfg.Hotkey)
			switch {
			case s == stateRecording:
				text = "Recording"
			case s == stateWorking:
				text = "Transcribing"
			case problem != "":
				text = problem
			}
			systray.SetIcon(trayIcons[s])
			systray.SetTooltip(truncate("voice2text: "+text, 120))
			status.SetTitle(truncate(text, 120))
		}
		a.setState(stateIdle, "")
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
				case <-openConfig.ClickedCh:
					openInNotepad(configPath(dir))
				case <-openLogFile.ClickedCh:
					openInNotepad(filepath.Join(dir, appName+".log"))
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}, eng.Unload)
}

func openInNotepad(path string) {
	cmd := exec.Command("notepad.exe", path)
	if err := cmd.Start(); err != nil {
		log.Printf("open %s: %v", path, err)
		return
	}
	go cmd.Wait()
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
