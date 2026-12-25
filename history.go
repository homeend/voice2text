package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"sync"
	"time"
)

type entry struct {
	ID   int64     `json:"id"` // creation time in nanoseconds, made unique
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

// history keeps past transcriptions in a file, one JSON object per line, oldest first.
type history struct {
	path    string
	mu      sync.Mutex
	entries []entry
}

func openHistory(path string) (*history, error) {
	h := &history{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	for line := range bytes.Lines(data) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue // Add writes one before each entry
		}
		var e entry
		// A crash can cut the last line short. Losing it is better than losing them all.
		if err := json.Unmarshal(line, &e); err != nil {
			log.Printf("history: skipping a damaged line: %v", err)
			continue
		}
		h.entries = append(h.entries, e)
	}
	return h, nil
}

// Add stores a transcription and drops the oldest ones above limit. Limit 0 stores nothing.
func (h *history) Add(text string, limit int) error {
	if limit == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	e := entry{ID: now.UnixNano(), Time: now, Text: text}
	if n := len(h.entries); n > 0 && e.ID <= h.entries[n-1].ID {
		e.ID = h.entries[n-1].ID + 1
	}
	if len(h.entries) >= limit {
		kept := h.entries[len(h.entries)-limit+1:]
		return h.replace(append(slices.Clone(kept), e))
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// Starting with a line break keeps this entry whole if the last write was cut short.
	_, err = f.Write(append(append([]byte{'\n'}, line...), '\n'))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	h.entries = append(h.entries, e)
	return nil
}

// Newest returns all entries, latest first.
func (h *history) Newest() []entry {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := slices.Clone(h.entries)
	slices.Reverse(list)
	return list
}

func (h *history) Get(id int64) (entry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.entries {
		if e.ID == id {
			return e, nil
		}
	}
	return entry{}, fmt.Errorf("that text is no longer in the history")
}

func (h *history) Delete(id int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.replace(slices.DeleteFunc(slices.Clone(h.entries), func(e entry) bool { return e.ID == id }))
}

func (h *history) Clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.replace(nil)
}

// replace rewrites the file. It needs mu.
func (h *history) replace(entries []entry) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, h.path); err != nil {
		return err
	}
	h.entries = entries
	return nil
}
