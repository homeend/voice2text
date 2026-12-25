package main

import (
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	procFindWindow          = user32.NewProc("FindWindowW")
	procFindWindowEx        = user32.NewProc("FindWindowExW")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procPostMessage         = user32.NewProc("PostMessageW")
	procGetWindowText       = user32.NewProc("GetWindowTextW")
)

// pages opens the settings and history pages in windows of their own.
type pages struct {
	dir string
	url func(page string) string

	mu      sync.Mutex
	target  windows.HWND    // where text picked from the history goes
	opening map[string]bool // started, but its window has no title yet
}

// pageWindow finds the page's own window.
func pageWindow(page string) windows.HWND {
	title, err := windows.UTF16PtrFromString("voice2text " + page) // the page's <title>
	if err != nil {
		return 0
	}
	// The class of Edge's windows. Explorer can keep a stand-in with the same title long after
	// a window is gone, if Edge crashed.
	class, _ := windows.UTF16PtrFromString("Chrome_WidgetWin_1")
	h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	return windows.HWND(h)
}

// anyPageWindow also finds a normal browser window that shows the page. Those add their own
// name to the title.
func anyPageWindow(page string) windows.HWND {
	if h := pageWindow(page); h != 0 {
		return h
	}
	for h := uintptr(0); ; {
		if h, _, _ = procFindWindowEx.Call(0, h, 0, 0); h == 0 {
			return 0
		}
		if strings.HasPrefix(windowTitle(windows.HWND(h)), "voice2text "+page+" ") && windows.IsWindowVisible(windows.HWND(h)) &&
			!strings.HasPrefix(windowClass(windows.HWND(h)), "Windows.Internal.") {
			return windows.HWND(h)
		}
	}
}

func windowClass(h windows.HWND) string {
	var class [256]uint16
	_, _ = windows.GetClassName(h, &class[0], int32(len(class)))
	return windows.UTF16ToString(class[:])
}

func windowTitle(h windows.HWND) string {
	var text [256]uint16
	procGetWindowText.Call(uintptr(h), uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return windows.UTF16ToString(text[:])
}

// open shows a page in an Edge window without browser controls, or in the default browser
// if Edge is missing. A window that is open already comes to the front.
func (p *pages) open(page string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if h := anyPageWindow(page); h != 0 {
		const restore = 9
		if minimized, _, _ := procIsIconic.Call(uintptr(h)); minimized != 0 {
			procShowWindow.Call(uintptr(h), restore)
		}
		runtime.LockOSThread()
		bringToFront(h)
		runtime.UnlockOSThread()
		return
	}
	if p.opening[page] {
		return
	}
	if p.opening == nil {
		p.opening = map[string]bool{}
	}
	p.opening[page] = true
	go func() {
		// The first start of Edge can take a while.
		for begin := time.Now(); !p.isOpen(page) && time.Since(begin) < 15*time.Second; {
			time.Sleep(50 * time.Millisecond)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.opening, page)
	}()
	size := map[string]string{"settings": "680,940", "history": "640,720", "setup": "560,480", "install": "560,480"}[page]
	const appPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, appPath, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		if edge, _, err := k.GetStringValue(""); err == nil && startProgram(edge, "--app="+p.url(page),
			"--user-data-dir="+filepath.Join(p.dir, "windows"), "--window-size="+size,
			"--no-first-run", "--no-default-browser-check") {
			return
		}
	}
	startProgram("rundll32.exe", "url.dll,FileProtocolHandler", p.url(page))
}

func (p *pages) isOpen(page string) bool { return anyPageWindow(page) != 0 }

func (p *pages) closePage(page string) {
	if h := pageWindow(page); h != 0 {
		const wmClose = 0x10
		procPostMessage.Call(uintptr(h), wmClose, 0, 0)
	}
}

// toggleHistory opens the history for pasting into the active window, or closes it if it is
// the active window already.
func (p *pages) toggleHistory(active windowRef) {
	if active != 0 && active == pageWindow("history") {
		p.closePage("history")
		return
	}
	p.setTarget(active)
	p.open("history")
}

// openHistoryToCopy opens the history when there is no window to paste into.
func (p *pages) openHistoryToCopy() {
	p.setTarget(0)
	p.open("history")
}

func (p *pages) setTarget(h windows.HWND) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.target = h
}

func (p *pages) getTarget() windows.HWND {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.target
}

func (p *pages) targetTitle() string {
	if h := p.getTarget(); h != 0 {
		return windowTitle(h)
	}
	return ""
}

// pasteBack closes the history and pastes the clipboard into the window it was opened from.
func (p *pages) pasteBack(keys string) error {
	target := p.getTarget()
	if target == 0 {
		return errors.New("there is no window to paste into")
	}
	p.closePage("history")
	// Windows normally goes back to the last window by itself.
	begin := time.Now()
	for windows.GetForegroundWindow() != target {
		if time.Since(begin) > 2*time.Second {
			return errors.New("the window to paste into is not active")
		}
		if time.Since(begin) > 300*time.Millisecond {
			procSetForegroundWindow.Call(uintptr(target))
		}
		time.Sleep(20 * time.Millisecond)
	}
	return pasteWith(keys)
}

func startProgram(name string, args ...string) bool {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		log.Printf("start %s: %v", name, err)
		return false
	}
	go cmd.Wait()
	return true
}
