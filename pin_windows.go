package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	combase                    = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize           = combase.NewProc("RoInitialize")
	procRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
	procWindowsCreateString    = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = combase.NewProc("WindowsDeleteString")
	procSetAppID               = windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")

	idTaskbarStatics = windows.GUID{Data1: 0xDB32AB74, Data2: 0xDE52, Data3: 0x4FE6, Data4: [8]byte{0xB7, 0xB6, 0x95, 0xFF, 0x9F, 0x83, 0x95, 0xDF}}
	idTaskbarDesktop = windows.GUID{Data1: 0xCDFEFD63, Data2: 0xE879, Data3: 0x4134, Data4: [8]byte{0xB9, 0xA7, 0x82, 0x83, 0xF0, 0x5F, 0x94, 0x80}}
	idAsyncInfo      = windows.GUID{Data1: 0x00000036, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// Positions in the function tables of ITaskbarManagerStatics, ITaskbarManager,
// IAsyncOperation and IAsyncInfo.
const (
	taskbarGetDefault                        = 6
	taskbarSupported, taskbarAllowed         = 6, 7
	taskbarIsPinned, taskbarRequestPin       = 8, 10
	asyncResults                             = 8
	asyncStatus, asyncErrorCode, asyncCancel = 7, 8, 9
)

var errNoAnswer = errors.New("no answer")

// withTaskbar calls f with Windows' TaskbarManager, on a thread that may show windows.
func withTaskbar(f func(manager *comObject) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procRoInitialize.Call(0)
	id, err := windows.UTF16PtrFromString(appID())
	if err != nil {
		return err
	}
	procSetAppID.Call(uintptr(unsafe.Pointer(id)))
	const class = "Windows.UI.Shell.TaskbarManager"
	text, _ := windows.UTF16PtrFromString(class)
	var name uintptr
	procWindowsCreateString.Call(uintptr(unsafe.Pointer(text)), uintptr(len(class)), uintptr(unsafe.Pointer(&name)))
	defer procWindowsDeleteString.Call(name)
	var desktop, statics, manager *comObject
	if r, _, _ := procRoGetActivationFactory.Call(name, uintptr(unsafe.Pointer(&idTaskbarDesktop)), uintptr(unsafe.Pointer(&desktop))); int32(r) < 0 {
		return errors.New("this version of Windows has no pinning for desktop programs")
	}
	defer desktop.call(comRelease)
	if err := desktop.call(comQuery, uintptr(unsafe.Pointer(&idTaskbarStatics)), uintptr(unsafe.Pointer(&statics))); err != nil {
		return err
	}
	defer statics.call(comRelease)
	if err := statics.call(taskbarGetDefault, uintptr(unsafe.Pointer(&manager))); err != nil {
		return err
	}
	defer manager.call(comRelease)
	return f(manager)
}

func (o *comObject) flag(function int) (bool, error) {
	var yes byte
	err := o.call(function, uintptr(unsafe.Pointer(&yes)))
	return yes != 0, err
}

// await waits for an operation that answers yes or no, while this thread's windows keep working.
// It gives up after the limit, or when the answer is no longer wanted.
func (o *comObject) await(function int, limit time.Duration, wanted func() bool) (bool, error) {
	var operation, info *comObject
	if err := o.call(function, uintptr(unsafe.Pointer(&operation))); err != nil {
		return false, err
	}
	defer operation.call(comRelease)
	if err := operation.call(comQuery, uintptr(unsafe.Pointer(&idAsyncInfo)), uintptr(unsafe.Pointer(&info))); err != nil {
		return false, err
	}
	defer info.call(comRelease)
	const running, completed = 0, 1
	for begin := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		var status, code int32
		if err := info.call(asyncStatus, uintptr(unsafe.Pointer(&status))); err != nil {
			return false, err
		}
		switch status {
		case running:
		case completed:
			return operation.flag(asyncResults)
		default:
			_ = info.call(asyncErrorCode, uintptr(unsafe.Pointer(&code)))
			return false, fmt.Errorf("Windows stopped the request (%#x)", uint32(code))
		}
		if time.Since(begin) > limit || wanted != nil && !wanted() {
			_ = info.call(asyncCancel)
			return false, errNoAnswer
		}
		handleMessages()
	}
}

var procDispatchMessage = user32.NewProc("DispatchMessageW")

func handleMessages() {
	var msg [48]byte
	const remove = 1
	for {
		if r, _, _ := procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, remove); r == 0 {
			return
		}
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// pinState is "possible", "pinned", or "" if this Windows doesn't let programs ask.
func pinState() string {
	// Older versions of Windows 11 allow it only with a key from Microsoft. There, this is set.
	const feature = `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModel\LimitedAccessFeatures\com.microsoft.windows.taskbar.pin`
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, feature, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if v, _, err := k.GetIntegerValue("4096B239A7295B635C090E647E867B5707DA6AB6CB78340B01FE4E0C8F4953D4"); err == nil && v != 0 {
			return ""
		}
	}
	state := ""
	err := withTaskbar(func(manager *comObject) error {
		supported, err := manager.flag(taskbarSupported)
		if err != nil || !supported {
			return err
		}
		pinned, err := manager.await(taskbarIsPinned, 5*time.Second, nil)
		if err != nil {
			return err
		}
		state = "possible"
		if pinned {
			state = "pinned"
		}
		return nil
	})
	if err != nil {
		log.Printf("taskbar: %v", err)
	}
	return state
}

