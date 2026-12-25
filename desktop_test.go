//go:build desktop

// These tests use the real keyboard, clipboard, microphone and speech engine. They open a
// small window for a few seconds and type only while that window is active.
//
//	go test -tags desktop -run Desktop -v . -wav speech.wav
package main

import (
	"errors"
	"flag"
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

var wavFile = flag.String("wav", "", "16 kHz mono speech to dictate")

var (
	procCreateWindow     = user32.NewProc("CreateWindowExW")
	procDispatchMessage  = user32.NewProc("DispatchMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procSendMessage      = user32.NewProc("SendMessageW")
	procPostThread       = user32.NewProc("PostThreadMessageW")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procSetFocus         = user32.NewProc("SetFocus")
	procAttachInput      = user32.NewProc("AttachThreadInput")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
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
		title, _ := windows.UTF16PtrFromString("") // an edit box's title is its text
		const topmost, visibleOverlapped = 8, 0x10CF0000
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

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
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
	if *wavFile == "" {
		t.Skip("needs -wav")
	}
	pcm, err := readWav(*wavFile)
	if err != nil {
		t.Fatal(err)
	}
	keepClipboard(t)
	events := make(chan event, 16)
	keys := newHotkeys(events, func(windows.HWND) {})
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
		record:       func(string) (recorder, error) { return fakeRecording(pcm), nil },
		setRecording: keys.SetRecording,
		remember:     func(string) {},
		copyText:     clipboard.WriteAll,
		transcribe: func(pcm []float32) (string, error) {
			return runExe(os.Getenv("VOICE2TEXT_EXE"), "transcribe", *wavFile)
		},
		paste: func(keys string) error {
			if windows.GetForegroundWindow() != window {
				return errors.New("test window lost focus")
			}
			return pasteWith(keys)
		},
		setState: func(s state, problem string) { t.Logf("state %d %s", s, problem); states <- s },
		play:     func(sound) {},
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
		waitFor(t, "pasted text", func() bool { return len(windowText(window)) > len(previous) })
		got := strings.TrimPrefix(windowText(window), previous)
		if len(strings.Fields(got)) < 3 || !strings.HasSuffix(got, " ") {
			t.Errorf("unexpected text in the window: %q", got)
		}
		if copied, _ := clipboard.ReadAll(); copied != got {
			t.Errorf("clipboard has %q", copied)
		}
		previous += got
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
	other := newHotkeys(make(chan event, 1), func(windows.HWND) {})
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
	past, err := openHistory(filepath.Join(cfg.dir, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range texts {
		if err := past.Add(text, 100); err != nil {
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
		copyText:    clipboard.WriteAll,
		pasteTarget: p.targetTitle,
		pasteBack: func() {
			if err := p.pasteBack("ctrl+v"); err != nil {
				t.Errorf("paste back: %v", err)
			}
		},
		closePage: closePage,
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
	keys := newHotkeys(make(chan event, 1), func(h windows.HWND) { p.toggleHistory(h); opened <- h })
	if err := keys.Apply(desktopConfig(t)); err != nil {
		t.Fatal(err)
	}
	window := openTextWindow(t)
	title, _ := windows.UTF16PtrFromString("target window")
	user32.NewProc("SetWindowTextW").Call(uintptr(window), uintptr(unsafe.Pointer(title)))
	time.Sleep(300 * time.Millisecond)
	t.Cleanup(func() { closePage("history") })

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
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	edge, _, err := k.GetStringValue("")
	if err != nil {
		t.Fatal(err)
	}
	for page, size := range map[string]string{"settings": "680,1200", "history": "640,720"} {
		out, err := exec.Command(edge, "--headless", "--disable-gpu", "--hide-scrollbars", "--window-size="+size,
			"--user-data-dir="+filepath.Join(p.dir, page), "--virtual-time-budget=3000",
			"--screenshot="+filepath.Join(dir, page+".png"), s.url(page)).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v %s", page, err, out)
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

func runExe(exe string, args ...string) (string, error) {
	out, err := exec.Command(exe, args...).Output()
	return strings.TrimSpace(string(out)), err
}
