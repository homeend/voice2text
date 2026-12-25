package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procRegisterHotKey    = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey  = user32.NewProc("UnregisterHotKey")
	procGetMessage        = user32.NewProc("GetMessageW")
	procPeekMessage       = user32.NewProc("PeekMessageW")
	procPostThreadMessage = user32.NewProc("PostThreadMessageW")
	procSetHook           = user32.NewProc("SetWindowsHookExW")
	procUnhook            = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHook      = user32.NewProc("CallNextHookEx")
)

const (
	canHold            = true
	bareWhileRecording = true // the stop and cancel keys are given back after a recording
)

type windowRef = windows.HWND

type message struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

// Hotkey ids, also used as indexes.
const (
	hotkeyStart = iota + 1
	hotkeyStop
	hotkeyCancel
	hotkeyHistory
	hotkeyCount
)

// hotkeys owns the global shortcuts. The stop and cancel keys are taken only during a
// recording, so a plain Esc keeps working the rest of the time.
type hotkeys struct {
	thread uint32
	calls  chan func()
	events chan<- event
	// onHistory gets the window that was active when the history key was pressed.
	onHistory func(active windows.HWND)

	// Used only on the hotkey thread, which is the one Windows sends the presses to.
	keys      [hotkeyCount]*chord
	recording bool
}

func newHotkeys(events chan<- event, onHistory func(windows.HWND)) *hotkeys {
	h := &hotkeys{calls: make(chan func(), 16), events: events, onHistory: onHistory}
	started := make(chan struct{})
	go h.loop(started)
	<-started
	return h
}

func (h *hotkeys) loop(started chan<- struct{}) {
	runtime.LockOSThread()
	const wmHotkey = 0x0312
	var msg message
	procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0) // creates the message queue
	h.thread = windows.GetCurrentThreadId()
	close(started)
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		for len(h.calls) > 0 {
			(<-h.calls)()
		}
		if msg.message != wmHotkey {
			continue
		}
		switch msg.wParam {
		case hotkeyStart:
			h.send(keyStart)
			// Windows reports only the press, so watch for the release.
			go func(key uint16) {
				for keyIsDown(key) {
					time.Sleep(10 * time.Millisecond)
				}
				h.send(keyStartUp)
			}(h.keys[hotkeyStart].key)
		case hotkeyStop:
			h.send(keyStop)
		case hotkeyCancel:
			h.send(keyCancel)
		case hotkeyHistory:
			go h.onHistory(windows.GetForegroundWindow())
		}
	}
}

// send never blocks: the app calls into this thread while it handles events.
func (h *hotkeys) send(e event) {
	select {
	case h.events <- e:
	default:
		log.Print("too many key presses, dropping one")
	}
}

func (h *hotkeys) do(fn func() error) error {
	const wmApp = 0x8000
	result := make(chan error, 1)
	h.calls <- func() { result <- fn() }
	if ok, _, err := procPostThreadMessage.Call(uintptr(h.thread), wmApp, 0, 0); ok == 0 {
		return err
	}
	return <-result
}

// Apply switches to the shortcuts in cfg, or keeps the current ones if any can't be used.
func (h *hotkeys) Apply(cfg Config) error {
	var keys [hotkeyCount]*chord
	for id, name := range map[int]string{
		hotkeyStart: cfg.Hotkey, hotkeyStop: cfg.activeStopKey(), hotkeyCancel: cfg.CancelKey,
		hotkeyHistory: cfg.HistoryKey,
	} {
		if name == "" || name == "none" {
			continue
		}
		c, err := parseChord(name)
		if err != nil {
			return err
		}
		keys[id] = &c
	}
	return h.do(func() error {
		old := h.keys
		h.release(hotkeyStart, hotkeyStop, hotkeyCancel, hotkeyHistory)
		h.keys = keys
		// Taking all of them now finds conflicts before a recording depends on them.
		err := h.take(hotkeyStart, hotkeyStop, hotkeyCancel, hotkeyHistory)
		if err != nil {
			h.release(hotkeyStart, hotkeyStop, hotkeyCancel, hotkeyHistory)
			h.keys = old
			_ = h.take(hotkeyStart)
			_ = h.take(hotkeyHistory)
			if h.recording {
				_ = h.take(hotkeyStop, hotkeyCancel)
			}
			return err
		}
		if !h.recording {
			h.release(hotkeyStop, hotkeyCancel)
		}
		return nil
	})
}

// SetRecording takes the stop and cancel keys for the length of a recording. It fails only
// if the recording could not be stopped.
func (h *hotkeys) SetRecording(on bool) error {
	return h.do(func() error {
		h.recording = on
		h.release(hotkeyStop, hotkeyCancel)
		if !on {
			return nil
		}
		if err := h.take(hotkeyCancel); err != nil {
			log.Printf("cancel key: %v", err)
		}
		return h.take(hotkeyStop)
	})
}

