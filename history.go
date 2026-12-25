package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type entry struct {
	ID        string // made from the path
	Time      time.Time
	Text      string
	Machine   string // name of the computer
	MachineID string

	path string
	copy int
}

// history keeps each dictation in a file of its own. The folder can be shared with other
// computers and other programs, so it can change at any time.
type history struct {
	cfg  func() Config
	here machine

	mu      sync.Mutex
	entries []entry // oldest first
	version int     // counts changes of entries
	changed chan struct{}
	files   map[string]knownFile
}

// knownFile saves reading a file again that didn't change.
type knownFile struct {
	size     int64
	modified time.Time
	entry    entry
	ours     bool // made by the app, on any computer
}

func newHistory(cfg func() Config) *history {
	return &history{cfg: cfg, here: thisMachine(cfg().dir), changed: make(chan struct{}), files: map[string]knownFile{}}
}

func (c Config) historyDir() string {
	if c.HistoryDir != "" {
		return c.HistoryDir
	}
	return filepath.Join(c.dir, "history")
}

// waitingDir takes new files while the history folder can't be reached, for example because a
// network drive is offline.
func (c Config) waitingDir() string { return filepath.Join(c.dir, "history-waiting") }

// Add stores a dictation and deletes this computer's oldest ones above the limit.
func (h *history) Add(text string, t time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	cfg := h.cfg()
	if cfg.HistoryLimit == 0 {
		return nil
	}
	name := filepath.FromSlash(noteName(cfg.HistoryName, t, h.here)) + "." + cfg.HistoryFormat
	content := noteContent(cfg.HistoryFormat, text, t, h.here)
	if err := writeNew(filepath.Join(cfg.historyDir(), name), content, false); err != nil {
		log.Printf("history folder: %v; keeping the text until it is back", err)
		if err := writeNew(filepath.Join(cfg.waitingDir(), name), content, false); err != nil {
			return err
		}
	}
	h.scan()
	own := h.own()
	if cfg.HistoryLimit > 0 && len(own) > cfg.HistoryLimit {
		return h.remove(own[:len(own)-cfg.HistoryLimit])
	}
	return nil
}

// writeNew never replaces a file: it adds a number to the name if that is taken. With
// sameIsFine, a file with the same content counts as written.
func writeNew(path string, content []byte, sameIsFine bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	ending := filepath.Ext(path)
	base := strings.TrimSuffix(path, ending)
	for n := 2; ; n++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.Write(content)
			if err = errors.Join(err, f.Close()); err != nil {
				_ = os.Remove(path)
			}
			return err
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if sameIsFine {
			if there, err := os.ReadFile(path); err == nil && bytes.Equal(there, content) {
				return nil
			}
		}
		path = fmt.Sprintf("%s (%d)%s", base, n, ending)
	}
}

// moveFiles moves entries to another folder and keeps their subfolders.
func moveFiles(entries []entry, from, to string) (moved int, err error) {
	var errs []error
	for _, e := range entries {
		name, err := filepath.Rel(from, e.path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		content, err := os.ReadFile(e.path)
		if err == nil {
			err = writeNew(filepath.Join(to, name), content, true)
		}
		if err == nil {
			err = os.Remove(e.path)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		moved++
		if parent := filepath.Dir(e.path); parent != filepath.Clean(from) {
			_ = os.Remove(parent) // only works when it is empty
		}
	}
	return moved, errors.Join(errs...)
}

// Refresh looks for files that came, changed or went.
func (h *history) Refresh() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.scan()
}

// scan needs mu.
func (h *history) scan() {
	cfg := h.cfg()
	seen := map[string]knownFile{}
	waiting, _ := h.read(cfg.waitingDir(), seen)
	if len(waiting) > 0 {
		if n, err := moveFiles(waiting, cfg.waitingDir(), cfg.historyDir()); n > 0 {
			log.Printf("history: moved %d waiting files, %v", n, err)
			clear(seen)
			waiting, _ = h.read(cfg.waitingDir(), seen)
		}
	}
	entries, err := h.read(cfg.historyDir(), seen)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("history: %v", err)
	}
	entries = append(entries, waiting...)
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.copy, b.copy), cmp.Compare(a.path, b.path))
	})
	h.files = seen
	if !slices.Equal(entries, h.entries) {
		h.entries = entries
		h.version++
		close(h.changed)
		h.changed = make(chan struct{})
	}
}

// read lists the app's files in a folder. Everything else in there is left alone.
func (h *history) read(dir string, seen map[string]knownFile) (entries []entry, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil // one folder that can't be read
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") { // .obsidian, .git, .trash
				return filepath.SkipDir
			}
			return nil
		}
		ending := strings.ToLower(filepath.Ext(path))
		if ending != ".txt" && ending != ".md" {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return nil
		}
		known, ok := h.files[path]
		if !ok || known.size != info.Size() || !known.modified.Equal(info.ModTime()) {
			fresh, err := h.readFile(path, ending)
			if err != nil && !ok {
				return nil // for example still being written by a sync program
			}
			if err == nil {
				known = knownFile{info.Size(), info.ModTime(), fresh, fresh.ID != ""}
			}
		}
		seen[path] = known
		if known.ours && known.entry.Text != "" {
			entries = append(entries, known.entry)
		}
		return nil
	})
	return entries, err
}

