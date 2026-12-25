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

// runTray runs the app. With setUp, it gets what is missing without asking first.
func runTray(setUp bool) {
	if !claimSingleInstance() {
		return
	}
	dir := dataDir()
	logs, err := openLog(dir, appName+".log")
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
	server := &webServer{}
	windowsOf := &pages{dir: dir, url: server.url}
	events := make(chan event, 16)
	var setup *installer
	// Until the app can work, the setup is the only window there is.
	settingUp := func() bool {
		_, running := setup.Status()
		return running || !setup.Ready()
	}
	// People open the app mostly to find something they said.
	showApp := func() {
		if settingUp() {
			windowsOf.open("setup")
		} else {
			windowsOf.openHistoryToCopy()
		}
	}
	showSettings := func() {
		if settingUp() {
			windowsOf.open("setup")
		} else {
			windowsOf.open("settings")
		}
	}
	keys := newHotkeys(events, func(active windowRef) {
		if settingUp() {
			windowsOf.open("setup")
		} else {
			windowsOf.toggleHistory(active)
		}
	})
	set := &settings{cfg: cfg, apply: keys.Apply}
	past := newHistory(set.Get)
	if err := past.importOld(filepath.Join(dir, "history.jsonl")); err != nil {
		log.Printf("old history: %v", err)
	}
	screenBar := newBar(func(e event) { events <- e })
	silence := newMuter(dir)
	silence.Recover()
	eng := newEngine(set.Get, logs)
	setup = newInstaller(allParts(set.Get))
	setup.stopFile = filepath.Join(modelDir(dir), "stopped")
	play := func(s sound) {
		if set.Get().Sounds {
			playSound(s)
		}
	}
	*server = webServer{
		settings: set, history: past, setup: setup, microphones: microphones, listen: microphoneLevel,
		capture: captureChord, copyText: copyText,
		chooseFolder: chooseFolder, openFolder: openFolder,
		pasteTarget: windowsOf.targetTitle, closePage: windowsOf.closePage,
		openSettings: showSettings, autostart: autostart, setAutostart: setAutostart,
		leaveSetup: func() { windowsOf.leaveSetup(setup.Complete()) }, quit: systray.Quit,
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
		quiet: func(on bool) {
			switch cfg := set.Get(); {
			case !on:
				silence.Stop()
			case cfg.MuteOthers && cfg.Sounds:
				silence.Start(soundLength(soundStart))
			case cfg.MuteOthers:
				silence.Start(0)
			}
		},
		remember: func(text string) {
			now := time.Now()
			go func() { // a slow network drive must not hold up pasting
				if err := past.Add(text, now); err != nil {
					log.Printf("history: %v", err)
				}
			}()
		},
	}

	systray.Run(func() {
		status := systray.AddMenuItem("", "")
		status.Disable()
		startItem := systray.AddMenuItem("", "")
		stopItem := systray.AddMenuItem("", "")
		cancelItem := systray.AddMenuItem("", "")
		systray.AddSeparator()
		openSetup := systray.AddMenuItem("Setup", "")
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
			for item, title := range map[*systray.MenuItem]string{
				startItem: actionText(cfg, keyStart, now), stopItem: actionText(cfg, keyStop, now), cancelItem: actionText(cfg, keyCancel, now),
			} {
				item.SetTitle(title)
			}
			ready := setup.Ready()
			showItem(startItem, ready && now != stateRecording)
			showItem(stopItem, now == stateRecording)
			showItem(cancelItem, now != stateIdle)
			view := cfg.barView(now)
			view.Show = view.Show && ready
			screenBar.Update(view)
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
		listenCommands(showApp, showSettings, systray.Quit)
		systray.SetOnTapped(func() { go showApp() })
		keysError := keys.Apply(cfg)
		if keysError != nil {
			log.Printf("shortcuts: %v", keysError)
		}
		var once sync.Once
		getReady := func() {
			openSetup.Hide()
			openHistory.Show()
			openSettings.Show()
			a.setState(stateIdle, errorText(keysError))
			if keysError != nil {
				go func() {
					windowsOf.open("settings")
					showError(keysError.Error() + ".\n\nChoose another shortcut in the settings.")
				}()
			}
			if err := load(); err != nil {
				log.Printf("load model: %v", err)
				showError("The speech model could not be loaded:\n" + err.Error())
			}
		}
		if setup.Ready() {
			go once.Do(getReady)
		} else {
			openHistory.Hide()
			openSettings.Hide()
			a.setState(stateIdle, errNotSetUp.Error())
		}
		setup.finished = func() {
			if !windowsOf.isOpen("setup") { // the user closed it, and doesn't know how it went
				windowsOf.open("setup")
			}
			if setup.Ready() {
				once.Do(getReady)
			}
		}
		if !setup.Complete() && (setUp || setup.interrupted()) {
			setup.Start()
		}
		if !setup.Complete() {
			go windowsOf.open("setup")
		}
		go a.run(events)
		// The menu took the focus. The text belongs where it was before.
		fromMenu := func(e event) {
			screenBar.returnFocus()
			events <- e
		}
		go func() {
			for {
				select {
				case <-startItem.ClickedCh:
					fromMenu(keyStart)
				case <-stopItem.ClickedCh:
					fromMenu(keyStop)
				case <-cancelItem.ClickedCh:
					fromMenu(keyCancel)
				case <-openSetup.ClickedCh:
					windowsOf.open("setup")
				case <-openHistory.ClickedCh:
					windowsOf.openHistoryToCopy()
				case <-openSettings.ClickedCh:
					showSettings()
				case <-openLog.ClickedCh:
					openLogFile(filepath.Join(dir, appName+".log"))
				case <-quit.ClickedCh:
					systray.Quit()
					return
				}
			}
		}()
	}, func() {
		silence.Stop()
		screenBar.Close()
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

func showItem(item *systray.MenuItem, show bool) {
	if show {
		item.Show()
	} else {
		item.Hide()
	}
}

// actionText is a menu entry with its shortcut.
func actionText(cfg Config, e event, now state) string {
	text, key := "Start dictation", cfg.Hotkey
	switch e {
	case keyStop:
		text = "Stop dictation"
		if cfg.Mode == "start_stop" {
			key = cfg.StopKey
		}
	case keyCancel:
		if now == stateWorking {
			return "Cancel transcription" // the key works only while recording
		}
		text, key = "Cancel dictation", cfg.CancelKey
	}
	c, err := parseChord(key)
	if err != nil || cfg.Mode == "hold" && e != keyCancel { // no key, or not one to press just once
		return text
	}
	return text + " (" + c.label() + ")"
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
