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
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/atotto/clipboard"
	"golang.org/x/sys/windows"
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

func TestDesktopDictation(t *testing.T) {
	if *wavFile == "" {
		t.Skip("needs -wav")
	}
	exe := os.Getenv("VOICE2TEXT_EXE")
	pcm, err := readWav(*wavFile)
	if err != nil {
		t.Fatal(err)
	}
	formats, _, _ := procFormats.Call()
	before, err := clipboard.ReadAll()
	if formats != 0 && (err != nil || before == "") {
		t.Skip("the clipboard holds something other than text; not overwriting it")
	}
	defer clipboard.WriteAll(before)

	cfg := defaultConfig()
	key, _ := parseChord(cfg.Hotkey)
	pasteKeys, _ := parseChord(cfg.Paste)
	events := make(chan event, 16)
	if err := listenHotkey(key, events); err != nil {
		t.Fatalf("register %s: %v", cfg.Hotkey, err)
	}
	window := openTextWindow(t)
	time.Sleep(300 * time.Millisecond)
	active := func() bool { return windows.GetForegroundWindow() == window }
	if !active() {
		t.Skip("Windows did not activate the test window")
	}
	a := &app{
		mode: "hold", appendSpace: true,
		preload:  func() error { return nil },
		record:   func() (recording, error) { return fakeRecording(pcm), nil },
		copyText: clipboard.WriteAll,
		transcribe: func(pcm []float32) (string, error) {
			out, err := runExe(exe, "transcribe", *wavFile)
			return out, err
		},
		paste: func() error {
			if !active() {
				return errors.New("test window lost focus")
			}
			return sendChord(pasteKeys)
		},
		setState: func(s state, problem string) { t.Logf("state %d %s", s, problem) },
		play:     func(sound) {},
	}
	done := make(chan struct{})
	go func() { a.run(events); close(done) }()

	for _, vk := range append(key.mods, key.key) {
		press(vk, false)
	}
	time.Sleep(400 * time.Millisecond)
	press(key.key, true)
	time.Sleep(100 * time.Millisecond)
	for _, vk := range key.mods {
		press(vk, true)
	}
	deadline := time.Now().Add(30 * time.Second)
	for windowText(window) == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	got := windowText(window)
	t.Logf("window text: %q", got)
	if len(strings.Fields(got)) < 3 || !strings.HasSuffix(got, " ") {
		t.Errorf("unexpected text in the window: %q", got)
	}
	if copied, _ := clipboard.ReadAll(); copied != got {
		t.Errorf("clipboard has %q", copied)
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
