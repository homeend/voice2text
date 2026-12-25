//go:build desktop && windows

// These tests use the real keyboard, clipboard and microphone. They open a small window for a
// few seconds and type only while that window is active, so leave the computer alone meanwhile.
//
//	go test -tags desktop -run Desktop -v .
package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/atotto/clipboard"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procPostThread       = user32.NewProc("PostThreadMessageW")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procSetFocus         = user32.NewProc("SetFocus")
	procAttachInput      = user32.NewProc("AttachThreadInput")
	procFormats          = user32.NewProc("CountClipboardFormats")
)

// openTextWindow shows an edit box and tries to make it the active window.
func openTextWindow(t *testing.T) windows.HWND {
	opened := make(chan windows.HWND)
	closed := make(chan struct{})
	var thread uint32
	go func() {
		defer close(closed)
		runtime.LockOSThread()
		thread = windows.GetCurrentThreadId()
		class, _ := windows.UTF16PtrFromString("EDIT")
		title, _ := windows.UTF16PtrFromString("")       // an edit box's title is its text
		const topmost, visibleOverlapped = 8, 0x10CF0080 // and scrolling, or the box refuses long text
		h, _, _ := procCreateWindow.Call(topmost, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
			visibleOverlapped, 200, 200, 700, 160, 0, 0, 0, 0)
		other, _ := windows.GetWindowThreadProcessId(windows.GetForegroundWindow(), nil)
		procAttachInput.Call(uintptr(thread), uintptr(other), 1)
		procSetForeground.Call(h)
		procSetFocus.Call(h)
		procAttachInput.Call(uintptr(thread), uintptr(other), 0)
		opened <- windows.HWND(h)
		var msg [64]byte
		for {
			r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				procDestroyWindow.Call(h)
				return
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	h := <-opened
	t.Cleanup(func() {
		const wmQuit = 0x12
		procPostThread.Call(uintptr(thread), wmQuit, 0, 0)
		<-closed
	})
	return h
}

func windowText(h windows.HWND) string {
	var buf [4096]uint16
	const wmGetText = 0x0D
	procSendMessage.Call(uintptr(h), wmGetText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	return windows.UTF16ToString(buf[:])
}

func press(vk uint16, release bool) {
	in := newKeyInput(vk, release)
	procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

// tap presses and releases a shortcut, but only while the expected window is active.
func tap(t *testing.T, window windows.HWND, shortcut string) {
	t.Helper()
	c, err := parseChord(shortcut)
	if err != nil {
		t.Fatal(err)
	}
	if windows.GetForegroundWindow() != window {
		t.Skip("another window became active; not typing into it")
	}
	keys := append(c.mods, c.key)
	for _, vk := range keys {
		press(vk, false)
		time.Sleep(15 * time.Millisecond)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		press(keys[i], true)
		time.Sleep(15 * time.Millisecond)
	}
}

// testHotkeys gives its shortcuts back when the test ends.
func testHotkeys(t *testing.T, events chan event, onHistory func(windows.HWND)) *hotkeys {
	h := newHotkeys(events, onHistory)
	t.Cleanup(func() {
		_ = h.do(func() error { h.release(hotkeyStart, hotkeyStop, hotkeyCancel, hotkeyHistory); return nil })
	})
	return h
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// keepClipboard puts the user's clipboard back after the test.
func keepClipboard(t *testing.T) {
	formats, _, _ := procFormats.Call()
	before, err := clipboard.ReadAll()
	if formats != 0 && (err != nil || before == "") {
		t.Skip("the clipboard holds something other than text; not overwriting it")
	}
	t.Cleanup(func() { clipboard.WriteAll(before) })
}

// The running app may own the default shortcuts, so the tests use others.
func desktopConfig(t *testing.T) Config {
	cfg := defaultConfig()
	cfg.dir = t.TempDir()
	cfg.Hotkey, cfg.StopKey, cfg.HistoryKey = "ctrl+shift+f9", "ctrl+shift+f10", "ctrl+shift+f8"
	return cfg
}

func TestDesktopDictation(t *testing.T) {
	const said = "Proszę wysłać wiadomość, że spotkanie jest jutro."
	keepClipboard(t)
	events := make(chan event, 16)
	keys := testHotkeys(t, events, func(windows.HWND) {})
	set := &settings{cfg: desktopConfig(t), apply: keys.Apply, onChange: func(Config) {}}
	if err := keys.Apply(set.Get()); err != nil {
		t.Fatal(err)
	}
	window := openTextWindow(t)
	time.Sleep(300 * time.Millisecond)
	states := make(chan state, 32)
	a := &app{
		cfg:          set.Get,
		preload:      func() error { return nil },
		record:       func(string) (recorder, error) { return fakeRecording{1}, nil },
		setRecording: keys.SetRecording,
		remember:     func(string) {},
		copyText:     clipboard.WriteAll,
		transcribe:   say(said),
		paste: func(keys string) error {
			if windows.GetForegroundWindow() != window {
				return errors.New("test window lost focus")
			}
			return pasteWith(keys)
		},
		setState: func(s state, problem string) { t.Logf("state %d %s", s, problem); states <- s },
		play:     func(sound) {},
		quiet:    func(bool) {},
	}
	go a.run(events)
	expect := func(want state) {
		t.Helper()
		select {
		case got := <-states:
			if got != want {
				t.Fatalf("state %d, want %d", got, want)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("no change to state %d", want)
		}
	}
	previous := ""
	dictate := func(stopKey string) {
		t.Helper()
		tap(t, window, "ctrl+shift+f9")
		expect(stateRecording)
		tap(t, window, stopKey)
		expect(stateWorking)
		expect(stateIdle)
		if windows.GetForegroundWindow() != window {
			t.Skip("another window became active")
		}
		previous += said + " "
		waitFor(t, "pasted text", func() bool { return windowText(window) == previous })
		if copied, _ := clipboard.ReadAll(); copied != said+" " {
			t.Errorf("clipboard has %q", copied)
		}
	}
	dictate("ctrl+shift+f9") // one key

	cfg := set.Get()
	cfg.Mode = "start_stop"
	if err := set.Update(cfg); err != nil {
		t.Fatal(err)
	}
	dictate("ctrl+shift+f10")

	tap(t, window, "ctrl+shift+f9")
	expect(stateRecording)
	tap(t, window, "esc")
	expect(stateIdle)
	if got := windowText(window); got != previous {
		t.Errorf("cancelling changed the text to %q", got)
	}

	// A taken shortcut is refused, and the old one keeps working.
	other := testHotkeys(t, make(chan event, 1), func(windows.HWND) {})
	taken := desktopConfig(t)
	taken.Hotkey, taken.HistoryKey = "ctrl+shift+f11", "none"
	if err := other.Apply(taken); err != nil {
		t.Fatal(err)
	}
	cfg.Hotkey = "ctrl+shift+f11"
	if err := set.Update(cfg); err == nil {
		t.Error("a shortcut of another program was accepted")
	} else {
		t.Logf("refused: %v", err)
	}
	dictate("ctrl+shift+f10")
	t.Logf("window text: %q", previous)
}

func TestDesktopCapture(t *testing.T) {
	window := openTextWindow(t)
	time.Sleep(300 * time.Millisecond)
	for _, shortcut := range []string{"ctrl+shift+d", "win+f7", "esc", "a"} {
		type result struct {
			key string
			err error
		}
		done := make(chan result)
		go func() { key, err := captureChord(t.Context()); done <- result{key, err} }()
		time.Sleep(200 * time.Millisecond)
		tap(t, window, shortcut)
		if r := <-done; r.key != shortcut || r.err != nil {
			t.Errorf("captured %q, %v; want %q", r.key, r.err, shortcut)
		}
	}
	if got := windowText(window); got != "" {
		t.Errorf("the keys reached the window: %q", got)
	}
}

// demoServer serves the real pages with made-up data.
func demoServer(t *testing.T, texts ...string) (*webServer, *pages) {
	cfg := desktopConfig(t)
	past := newHistory(func() Config { return cfg })
	for _, text := range texts {
		if err := past.Add(text, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("", "voice2text-test") // Edge lets go of its files too late for TempDir
	if err != nil {
		t.Fatal(err)
	}
	s := &webServer{}
	p := &pages{dir: dir, url: s.url}
	*s = webServer{
		settings:    &settings{cfg: cfg, apply: func(Config) error { return nil }, onChange: func(Config) {}},
		history:     past,
		microphones: microphones,
		autostart:   func() (bool, bool) { return false, true },
		capture:     captureChord,
		copyText:    clipboard.WriteAll,
		pasteTarget: p.targetTitle,
		pasteBack: func() {
			if err := p.pasteBack("ctrl+v"); err != nil {
				t.Errorf("paste back: %v", err)
			}
		},
		closePage:  p.closePage,
		leaveSetup: func() { p.leaveSetup(true) },
	}
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func TestDesktopHistory(t *testing.T) {
	if pageWindow("history") != 0 {
		t.Skip("a history window is open")
	}
	keepClipboard(t)
	_, p := demoServer(t, "Zażółć gęślą jaźń", "Second text", "Newest text")
	opened := make(chan windows.HWND, 1)
	keys := testHotkeys(t, make(chan event, 1), func(h windows.HWND) { p.toggleHistory(h); opened <- h })
	if err := keys.Apply(desktopConfig(t)); err != nil {
		t.Fatal(err)
	}
	window := openTextWindow(t)
	title, _ := windows.UTF16PtrFromString("target window")
	user32.NewProc("SetWindowTextW").Call(uintptr(window), uintptr(unsafe.Pointer(title)))
	time.Sleep(300 * time.Millisecond)
	t.Cleanup(func() { p.closePage("history") })

	begin := time.Now()
	tap(t, window, "ctrl+shift+f8")
	if h := <-opened; h != window {
		t.Fatalf("the target is window %x, want %x", h, window)
	}
	waitFor(t, "history window", func() bool {
		h := pageWindow("history")
		return h != 0 && windows.GetForegroundWindow() == h
	})
	t.Logf("history opened in %v", time.Since(begin))
	time.Sleep(500 * time.Millisecond) // let the page load its entries
	for _, key := range strings.Split("zazolc", "") {
		tap(t, pageWindow("history"), key)
	}
	time.Sleep(200 * time.Millisecond)
	tap(t, pageWindow("history"), "enter")
	waitFor(t, "text in the target window", func() bool { return strings.Contains(windowText(window), "jaźń") })
	t.Logf("target text: %q", windowText(window))
	waitFor(t, "history window to close", func() bool { return pageWindow("history") == 0 })
}

func TestDesktopSettings(t *testing.T) {
	if pageWindow("settings") != 0 {
		t.Skip("a settings window is open")
	}
	s, p := demoServer(t)
	t.Cleanup(func() {
		p.closePage("settings")
		waitFor(t, "settings window to close", func() bool { return !p.isOpen("settings") })
	})
	openTextWindow(t) // gives this process the right to open an active window
	for range 4 {     // impatient clicks
		p.open("settings")
		time.Sleep(60 * time.Millisecond)
	}
	waitFor(t, "settings window", func() bool {
		h := pageWindow("settings")
		return h != 0 && windows.GetForegroundWindow() == h
	})
	p.open("settings")
	time.Sleep(1500 * time.Millisecond)
	open := 0
	for h := uintptr(0); ; {
		if h, _, _ = procFindWindowEx.Call(0, h, 0, 0); h == 0 {
			break
		}
		if windowTitle(windows.HWND(h)) == "voice2text settings" {
			open++
		}
	}
	if open != 1 {
		t.Errorf("%d settings windows are open", open)
	}
	window := pageWindow("settings")
	tap(t, window, "tab") // to the first choice, "One key"
	tap(t, window, "down")
	waitFor(t, "two-key mode", func() bool { return s.settings.Get().Mode == "start_stop" })
	time.Sleep(200 * time.Millisecond)
	tap(t, window, "tab") // to the start key
	tap(t, window, "space")
	time.Sleep(300 * time.Millisecond)
	tap(t, window, "ctrl+win+f6")
	waitFor(t, "new start key", func() bool { return s.settings.Get().Hotkey == "ctrl+win+f6" })
	if saved, err := loadConfig(s.settings.Get().dir); err != nil || saved != s.settings.Get() {
		t.Errorf("saved %+v, %v", saved, err)
	}
}

func TestDesktopSetup(t *testing.T) {
	if pageWindow("setup") != 0 || pageWindow("settings") != 0 {
		t.Skip("a setup or settings window is open")
	}
	s, p := demoServer(t)
	missing := true
	s.setup = newInstaller([]part{{name: "Test part", missing: func() bool { return missing },
		install: func(context.Context, func(int64)) error { missing = false; return nil }}})
	t.Cleanup(func() { p.closePage("setup"); p.closePage("settings") })
	inFront := func(page string) func() bool {
		return func() bool { h := pageWindow(page); return h != 0 && windows.GetForegroundWindow() == h }
	}
	openTextWindow(t) // gives this process the right to open an active window
	p.open("setup")
	waitFor(t, "setup window", inFront("setup"))
	time.Sleep(700 * time.Millisecond)
	window := pageWindow("setup")
	tap(t, window, "tab") // to "Set up"
	tap(t, window, "space")
	waitFor(t, "the end of the setup", s.setup.Complete)
	time.Sleep(800 * time.Millisecond) // the page asks twice a second
	tap(t, window, "tab")              // to "Close window"
	tap(t, window, "tab")              // to "Open settings"
	tap(t, window, "space")
	waitFor(t, "settings window", inFront("settings"))
	waitFor(t, "setup window to close", func() bool { return !p.isOpen("setup") })

	p.open("setup")
	waitFor(t, "setup window again", inFront("setup"))
	time.Sleep(700 * time.Millisecond)
	tap(t, pageWindow("setup"), "tab") // to "Close window"
	tap(t, pageWindow("setup"), "space")
	waitFor(t, "setup window to close by its button", func() bool { return !p.isOpen("setup") })
}

func TestDesktopInstall(t *testing.T) {
	if pageWindow("install") != 0 {
		t.Skip("an install window is open")
	}
	setVersion(t, "v1.0.0")
	_, p := demoServer(t)
	source := filepath.Join(t.TempDir(), "voice2text.exe")
	if err := os.WriteFile(source, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &installWindow{place: testPlace(t), source: source, pages: p, viewers: make(chan int),
		stop: func() error { return nil }, start: func(string, ...string) bool { return true }}
	s := &webServer{routes: w.routes, closePage: p.closePage}
	p.url = s.url
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan bool)
	go func() { w.wait(); close(ended) }()
	t.Cleanup(func() { p.closePage("install") })
	openTextWindow(t)
	p.open("install")
	waitFor(t, "install window", func() bool {
		h := pageWindow("install")
		return h != 0 && windows.GetForegroundWindow() == h
	})
	time.Sleep(700 * time.Millisecond)
	window := pageWindow("install")
	for range 2 {
		tap(t, window, "tab") // Start menu, desktop
	}
	tap(t, window, "space") // no desktop shortcut
	tap(t, window, "tab")
	tap(t, window, "space") // start with Windows
	tap(t, window, "tab")
	tap(t, window, "space") // Install
	waitFor(t, "the installation", func() bool { return w.place.version() == "v1.0.0" })
	if got := w.place.wanted(); !got["start"] || got["desktop"] || !got["startup"] {
		t.Errorf("shortcuts: %v", got)
	}
	select {
	case <-ended:
		t.Error("the installer ended while its window was open")
	default:
	}
	p.closePage("install")
	select {
	case <-ended:
	case <-time.After(6 * time.Second):
		t.Error("the installer goes on without its window")
	}
}

// TestDesktopSettingsFromHistory needs no keys: it does what the button in the history does.
func TestDesktopSettingsFromHistory(t *testing.T) {
	if pageWindow("history") != 0 || pageWindow("settings") != 0 {
		t.Skip("a window is open")
	}
	_, p := demoServer(t, "A text")
	t.Cleanup(func() { p.closePage("history"); p.closePage("settings") })
	inFront := func(page string) func() bool {
		return func() bool { h := pageWindow(page); return h != 0 && windows.GetForegroundWindow() == h }
	}
	openTextWindow(t)
	p.openHistoryToCopy()
	waitFor(t, "history", inFront("history"))
	p.open("settings")
	waitFor(t, "settings in front of the history", inFront("settings"))
	p.openHistoryToCopy() // both are open now
	waitFor(t, "history in front again", inFront("history"))
	p.open("settings")
	waitFor(t, "settings in front again", inFront("settings"))
}

// TestDesktopBar clicks the bar by sending it the messages of a mouse.
func TestDesktopBar(t *testing.T) {
	clicked := make(chan event, 4)
	b := newBar(func(e event) { clicked <- e })
	defer b.Close()
	visible := func() bool { return windows.IsWindowVisible(b.window) }
	window := openTextWindow(t)
	time.Sleep(300 * time.Millisecond)
	front := windows.GetForegroundWindow()
	for _, step := range []struct {
		state state
		x     int // in the middle of a button, for a scale of 1
		want  event
	}{{stateIdle, 22, keyStart}, {stateRecording, 58, keyStop}, {stateRecording, 94, keyCancel}, {stateWorking, 58, keyCancel}} {
		b.Update(barView{step.state, true, "bottom-right"})
		waitFor(t, "the bar", visible)
		time.Sleep(150 * time.Millisecond)
		at := uintptr(float64(step.x)*b.scale) | 10<<16
		for _, message := range []uintptr{wmMouseMove, wmButtonDown, wmButtonUp} {
			procSendMessage.Call(uintptr(b.window), message, 0, at)
		}
		select {
		case got := <-clicked:
			if got != step.want {
				t.Errorf("state %d: got %d, want %d", step.state, got, step.want)
			}
		case <-time.After(time.Second):
			t.Errorf("state %d: the click did nothing", step.state)
		}
	}
	var r rect
	procGetWindowRect.Call(uintptr(b.window), uintptr(unsafe.Pointer(&r)))
	info, _ := monitorAt(b.monitor)
	if r.right > info.work.right || r.bottom > info.work.bottom || r.right < info.work.right-60 || r.bottom < info.work.bottom-60 {
		t.Errorf("the bar is at %+v, the screen %+v", r, info.work)
	}
	if now := windows.GetForegroundWindow(); front == window && now != front {
		t.Errorf("the bar took the focus: %x %q", now, windowTitle(now))
	}
	b.Update(barView{stateIdle, false, "bottom"})
	waitFor(t, "the bar to hide", func() bool { return !visible() })
	t.Logf("user window %q, remembered %q, scale %v", windowTitle(front), windowTitle(b.target), b.scale)
}

// TestDesktopChooseFolder presses the buttons of the real dialog, without the keyboard.
func TestDesktopChooseFolder(t *testing.T) {
	const ok, cancel = 1, 2
	start := t.TempDir()
	for button, want := range map[uintptr]string{ok: start, cancel: ""} {
		type result struct {
			dir string
			err error
		}
		done := make(chan result, 1)
		go func() { dir, err := chooseFolder(start); done <- result{dir, err} }()
		title, _ := windows.UTF16PtrFromString("Folder for the history")
		var dialog uintptr
		waitFor(t, "folder dialog", func() bool {
			dialog, _, _ = procFindWindow.Call(0, uintptr(unsafe.Pointer(title)))
			return dialog != 0
		})
		time.Sleep(700 * time.Millisecond)
		const wmCommand = 0x111
		procPostMessage.Call(dialog, wmCommand, button, 0)
		select {
		case r := <-done:
			if r.err != nil || r.dir != want && !sameFile(r.dir, want) {
				t.Errorf("button %d: %q, %v; want %q", button, r.dir, r.err, want)
			}
		case <-time.After(8 * time.Second):
			t.Fatalf("button %d: the dialog stays open", button)
		}
	}
}

// TestDesktopScreens saves pictures of the pages, made by an invisible Edge.
func TestDesktopScreens(t *testing.T) {
	dir := os.Getenv("VOICE2TEXT_SCREENS")
	if dir == "" {
		t.Skip("needs VOICE2TEXT_SCREENS")
	}
	long := strings.Repeat("To jest dłuższa wypowiedź, która zajmuje kilka linijek w oknie historii. ", 6)
	s, p := demoServer(t, long, "Proszę wysłać wiadomość do wszystkich uczestników, że spotkanie jest jutro.", "Can you check why the build failed?", long)
	set := s.settings
	cfg := set.Get()
	cfg.Mode = "start_stop"
	if err := set.Update(cfg); err != nil {
		t.Fatal(err)
	}
	s.pasteTarget = func() string { return "main.go – GoLand" }
	model := partStatus{Name: "Speech model", Hint: "A download of 2.4 GB. It turns your voice into text on this computer.", State: "working", Done: 4, Size: 10}
	refused := partStatus{Name: "Ubuntu packages and paste permission", Hint: "Asks for your password. The permission lets programs you run press keys for you.", State: "failed", Error: "the password was not given"}
	done, missing, stopped := model, model, model
	done.State, missing.State, stopped.State = "done", "missing", "missing"
	missing.Done = 0
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	edge, _, err := k.GetStringValue("")
	if err != nil {
		t.Fatal(err)
	}
	setVersion(t, "v1.0.0")
	place := testPlace(t)
	installing := &webServer{routes: (&installWindow{place: place, pages: p}).routes}
	if err := installing.start(); err != nil {
		t.Fatal(err)
	}
	for _, screen := range []struct {
		name, page, size string
		setup            *installer
	}{
		{"settings", "settings", "680,1200", nil},
		{"history", "history", "640,720", nil},
		{"setup-missing", "setup", "560,480", &installer{parts: []part{{essential: true}}, status: []partStatus{missing}}},
		{"setup-stopped", "setup", "560,480", &installer{parts: []part{{essential: true}}, status: []partStatus{stopped}}},
		{"setup-working", "setup", "560,480", &installer{parts: []part{{essential: true}}, running: true, status: []partStatus{model}}},
		{"setup-failed", "setup", "560,480", &installer{status: []partStatus{refused, done}}},
		{"setup-done", "setup", "560,480", &installer{status: []partStatus{done}}},
		{"install", "install", "560,480", nil},
		{"install-update", "install", "560,480", nil},
	} {
		if screen.name == "install-update" {
			if err := os.MkdirAll(place.dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(place.exe(), nil, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := place.register(); err != nil {
				t.Fatal(err)
			}
			version = "v1.1.0"
		}
		s.setup = screen.setup
		address := s.url(screen.page)
		if screen.page == "install" {
			address = installing.url(screen.page)
		}
		out, err := exec.Command(edge, "--headless", "--disable-gpu", "--hide-scrollbars", "--window-size="+screen.size,
			"--user-data-dir="+filepath.Join(p.dir, screen.name), "--timeout=2500",
			"--screenshot="+filepath.Join(dir, screen.name+".png"), address).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v %s", screen.name, err, out)
		}
	}
}

// TestDesktopMicrophone records briefly and checks only the length; nothing is kept.
func TestDesktopMicrophone(t *testing.T) {
	t.Logf("microphones: %q", microphones())
	for _, name := range append([]string{"", ""}, microphones()...) { // reopening must work too
		begin := time.Now()
		r, err := startRecording(name)
		if err != nil {
			t.Fatal(err)
		}
		opened := time.Since(begin)
		time.Sleep(700 * time.Millisecond)
		pcm := r.Stop()
		seconds := float64(len(pcm)) / sampleRate
		t.Logf("%q opened in %v, recorded %.2f s, peak %.5f", name, opened, seconds, peak(pcm))
		if seconds < 0.6 || seconds > 1.3 {
			t.Errorf("recorded %.2f s, want about 0.9", seconds)
		}
	}
	if _, err := startRecording("no such microphone"); err == nil {
		t.Error("an unknown microphone was accepted")
	}
}
