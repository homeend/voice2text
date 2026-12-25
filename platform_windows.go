package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/atotto/clipboard"
	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	procSendInput        = user32.NewProc("SendInput")
	procMapVirtualKey    = user32.NewProc("MapVirtualKeyW")
	procMemoryStatus     = kernel32.NewProc("GlobalMemoryStatusEx")
	procAttachConsole    = kernel32.NewProc("AttachConsole")
	procAllowForeground  = user32.NewProc("AllowSetForegroundWindow")
)

const winLabel = "Win"

func platformDefaults(*Config) {}

// trialDir keeps everything of a trial in one folder, so that it can run next to the real app.
var trialDir = os.Getenv("VOICE2TEXT_TRIAL")

// dataDir holds the config, the log and the models.
func dataDir() string {
	if trialDir != "" {
		return filepath.Join(trialDir, "data")
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, appName)
}

// The running copy waits for these signals from others.
var showSignal, quitSignal = " started again", " quit"

// instanceName names something that copies of the app share.
func instanceName(what string) string {
	if trialDir != "" {
		return `Local\voice2text trial` + what
	}
	return `Local\voice2text` + what
}

// claimSingleInstance returns false if the program is running already, which then shows itself.
func claimSingleInstance() bool {
	name, err := windows.UTF16PtrFromString(instanceName(""))
	if err != nil {
		return true
	}
	// The handle stays open until the process exits, which is what holds the claim.
	if _, err = windows.CreateMutex(nil, false, name); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return true
	}
	const anyProcess = ^uintptr(0)
	procAllowForeground.Call(anyProcess) // or its window would open behind this one
	signal, _ := windows.UTF16PtrFromString(instanceName(showSignal))
	// The other copy may have started only just now.
	for try := 0; ; try++ {
		h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, signal)
		if err == nil && windows.SetEvent(h) == nil {
			return false
		}
		if try == 20 { // an older version
			showError("voice2text is already running. Look for its round icon near the clock.")
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func appIsRunning() bool {
	name, _ := windows.UTF16PtrFromString(instanceName(showSignal))
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// listenCommands calls show each time the user starts the program again. Only Linux has a
// command for the settings.
func listenCommands(show, _, quit func()) {
	var signals []windows.Handle
	for _, what := range []string{showSignal, quitSignal} {
		name, _ := windows.UTF16PtrFromString(instanceName(what))
		h, err := windows.CreateEvent(nil, 0, 0, name)
		if err != nil {
			log.Printf("listen for other copies: %v", err)
			return
		}
		signals = append(signals, h)
	}
	go func() {
		for {
			switch r, err := windows.WaitForMultipleObjects(signals, false, windows.INFINITE); r {
			case windows.WAIT_OBJECT_0:
				show()
			case windows.WAIT_OBJECT_0 + 1:
				quit()
				return
			default:
				log.Printf("wait for other copies: %v", err)
				return
			}
		}
	}()
}

// showProblem is not needed: the icon's tooltip shows problems.
func showProblem(string) {}

func copyText(text string) error { return clipboard.WriteAll(text) }

func openLogFile(path string) { startProgram("notepad.exe", path) }

func openFolder(dir string) { startProgram("explorer.exe", dir) }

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