// Release is not needed: Windows gives the shortcuts back when the program ends.
func (h *hotkeys) Release() {}

func (h *hotkeys) take(ids ...int) error {
	const modNoRepeat = 0x4000
	flag := map[uint16]uintptr{vkAlt: 1, vkCtrl: 2, vkShift: 4, vkLWin: 8}
	for _, id := range ids {
		c := h.keys[id]
		if c == nil {
			continue
		}
		flags := uintptr(modNoRepeat)
		for _, vk := range c.mods {
			flags |= flag[vk]
		}
		if ok, _, err := procRegisterHotKey.Call(0, uintptr(id), flags, uintptr(c.key)); ok == 0 {
			if errors.Is(err, windows.ERROR_HOTKEY_ALREADY_REGISTERED) {
				return fmt.Errorf("%s is already used by Windows or another program", c.label())
			}
			return fmt.Errorf("%s can't be used: %w", c.label(), err)
		}
	}
	return nil
}

func (h *hotkeys) release(ids ...int) {
	for _, id := range ids {
		procUnregisterHotKey.Call(0, uintptr(id))
	}
}

type hookKey struct {
	vk, scan, flags, time uint32
	extra                 uintptr
}

// keyCapture collects the next shortcut the user presses. It is used by one thread.
type keyCapture struct {
	window  windows.HWND
	mods    []uint16
	pressed map[uint32]bool
	result  *chord
}

var (
	captureLock sync.Mutex
	capturing   *keyCapture
	captureHook = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(code int32, kind uintptr, key *hookKey) uintptr {
			if code == 0 && capturing.handle(kind, key.vk) {
				return 1 // keep the key from every other program
			}
			r, _, _ := procCallNextHook.Call(0, uintptr(code), kind, uintptr(unsafe.Pointer(key)))
			return r
		})
	})
)

// handle reports whether it used the key. It leaves keys alone when another window is active.
func (k *keyCapture) handle(kind uintptr, vk uint32) bool {
	const keyDownMessage, sysKeyDownMessage = 0x100, 0x104
	if kind != keyDownMessage && kind != sysKeyDownMessage {
		used := k.pressed[vk]
		delete(k.pressed, vk)
		if mod := genericModifier(vk); mod != 0 && k.result == nil {
			k.mods = slices.DeleteFunc(k.mods, func(m uint16) bool { return m == mod })
		}
		return used
	}
	if windows.GetForegroundWindow() != k.window {
		return false
	}
	k.pressed[vk] = true
	if k.result != nil {
		return true
	}
	if mod := genericModifier(vk); mod != 0 {
		if !slices.Contains(k.mods, mod) {
			k.mods = append(k.mods, mod)
		}
		return true
	}
	k.result = &chord{mods: slices.Clone(k.mods), key: uint16(vk)}
	return true
}

func genericModifier(vk uint32) uint16 {
	switch vk {
	case 0x10, 0xA0, 0xA1:
		return vkShift
	case 0x11, 0xA2, 0xA3:
		return vkCtrl
	case 0x12, 0xA4, 0xA5:
		return vkAlt
	case vkLWin, vkRWin:
		return vkLWin
	}
	return 0
}

// captureChord waits for the user to press a shortcut in the active window.
func captureChord(ctx context.Context) (string, error) {
	if !captureLock.TryLock() {
		return "", errors.New("already waiting for a shortcut")
	}
	defer captureLock.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	type outcome struct {
		c   *chord
		err error
	}
	done := make(chan outcome)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		k := &keyCapture{window: windows.GetForegroundWindow(), pressed: map[uint32]bool{}}
		capturing = k
		const lowLevelKeyboard = 13
		hook, _, err := procSetHook.Call(lowLevelKeyboard, captureHook(), 0, 0)
		if hook == 0 {
			done <- outcome{err: err}
			return
		}
		var msg message
		var releaseBy time.Time
		for ctx.Err() == nil {
			procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1) // runs the hook
			if k.result != nil {
				// Hold on until the keys are up, so they don't reach the window.
				if releaseBy.IsZero() {
					releaseBy = time.Now().Add(2 * time.Second)
				}
				if len(k.pressed) == 0 || time.Now().After(releaseBy) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		procUnhook.Call(hook)
		done <- outcome{c: k.result}
	}()
	o := <-done
	switch {
	case o.err != nil:
		return "", o.err
	case o.c == nil:
		return "", errors.New("no shortcut was pressed")
	case keyName(o.c.key) == "":
		return "", errors.New("that key can't be used, try another one")
	}
	return o.c.String(), nil
}
