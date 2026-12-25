package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os/exec"
	"sync"
)

//go:embed bar_linux.py
var pythonBar string

// bar runs bar_linux.py, which starts when there is something to show for the first time.
type bar struct {
	act func(event)

	mu       sync.Mutex
	input    io.WriteCloser // nil: not running
	shown    barView
	unusable bool // its libraries are missing, or the desktop can't show it
}

// newBar makes the bar, hidden. Act gets what the user clicks.
func newBar(act func(event)) *bar { return &bar{act: act} }

var (
	stateNames  = map[state]string{stateIdle: "idle", stateRecording: "recording", stateWorking: "working"}
	actionNames = map[event]string{keyStart: "start", keyStop: "stop", keyCancel: "cancel"}
)

// Update shows a state.
func (b *bar) Update(v barView) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unusable || b.input == nil && !v.Show || b.input != nil && v == b.shown {
		return
	}
	if b.input == nil {
		if err := b.start(); err != nil {
			log.Printf("bar: %v", err)
			b.unusable = true
			return
		}
	}
	var actions []string
	for _, a := range barActions(v.State) {
		actions = append(actions, actionNames[a])
	}
	line, _ := json.Marshal(map[string]any{"state": stateNames[v.State], "show": v.Show, "position": v.Position, "actions": actions})
	if _, err := b.input.Write(append(line, '\n')); err != nil {
		log.Printf("bar: %v", err)
	}
	b.shown = v
}

func (b *bar) start() error { // needs mu
	cmd := exec.Command("python3", "-c", pythonBar)
	cmd.Stderr = log.Writer()
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	b.input = input
	go func() {
		for lines := bufio.NewScanner(output); lines.Scan(); {
			for a, name := range actionNames {
				if name == lines.Text() {
					b.act(a)
				}
			}
		}
		err := cmd.Wait()
		b.mu.Lock()
		defer b.mu.Unlock()
		b.input = nil // the next change starts it again
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == noWindow {
			b.unusable = true
		} else if err != nil {
			log.Printf("bar: %v", err)
		}
	}()
	return nil
}

// returnFocus has nothing to do: the desktop's own menu gives the focus back.
func (b *bar) returnFocus() {}

func (b *bar) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.input != nil {
		b.input.Close() // ends it
	}
}