// unpin takes the app off the taskbar, given its Start menu entry.
func unpin(shortcut string) error {
	list := windows.GUID{Data1: 0xA2A9545D, Data2: 0xA0C2, Data3: 0x42B4, Data4: [8]byte{0x97, 0x08, 0xA0, 0xB2, 0xBA, 0xDD, 0x77, 0xC8}}
	idList := windows.GUID{Data1: 0x4CD19ADA, Data2: 0x25A5, Data3: 0x4A32, Data4: [8]byte{0xB3, 0xB7, 0x34, 0x7B, 0xEE, 0x5B, 0xE3, 0x6B}}
	idItem := windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
	path, err := windows.UTF16PtrFromString(shortcut)
	if err != nil {
		return err
	}
	return withShortcut(func(_, _ *comObject) error {
		var pins, item *comObject
		const inProcess, removeFromList = 1, 3
		r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&list)), 0, inProcess, uintptr(unsafe.Pointer(&idList)), uintptr(unsafe.Pointer(&pins)))
		if int32(r) < 0 {
			return windows.Errno(r)
		}
		defer pins.call(comRelease)
		r, _, _ = procItemFromPath.Call(uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&idItem)), uintptr(unsafe.Pointer(&item)))
		if int32(r) < 0 {
			return windows.Errno(r)
		}
		defer item.call(comRelease)
		return pins.call(removeFromList, uintptr(unsafe.Pointer(item)))
	})
}

// pinToTaskbar makes Windows ask the user whether to pin the app. Windows only does that for
// an app with a Start menu entry and a window in front.
func pinToTaskbar(limit time.Duration) error {
	return withTaskbar(func(manager *comObject) error {
		if pinned, err := manager.await(taskbarIsPinned, 5*time.Second, nil); pinned || err != nil {
			return err
		}
		window := openNote("Windows now asks whether to pin voice2text to the taskbar.\nChoose Yes in its message near the clock.")
		if window == 0 {
			return errors.New("could not open a window")
		}
		defer procDestroyWindow.Call(uintptr(window))
		open := func() bool { return windows.IsWindow(window) }
		// It takes a few seconds until Windows knows a new Start menu entry.
		for begin := time.Now(); ; {
			bringToFront(window)
			for range 10 {
				handleMessages()
				time.Sleep(20 * time.Millisecond)
			}
			allowed, err := manager.flag(taskbarAllowed)
			if err != nil {
				return err
			}
			if allowed {
				break
			}
			if !open() || time.Since(begin) > 20*time.Second {
				return errors.New("Windows doesn't allow it right now")
			}
		}
		pinned, err := manager.await(taskbarRequestPin, limit, open)
		log.Printf("pinned to the taskbar: %v", pinned)
		return err
	})
}

var (
	procCreateWindow      = user32.NewProc("CreateWindowExW")
	procDestroyWindow     = user32.NewProc("DestroyWindow")
	procSendMessage       = user32.NewProc("SendMessageW")
	procAttachThreadInput = user32.NewProc("AttachThreadInput")
	procSystemMetrics     = user32.NewProc("GetSystemMetrics")
	procSystemDPI         = user32.NewProc("GetDpiForSystem")
	procItemFromPath      = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")
	procExtractIcon       = windows.NewLazySystemDLL("shell32.dll").NewProc("ExtractIconExW")
	procCreateFont        = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateFontW")
)

// openNote shows a text in a small window in the middle of the screen.
func openNote(text string) windows.HWND {
	dialog, _ := windows.UTF16PtrFromString("#32770")
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString(appName)
	body, _ := windows.UTF16PtrFromString(text)
	font, _ := windows.UTF16PtrFromString("Segoe UI")
	dpi, _, _ := procSystemDPI.Call()
	scaled := func(n uintptr) uintptr { return n * dpi / 96 }
	screenWidth, _, _ := procSystemMetrics.Call(0)
	screenHeight, _, _ := procSystemMetrics.Call(1)
	width, height := scaled(480), scaled(130)
	const frame, label = 0x10C80000, 0x50000001 // visible with title and close button; visible, centered
	window, _, _ := procCreateWindow.Call(0, uintptr(unsafe.Pointer(dialog)), uintptr(unsafe.Pointer(title)), frame,
		(screenWidth-width)/2, (screenHeight-height)/2, width, height, 0, 0, 0, 0)
	if window == 0 {
		return 0
	}
	if exe, err := os.Executable(); err == nil {
		file, _ := windows.UTF16PtrFromString(exe)
		var icon uintptr
		procExtractIcon.Call(uintptr(unsafe.Pointer(file)), 0, 0, uintptr(unsafe.Pointer(&icon)), 1)
		const setIcon = 0x80
		procSendMessage.Call(window, setIcon, 0, icon)
	}
	const setFont, clearType = 0x30, 5
	inner, _, _ := procCreateWindow.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(body)), label,
		scaled(16), scaled(20), width-scaled(48), height-scaled(60), window, 0, 0, 0)
	f, _, _ := procCreateFont.Call(-scaled(15), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, clearType, 0, uintptr(unsafe.Pointer(font)))
	procSendMessage.Call(inner, setFont, f, 1)
	return windows.HWND(window)
}

// bringToFront borrows the right to do so from the window that is in front now.
func bringToFront(window windows.HWND) {
	front := windows.GetForegroundWindow()
	if front == window {
		return
	}
	me := windows.GetCurrentThreadId()
	other, _ := windows.GetWindowThreadProcessId(front, nil)
	procAttachThreadInput.Call(uintptr(me), uintptr(other), 1)
	procSetForegroundWindow.Call(uintptr(window))
	procAttachThreadInput.Call(uintptr(me), uintptr(other), 0)
}
