package main

import (
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	procFindWindow          = user32.NewProc("FindWindowW")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procPostMessage         = user32.NewProc("PostMessageW")
	procGetWindowText       = user32.NewProc("GetWindowTextW")
)

// pages opens the settings and history pages in windows of their own.
type pages struct {
	dir string
	url func(page string) string

	mu     sync.Mutex
	target windows.HWND // where text picked from the history goes
}

func pageWindow(page string) windows.HWND {
	title, err := windows.UTF16PtrFromString("voice2text " + page) // the page's <title>
	if err != nil {
		return 0
	}
	h, _, _ := procFindWindow.Call(0, uintptr(unsafe.Pointer(title)))
	return windows.HWND(h)
}

// open shows a page in an Edge window without browser controls, or in the default browser
// if Edge is missing.
func (p *pages) open(page string) {
	if h := pageWindow(page); h != 0 {
		const restore = 9
		procShowWindow.Call(uintptr(h), restore)
		procSetForegroundWindow.Call(uintptr(h))
		return
	}
	size := map[string]string{"settings": "680,940", "history": "640,720", "setup": "560,480"}[page]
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

func (p *pages) isOpen(page string) bool { return pageWindow(page) != 0 }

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
	h := p.getTarget()
	if h == 0 {
		return ""
	}
	var text [256]uint16
	procGetWindowText.Call(uintptr(h), uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return windows.UTF16ToString(text[:])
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