// readFile returns an empty entry for a file that isn't the app's.
func (h *history) readFile(path, ending string) (entry, error) {
	name, named := parseName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), h.cfg().HistoryName, h.here.id)
	if !named && ending != ".md" {
		return entry{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return entry{}, err
	}
	e := entry{Time: name.time, Machine: name.machine, MachineID: name.id, copy: name.copy, path: path}
	text := string(data)
	if ending == ".md" {
		// The properties also identify a note that got another name in Obsidian.
		var properties map[string]string
		properties, text = readNote(text)
		id := properties["machine_id"]
		t, timed := parseNoteTime(properties["created"])
		if !named && (id == "" || !timed) {
			return entry{}, nil
		}
		if timed && (!named || t.Truncate(time.Minute) != e.Time.Truncate(time.Minute)) {
			e.Time = t
		}
		e.MachineID, e.Machine = cmp.Or(id, e.MachineID), cmp.Or(properties["machine"], e.Machine)
	}
	if e.Machine == "" {
		e.Machine = e.MachineID
		if e.MachineID == h.here.id {
			e.Machine = h.here.name
		}
	}
	e.Text = strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"))
	sum := sha256.Sum256([]byte(path))
	e.ID = hex.EncodeToString(sum[:])[:20]
	return e, nil
}

// own lists the entries that this computer made. It needs mu.
func (h *history) own() []entry {
	return slices.DeleteFunc(slices.Clone(h.entries), func(e entry) bool { return e.MachineID != h.here.id })
}

// Own counts the entries that this computer made.
func (h *history) Own() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.own())
}

// Newest returns all entries, latest first, and their version.
func (h *history) Newest() ([]entry, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := slices.Clone(h.entries)
	slices.Reverse(list)
	return list, h.version
}

// Wait returns when there is another version than the given one. Files from other computers
// give no signal, least of all on network drives, so it also looks for them.
func (h *history) Wait(ctx context.Context, version int) {
	const often = 2 * time.Second
	for pause := often; ; {
		h.mu.Lock()
		now, changed := h.version, h.changed
		h.mu.Unlock()
		if now != version {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-time.After(pause):
			begin := time.Now()
			h.Refresh()
			pause = max(often, 20*time.Since(begin)) // a slow or large folder
		}
	}
}

func (h *history) Get(id string) (entry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.entries {
		if e.ID == id {
			return e, nil
		}
	}
	return entry{}, errors.New("that text is no longer in the history")
}

func (h *history) Delete(id string) error {
	e, err := h.Get(id)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.remove([]entry{e})
}

// Clear deletes this computer's entries. Those of others stay.
func (h *history) Clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.remove(h.own())
}

// remove needs mu.
func (h *history) remove(entries []entry) error {
	var errs []error
	for _, e := range entries {
		if err := os.Remove(e.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	h.scan()
	return errors.Join(errs...)
}

// MoveFrom brings this computer's files from the folder that was used before.
func (h *history) MoveFrom(dir string) (moved int, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	to := h.cfg().historyDir()
	if filepath.Clean(dir) == filepath.Clean(to) {
		return 0, nil
	}
	files, err := h.read(dir, map[string]knownFile{})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	inside := filepath.Clean(to) + string(filepath.Separator)
	files = slices.DeleteFunc(files, func(e entry) bool {
		return e.MachineID != h.here.id || strings.HasPrefix(e.path, inside)
	})
	moved, err = moveFiles(files, dir, to)
	h.scan()
	return moved, err
}

// importOld turns the single file of versions before 0.2 into one file per dictation.
func (h *history) importOld(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg := h.cfg()
	count := 0
	for line := range bytes.Lines(data) {
		var e struct {
			Time time.Time `json:"time"`
			Text string    `json:"text"`
		}
		// A crash could cut a line short.
		if json.Unmarshal(line, &e) != nil || strings.TrimSpace(e.Text) == "" {
			continue
		}
		t := e.Time.Local()
		file := filepath.Join(cfg.historyDir(), filepath.FromSlash(noteName(cfg.HistoryName, t, h.here))+"."+cfg.HistoryFormat)
		if err := writeNew(file, noteContent(cfg.HistoryFormat, e.Text, t, h.here), true); err != nil {
			return err // the old file stays, and the next start tries again
		}
		count++
	}
	log.Printf("history: %d dictations have their own files now", count)
	return os.Remove(path) // or deleted texts would live on in it
}
