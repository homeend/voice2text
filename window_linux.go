package main

import (
	_ "embed"
	"errors"
	"log"
	"os"
	"os/exec"
	"sync"
	"time"
)

//go:embed window_linux.py
var pythonWindow string

// noWindow is the exit code of window_linux.py when its libraries are missing.
const noWindow = 3

// pages opens the settings and history pages in windows of their own.
type pages struct {
	dir string
	url func(page string) string

	mu       sync.Mutex
	open_    map[string]*openPage
	canPaste bool   // the history was opened with its shortcut, from another window
	token    string // lets the next window take the focus
}

type openPage struct {
	cmd  *exec.Cmd
	done chan struct{}
}

// open shows a page in its own window, or in the browser if the libraries for that are missing.
func (p *pages) open(page string) {
	p.closePage(page) // a new window is the only sure way to the front
	p.mu.Lock()
	defer p.mu.Unlock()
	size := map[string][]string{"settings": {"680", "940"}, "history": {"640", "720"}, "setup": {"560", "480"}}[page]
	cmd := exec.Command("python3", "-c", pythonWindow, "voice2text "+page, p.url(page), size[0], size[1])
	cmd.Env = append(os.Environ(), "XDG_ACTIVATION_TOKEN="+p.token, "DESKTOP_STARTUP_ID="+p.token)
	cmd.Stderr = log.Writer()
	p.token = ""
	if err := cmd.Start(); err != nil {
		log.Printf("open %s: %v", page, err)
		startProgram("xdg-open", p.url(page))
		return
	}
	w := &openPage{cmd: cmd, done: make(chan struct{})}
	if p.open_ == nil {
		p.open_ = map[string]*openPage{}
	}
	p.open_[page] = w
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		if p.open_[page] == w {
			delete(p.open_, page)
		}
		p.mu.Unlock()
		close(w.done)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == noWindow {
			startProgram("xdg-open", p.url(page))
		}
	}()
}

func (p *pages) isOpen(page string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open_[page] != nil
}

func (p *pages) closePage(page string) {
	p.mu.Lock()
	w := p.open_[page]
	p.mu.Unlock()
	if w == nil {
		return
	}
	_ = w.cmd.Process.Kill()
	<-w.done
}

// toggleHistory opens the history for pasting into the active window, or closes it.
func (p *pages) toggleHistory(token windowRef) {
	p.mu.Lock()
	isOpen := p.open_["history"] != nil
	p.token, p.canPaste = token, true
	p.mu.Unlock()
	if isOpen {
		p.closePage("history")
		return
	}
	p.open("history")
}

// openHistoryToCopy opens the history when there is no window to paste into.
func (p *pages) openHistoryToCopy() {
	p.mu.Lock()
	p.canPaste = false
	p.mu.Unlock()
	p.open("history")
}

// targetTitle can't name the window: Wayland keeps that from other programs.
func (p *pages) targetTitle() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.canPaste && p.open_["history"] != nil {
		return "the last window"
	}
	return ""
}

// pasteBack closes the history, which makes the last window active again, and pastes there.
func (p *pages) pasteBack(keys string) error {
	p.closePage("history")
	time.Sleep(300 * time.Millisecond)
	return pasteWith(keys)
}
