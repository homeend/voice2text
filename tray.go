package main

import (
	"errors"
	"log"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/systray"
)

var errNotSetUp = errors.New("Finish the setup first")

func runTray() {
	if !claimSingleInstance() {
		return
	}
	dir := dataDir()
	logs, err := openLog(dir)
	if err != nil {
		showError(err.Error())
		return
	}
	defer logs.Close()
	log.Printf("voice2text %s", version)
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
	setup := newInstaller(allParts(set.Get))
	play := func(s sound) {
		if set.Get().Sounds {
			playSound(s)
		}
	}
	*server = webServer{
		settings: set, history: past, setup: setup, microphones: microphones, listen: microphoneLevel,
		capture: captureChord, copyText: copyText,
		pasteTarget: windowsOf.targetTitle, closePage: windowsOf.closePage,
		leaveSetup: func() { windowsOf.leaveSetup(setup.Complete()) },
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

	load := func() error {
		if !setup.Ready() {
			return errNotSetUp
		}
		return eng.Preload()
	}
	a := &app{
		cfg:        set.Get,
		preload:    load,
		transcribe: eng.Transcribe,
		record: func(microphone string) (recorder, error) {
			if !setup.Ready() {
				go windowsOf.open("setup")
				return nil, errNotSetUp
			}
			return startRecording(microphone)
		},
		setRecording: keys.SetRecording,
		copyText:     copyText,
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
		openLog := systray.AddMenuItem("Open log", "")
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
			if p != "" && p != problem {
				showProblem(p)
			}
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

		listenCommands(func() { windowsOf.open("settings") }, systray.Quit)
		systray.SetOnTapped(func() { go windowsOf.open("settings") })
		if err := keys.Apply(cfg); err != nil {
			a.setState(stateIdle, err.Error())
			log.Printf("shortcuts: %v", err)
			go func() {
				windowsOf.open("settings")
				showError(err.Error() + ".\n\nChoose another shortcut in the settings.")
			}()
		}
		loadFirst := func() {
			if err := load(); err != nil {
				log.Printf("load model: %v", err)
				showError("The speech model could not be loaded:\n" + err.Error())
			}
		}
		readyBefore := setup.Ready()
		if readyBefore {
			go loadFirst()
		} else {
			a.setState(stateIdle, errNotSetUp.Error())
		}
		setup.finished = func() {
			if !windowsOf.isOpen("setup") { // the user closed it, and doesn't know how it went
				windowsOf.open("setup")
			}
			if !readyBefore && setup.Ready() {
				a.setState(stateIdle, "")
				loadFirst()
			}
		}
		if !setup.Complete() {
			go windowsOf.open("setup")
		}
		go a.run(events)
		go func() {
			for {
				select {
				case <-openHistory.ClickedCh:
					windowsOf.openHistoryToCopy()
				case <-openSettings.ClickedCh:
					windowsOf.open("settings")
				case <-openLog.ClickedCh:
					openLogFile(filepath.Join(dir, appName+".log"))
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}, func() {
		keys.Release()
		windowsOf.closePage("settings")
		windowsOf.closePage("history")
		windowsOf.closePage("setup")
		eng.Unload()
	})
}

// leaveSetup opens the settings. When the setup is complete, its window makes room for them.
func (p *pages) leaveSetup(complete bool) {
	p.open("settings")
	// Edge must not lose its last window while it opens the next one.
	for range 50 {
		if p.isOpen("settings") {
			if complete {
				p.closePage("setup")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func pasteWith(keys string) error {
	c, err := parseChord(keys)
	if err != nil {
		return err
	}
	return sendChord(c)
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

// microphoneLevel records for a moment and returns the peak level. The sound is not kept.
func microphoneLevel(microphone string) (float64, error) {
	r, err := startRecording(microphone)
	if err != nil {
		return 0, err
	}
	time.Sleep(2500 * time.Millisecond)
	return peak(r.Stop()), nil
}
