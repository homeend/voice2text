package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterHotKey   = user32.NewProc("RegisterHotKey")
	procGetMessage       = user32.NewProc("GetMessageW")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	procSendInput        = user32.NewProc("SendInput")
	procMapVirtualKey    = user32.NewProc("MapVirtualKeyW")
	procMemoryStatus     = kernel32.NewProc("GlobalMemoryStatusEx")
	procAttachConsole    = kernel32.NewProc("AttachConsole")
)

func openLibrary(dir string) (uintptr, error) {
	// The altered search path lets the engine find its other DLLs next to itself.
	h, err := windows.LoadLibraryEx(filepath.Join(dir, "transcribe.dll"), 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	return uintptr(h), err
}

// availableMemory is how much Windows can still promise to programs, which can be far less
// than the free RAM.
func availableMemory() uint64 {
	var s struct {
		length, load                                           uint32
		totalPhys, availPhys, totalPage, availPage             uint64
		totalVirtual, availVirtual, availExtendedVirtualUnused uint64
	}
	s.length = uint32(unsafe.Sizeof(s))
	if ok, _, _ := procMemoryStatus.Call(uintptr(unsafe.Pointer(&s))); ok == 0 {
		return 0
	}
	return s.availPage
}

func claimSingleInstance() bool {
	name, err := windows.UTF16PtrFromString(`Local\voice2text`)
	if err != nil {
		return true
	}
	// The handle stays open until the process exits, which is what holds the claim.
	_, err = windows.CreateMutex(nil, false, name)
	return !errors.Is(err, windows.ERROR_ALREADY_EXISTS)
}

func showError(text string) {
	t, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	title, _ := windows.UTF16PtrFromString(appName)
	_, _ = windows.MessageBox(0, t, title, windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
}

// attachConsole lets a windowed program print to the terminal it was started from, unless
// its output is already redirected.
func attachConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 {
		if kind, _ := windows.GetFileType(h); kind != windows.FILE_TYPE_UNKNOWN {
			return
		}
	}
	const parentProcess = ^uintptr(0)
	if ok, _, _ := procAttachConsole.Call(parentProcess); ok == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
}

func keyIsDown(vk uint16) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

// listenHotkey registers the shortcut and reports presses and releases.
func listenHotkey(c chord, events chan<- event) error {
	const (
		modAlt, modCtrl, modShift, modWin, modNoRepeat = 1, 2, 4, 8, 0x4000
		wmHotkey                                       = 0x0312
	)
	flags := uintptr(modNoRepeat)
	for _, vk := range c.mods {
		flags |= map[uint16]uintptr{vkAlt: modAlt, vkCtrl: modCtrl, vkShift: modShift, vkLWin: modWin}[vk]
	}
	registered := make(chan error, 1)
	go func() {
		// Hotkey messages arrive on the thread that registered the hotkey.
		runtime.LockOSThread()
		if ok, _, err := procRegisterHotKey.Call(0, 1, flags, uintptr(c.key)); ok == 0 {
			registered <- err
			return
		}
		registered <- nil
		var msg struct {
			hwnd    uintptr
			message uint32
			wParam  uintptr
			lParam  uintptr
			time    uint32
			x, y    int32
			private uint32
		}
		for {
			r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			if msg.message != wmHotkey {
				continue
			}
			events <- keyDown
			// Windows reports only the press, so watch for the release.
			for keyIsDown(c.key) {
				time.Sleep(10 * time.Millisecond)
			}
			events <- keyUp
		}
	}()
	return <-registered
}

type keyboardInput struct {
	kind    uint32
	_       uint32
	vk      uint16
	scan    uint16
	flags   uint32
	time    uint32
	_       uint32
	extra   uintptr
	padding [8]byte
}

// sendChord types a shortcut into the active window.
func sendChord(c chord) error {
	// A shortcut key that is still held would turn Ctrl+V into something else.
	deadline := time.Now().Add(3 * time.Second)
	for _, vk := range []uint16{vkShift, vkCtrl, vkAlt, vkLWin, vkRWin} {
		for keyIsDown(vk) {
			if time.Now().After(deadline) {
				return errors.New("a Ctrl, Shift, Alt or Win key is still held down")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	keys := append(append([]uint16{}, c.mods...), c.key)
	var inputs []keyboardInput
	for _, vk := range keys {
		inputs = append(inputs, newKeyInput(vk, false))
	}
	for i := len(keys) - 1; i >= 0; i-- {
		inputs = append(inputs, newKeyInput(keys[i], true))
	}
	sent, _, err := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if int(sent) != len(inputs) {
		return fmt.Errorf("Windows accepted %d of %d key events: %w", sent, len(inputs), err)
	}
	return nil
}

func newKeyInput(vk uint16, release bool) keyboardInput {
	const inputKeyboard, extendedKey, keyUpFlag = 1, 1, 2
	scan, _, _ := procMapVirtualKey.Call(uintptr(vk), 0)
	in := keyboardInput{kind: inputKeyboard, vk: vk, scan: uint16(scan)}
	if vk >= 0x21 && vk <= 0x2E || vk == vkLWin { // navigation keys, Insert, Delete, Win
		in.flags |= extendedKey
	}
	if release {
		in.flags |= keyUpFlag
	}
	return in
}
