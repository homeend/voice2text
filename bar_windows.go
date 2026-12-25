package main

import (
	"log"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32 = windows.NewLazySystemDLL("gdi32.dll")

	procRegisterClass       = user32.NewProc("RegisterClassExW")
	procDefWindowProc       = user32.NewProc("DefWindowProcW")
	procUpdateLayeredWindow = user32.NewProc("UpdateLayeredWindow")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procSetTimer            = user32.NewProc("SetTimer")
	procKillTimer           = user32.NewProc("KillTimer")
	procTrackMouse          = user32.NewProc("TrackMouseEvent")
	procLoadCursor          = user32.NewProc("LoadCursorW")
	procSetCursor           = user32.NewProc("SetCursor")
	procPostQuit            = user32.NewProc("PostQuitMessage")
	procGetMsg              = user32.NewProc("GetMessageW")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procSetWinEventHook     = user32.NewProc("SetWinEventHook")
	procThreadDPI           = user32.NewProc("SetThreadDpiAwarenessContext")
	procGetDC               = user32.NewProc("GetDC")
	procReleaseDC           = user32.NewProc("ReleaseDC")
	procCreateDC            = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC            = gdi32.NewProc("DeleteDC")
	procCreateDIB           = gdi32.NewProc("CreateDIBSection")
	procSelectObject        = gdi32.NewProc("SelectObject")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
	procMonitorDPI          = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
)

const (
	wmMouseActivate, wmSetCursor, wmTimer             = 0x21, 0x20, 0x113
	wmMouseMove, wmButtonDown, wmButtonUp, wmMouseOut = 0x200, 0x201, 0x202, 0x2A3
	wmDestroy, wmClose, wmBarChanged                  = 0x02, 0x10, 0x8001

	timerAnimate, timerCheck = 1, 2
	barClass                 = "voice2text bar"
)

type bar struct {
	act func(event)

	mu     sync.Mutex
	view   barView
	target windows.HWND // the window the user works in

	// Only for the thread of the window.
	window  windows.HWND
	shown   barView
	hover   int
	pressed int
	begin   time.Time
	monitor uintptr
	scale   float64
}

// theBar is for the functions that Windows calls. There is one bar.
var theBar *bar

type rect struct{ left, top, right, bottom int32 }

