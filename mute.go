package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// muter silences the speakers during a recording and gives the sound back afterwards.
type muter struct {
	note   string                                    // file that remembers the muted device, in case the app dies
	output func() (id string, muted bool, err error) // the speakers in use
	set    func(id string, muted bool) error

	mu    sync.Mutex
	turn  int    // counts calls, so a late start can see that it is over
	muted string // the device that is silent because of us, or ""
}

func newMuter(dir string) *muter {
	return &muter{note: filepath.Join(dir, "muted"), output: defaultOutput, set: setMuted}
}

// Start mutes after a delay, so that the app's own sound can still be heard.
func (m *muter) Start(delay time.Duration) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	go func() {
		time.Sleep(delay)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.turn != turn || m.muted != "" {
			return
		}
		id, already, err := m.output()
		if err != nil || already { // the user's own mute stays when the recording ends
			if err != nil {
				log.Printf("mute: %v", err)
			}
			return
		}
		if err := os.WriteFile(m.note, []byte(id), 0o600); err != nil {
			log.Printf("mute: %v", err)
			return // without the note, the computer could stay silent
		}
		m.muted = id
		if err := m.set(id, true); err != nil {
			log.Printf("mute: %v", err)
			m.restore()
		}
	}()
}

// Stop gives the sound back, if Start took it.
func (m *muter) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turn++
	m.restore()
}

// Recover gives the sound back if the app died during a recording.
func (m *muter) Recover() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, err := os.ReadFile(m.note); err == nil {
		m.muted = string(id)
		m.restore()
	}
}

// restore needs mu.
func (m *muter) restore() {
	if m.muted == "" {
		return
	}
	if err := m.set(m.muted, false); err != nil {
		log.Printf("sound back on: %v", err)
	}
	m.muted = ""
	_ = os.Remove(m.note)
}
