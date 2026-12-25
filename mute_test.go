package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMute(t *testing.T) {
	muted := map[string]bool{"speakers": false, "headphones": false}
	current := "speakers"
	var broken error
	m := &muter{note: filepath.Join(t.TempDir(), "muted"),
		output: func() (string, bool, error) { return current, muted[current], broken },
		set:    func(id string, on bool) error { muted[id] = on; return nil }}
	// The lock makes the test wait for the background part.
	silent := func(id string) bool { m.mu.Lock(); defer m.mu.Unlock(); return muted[id] }
	const soon = 5 * time.Millisecond
	settle := func() { time.Sleep(60 * time.Millisecond) }

	m.Start(soon)
	settle()
	if !silent("speakers") {
		t.Fatal("not muted")
	}
	current = "headphones" // plugged in during the recording
	m.Stop()
	if silent("speakers") || silent("headphones") {
		t.Error("the sound didn't come back")
	}
	if _, err := os.Stat(m.note); err == nil {
		t.Error("left the note behind")
	}

	m.Start(30 * time.Millisecond) // stopped before it began
	m.Stop()
	settle()
	if silent("headphones") {
		t.Error("muted after the recording had ended")
	}

	muted["headphones"] = true // by the user
	m.Start(soon)
	settle()
	m.Stop()
	if !silent("headphones") {
		t.Error("turned on what the user had muted")
	}
	muted["headphones"] = false

	m.Start(soon)
	settle()
	again := &muter{note: m.note, output: m.output, set: m.set} // the app died and starts again
	again.Recover()
	if muted["headphones"] {
		t.Error("still silent after a crash")
	}
	again.Recover()

	broken = errors.New("no sound card")
	again.Start(soon)
	settle()
	again.Stop()
}

// TestRealMute switches this computer's sound off for an instant.
func TestRealMute(t *testing.T) {
	if os.Getenv("VOICE2TEXT_DESKTOP") == "" {
		t.Skip("set VOICE2TEXT_DESKTOP to run")
	}
	id, before, err := defaultOutput()
	if err != nil || before {
		t.Skipf("no speakers, or muted already: %v", err)
	}
	m := newMuter(t.TempDir())
	m.Start(0)
	time.Sleep(150 * time.Millisecond)
	_, during, err1 := defaultOutput()
	m.Stop()
	_, after, err2 := defaultOutput()
	if !during || after || err1 != nil || err2 != nil {
		_ = setMuted(id, false)
		t.Errorf("%s: during %v, after %v, %v %v", id, during, after, err1, err2)
	}
}