// newBar makes the bar, hidden. Act gets what the user clicks.
func newBar(act func(event)) *bar {
	b := &bar{act: act, hover: -1, pressed: -1, scale: 1}
	theBar = b
	ready := make(chan bool)
	go func() {
		runtime.LockOSThread()
		const perMonitor = ^uintptr(3) // -4, or Windows would blur the bar on a sharp screen
		procThreadDPI.Call(perMonitor)
		b.open()
		ready <- true
		var msg [48]byte
		for {
			if r, _, _ := procGetMsg.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0); int32(r) <= 0 {
				return
			}
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	<-ready
	return b
}

func (b *bar) open() {
	class := struct {
		size, style            uint32
		procedure              uintptr
		classExtra, extra      int32
		instance, icon, cursor uintptr
		background             uintptr
		menu, name             *uint16
		smallIcon              uintptr
	}{procedure: windows.NewCallback(barProcedure)}
	class.size = uint32(unsafe.Sizeof(class))
	class.name, _ = windows.UTF16PtrFromString(barClass)
	procRegisterClass.Call(uintptr(unsafe.Pointer(&class)))
	title, _ := windows.UTF16PtrFromString("voice2text dictation")
	const topmost, notInTaskbar, layered, neverActive, popup = 0x8, 0x80, 0x80000, 0x8000000, 0x80000000
	h, _, err := procCreateWindow.Call(topmost|notInTaskbar|layered|neverActive, uintptr(unsafe.Pointer(class.name)),
		uintptr(unsafe.Pointer(title)), popup, 0, 0, 1, 1, 0, 0, 0, 0)
	if h == 0 {
		log.Printf("bar: %v", err)
		return
	}
	b.window = windows.HWND(h)
	b.target = windows.GetForegroundWindow()
	const foreground, skipOwn = 3, 2
	procSetWinEventHook.Call(foreground, foreground, 0, windows.NewCallback(foregroundChanged), 0, 0, skipOwn)
}

// foregroundChanged remembers the window the user works in, so that the text gets there after a
// click in the menu of the icon, which takes the focus.
func foregroundChanged(_, _ uintptr, window windows.HWND, _, _, _, _ uintptr) uintptr {
	switch windowClass(window) {
	case "", "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "NotifyIconOverflowWindow", "TopLevelWindowForOverflowXamlIsland",
		"XamlExplorerHostIslandWindow", "ForegroundStaging", "Windows.UI.Core.CoreWindow", barClass:
		return 0
	}
	theBar.mu.Lock()
	theBar.target = window
	theBar.mu.Unlock()
	return 0
}

// returnFocus goes back to the window the user worked in before they opened the icon's menu.
func (b *bar) returnFocus() {
	b.mu.Lock()
	target := b.target
	b.mu.Unlock()
	if target == 0 || !windows.IsWindow(target) {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for range 20 { // the menu may be closing still
		bringToFront(target)
		if windows.GetForegroundWindow() == target {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Update shows a state.
func (b *bar) Update(v barView) {
	b.mu.Lock()
	b.view = v
	b.mu.Unlock()
	procPostMessage.Call(uintptr(b.window), wmBarChanged, 0, 0)
}

func (b *bar) Close() { procPostMessage.Call(uintptr(b.window), wmClose, 0, 0) }

func barProcedure(window windows.HWND, message uint32, w, l uintptr) uintptr {
	b := theBar
	switch message {
	case wmBarChanged:
		b.change()
		return 0
	case wmTimer:
		if w == timerCheck {
			b.change() // the taskbar, the screens or a full-screen program may have changed
		} else {
			b.paint()
		}
		return 0
	case wmMouseActivate:
		const withoutActivating = 3
		return withoutActivating
	case wmSetCursor:
		const hand = 32649
		cursor, _, _ := procLoadCursor.Call(0, hand)
		procSetCursor.Call(cursor)
		return 1
	case wmMouseMove:
		hover := b.hit(l)
		track := struct {
			size, flags uint32
			window      windows.HWND
			time        uint32
		}{flags: 2, window: window}
		track.size = uint32(unsafe.Sizeof(track))
		procTrackMouse.Call(uintptr(unsafe.Pointer(&track)))
		if hover != b.hover {
			b.hover = hover
			b.paint()
		}
		return 0
	case wmMouseOut:
		b.hover, b.pressed = -1, -1
		b.paint()
		return 0
	case wmButtonDown:
		b.pressed = b.hit(l)
		return 0
	case wmButtonUp:
		if i := b.hit(l); i >= 0 && i == b.pressed {
			b.act(barActions(b.shown.State)[i])
		}
		b.pressed = -1
		return 0
	case wmDestroy:
		procPostQuit.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProc.Call(uintptr(window), uintptr(message), w, l)
	return r
}

func (b *bar) hit(position uintptr) int {
	return barHit(b.shown.State, float64(int16(position)), b.scale)
}

type monitorInfo struct {
	size       uint32
	full, work rect
	flags      uint32
}

func monitorAt(monitor uintptr) (info monitorInfo, ok bool) {
	info.size = uint32(unsafe.Sizeof(info))
	r, _, _ := procGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info, r != 0
}

// change shows what Update asked for.
func (b *bar) change() {
	b.mu.Lock()
	v := b.view
	b.mu.Unlock()
	if v.State != b.shown.State {
		b.hover, b.pressed = -1, -1
		b.begin = time.Now()
		if b.shown.State == stateIdle { // go to the screen where the user is
			const nearest = 2
			b.monitor, _, _ = procMonitorFromWindow.Call(uintptr(windows.GetForegroundWindow()), nearest)
		}
	}
	b.shown = v
	const hide, animate, check = 0, 60, 1000
	if !v.Show {
		procShowWindow.Call(uintptr(b.window), hide)
		procKillTimer.Call(uintptr(b.window), timerAnimate)
		procKillTimer.Call(uintptr(b.window), timerCheck)
		return
	}
	procSetTimer.Call(uintptr(b.window), timerCheck, check, 0)
	if _, ok := monitorAt(b.monitor); !ok {
		const primary = 1
		b.monitor, _, _ = procMonitorFromWindow.Call(0, primary)
	}
	if v.State == stateIdle {
		procKillTimer.Call(uintptr(b.window), timerAnimate)
		if b.behindFullScreen() {
			procShowWindow.Call(uintptr(b.window), hide)
			return
		}
	} else {
		procSetTimer.Call(uintptr(b.window), timerAnimate, animate, 0)
	}
	b.paint()
	const top, noSize, noMove, noActivate, show = ^uintptr(0), 1, 2, 0x10, 0x40
	procSetWindowPos.Call(uintptr(b.window), top, 0, 0, 0, 0, noSize|noMove|noActivate|show)
}

// behindFullScreen reports whether a film, game or presentation fills the bar's screen.
func (b *bar) behindFullScreen() bool {
	front := windows.GetForegroundWindow()
	info, ok := monitorAt(b.monitor)
	if front == 0 || !ok {
		return false
	}
	switch windowClass(front) {
	case "Progman", "WorkerW", "Shell_TrayWnd", "XamlExplorerHostIslandWindow", "Windows.UI.Core.CoreWindow": // the desktop
		return false
	}
	var r rect
	procGetWindowRect.Call(uintptr(front), uintptr(unsafe.Pointer(&r)))
	return r == info.full
}

// paint draws the bar at its place.
func (b *bar) paint() {
	info, ok := monitorAt(b.monitor)
	if !b.shown.Show || !ok {
		return
	}
	var dpiX, dpiY uint32
	procMonitorDPI.Call(b.monitor, 0, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
	b.scale = max(float64(dpiX)/96, 1)
	const lap = 1200 * time.Millisecond
	c := drawBar(b.shown.State, b.hover, float64(time.Since(b.begin)%lap)/float64(lap), b.scale)
	x, y := barPlace(b.shown.Position, info.work, int32(c.width), int32(c.height), int32(10*b.scale))

	header := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		rest          [6]uint32
	}{width: int32(c.width), height: -int32(c.height), planes: 1, bits: 32} // negative: from the top
	header.size = uint32(unsafe.Sizeof(header))
	screen, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screen)
	memory, _, _ := procCreateDC.Call(screen)
	defer procDeleteDC.Call(memory)
	var pixels *byte
	picture, _, _ := procCreateDIB.Call(memory, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if picture == 0 {
		return
	}
	defer procDeleteObject.Call(picture)
	copy(unsafe.Slice(pixels, len(c.pixels)), c.pixels)
	before, _, _ := procSelectObject.Call(memory, picture)
	defer procSelectObject.Call(memory, before)
	place, size, from := [2]int32{x, y}, [2]int32{int32(c.width), int32(c.height)}, [2]int32{}
	blend := [4]byte{0, 0, 0xFF, 1} // over, with the alpha of each pixel
	const byAlpha = 2
	procUpdateLayeredWindow.Call(uintptr(b.window), screen, uintptr(unsafe.Pointer(&place)), uintptr(unsafe.Pointer(&size)),
		memory, uintptr(unsafe.Pointer(&from)), 0, uintptr(unsafe.Pointer(&blend)), byAlpha)
}

// barPlace is the top left corner of the bar inside the free part of a screen.
func barPlace(position string, area rect, width, height, margin int32) (x, y int32) {
	x, y = (area.left+area.right-width)/2, (area.top+area.bottom-height)/2
	switch position {
	case "left", "top-left", "bottom-left":
		x = area.left + margin
	case "right", "top-right", "bottom-right":
		x = area.right - width - margin
	}
	switch position {
	case "top", "top-left", "top-right":
		y = area.top + margin
	case "bottom", "bottom-left", "bottom-right":
		y = area.bottom - height - margin
	}
	return x, y
}
