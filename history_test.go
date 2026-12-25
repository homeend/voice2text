package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func texts(h *history) (list []string) {
	entries, _ := h.Newest()
	for _, e := range entries {
		list = append(list, e.Text)
	}
	return list
}

func testHistory(t *testing.T, change func(*Config)) (*history, *Config) {
	cfg := defaultConfig()
	cfg.dir = t.TempDir()
	if change != nil {
		change(&cfg)
	}
	h := newHistory(func() Config { return cfg })
	h.here = machine{"HOME-PC", "a3f9c1"}
	return h, &cfg
}

func filesIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			name, _ := filepath.Rel(dir, path)
			names = append(names, filepath.ToSlash(name))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

var noon = time.Date(2026, 12, 25, 12, 0, 0, 0, time.Local)

func TestHistory(t *testing.T) {
	h, cfg := testHistory(t, nil)
	add := func(text string, at time.Time) {
		t.Helper()
		if err := h.Add(text, at); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		if got := texts(h); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		again := newHistory(h.cfg)
		again.Refresh()
		if got := texts(again); !reflect.DeepEqual(got, want) {
			t.Fatalf("after a restart: got %q, want %q", got, want)
		}
	}
	add("jeden", noon)
	add("dwa\nlinie", noon) // in the same second
	add("trzy <b>", noon.Add(time.Second))
	check("trzy <b>", "dwa\nlinie", "jeden")
	want := []string{"2026-12-25 12.00.00 HOME-PC-a3f9c1 (2).txt", "2026-12-25 12.00.00 HOME-PC-a3f9c1.txt", "2026-12-25 12.00.01 HOME-PC-a3f9c1.txt"}
	if got := filesIn(t, cfg.historyDir()); !reflect.DeepEqual(got, want) {
		t.Errorf("files %q", got)
	}
	if data, _ := os.ReadFile(filepath.Join(cfg.historyDir(), want[0])); string(data) != "dwa\nlinie\n" {
		t.Errorf("a text file has more than the text: %q", data)
	}

	cfg.HistoryLimit = 3
	add("cztery", noon.Add(2*time.Second))
	check("cztery", "trzy <b>", "dwa\nlinie")
	cfg.HistoryLimit = 0
	add("not kept", noon)
	check("cztery", "trzy <b>", "dwa\nlinie")

	entries, _ := h.Newest()
	middle := entries[1]
	if e, err := h.Get(middle.ID); err != nil || e.Text != "trzy <b>" {
		t.Errorf("Get: %+v, %v", e, err)
	}
	if err := h.Delete(middle.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(middle.ID); err == nil {
		t.Error("deleted an entry twice")
	}
	check("cztery", "dwa\nlinie")
	if err := h.Clear(); err != nil || len(filesIn(t, cfg.historyDir())) != 0 {
		t.Errorf("Clear: %v", err)
	}
}

func TestObsidianNotes(t *testing.T) {
	vault := t.TempDir()
	h, cfg := testHistory(t, func(c *Config) {
		c.HistoryDir, c.HistoryFormat, c.HistoryName = filepath.Join(vault, "Dictations"), "md", "{year}-{month}/{date} {time} {machine}-{id}"
	})
	if err := h.Add("Zażółć gęślą jaźń", noon); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.HistoryDir, "2026-12", "2026-12-25 12.00.00 HOME-PC-a3f9c1.md")
	data, err := os.ReadFile(path)
	if want := "---\ncreated: 2026-12-25T12:00:00\nmachine: \"HOME-PC\"\nmachine_id: \"a3f9c1\"\ntags:\n  - voice2text\n---\nZażółć gęślą jaźń\n"; err != nil || string(data) != want {
		t.Fatalf("got %q, %v", data, err)
	}

	// The user gives it another name and text in Obsidian, which writes the properties its own way.
	renamed := filepath.Join(cfg.HistoryDir, "A good idea.md")
	put(t, renamed, "---\r\ncreated: 2026-12-25T12:00\r\nmachine: HOME-PC\r\nmachine_id: a3f9c1\r\ntags: [idea]\r\n---\r\nEdited\r\n\r\n---\r\n\r\ntext")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// Other notes, also in Obsidian's own folders, are none of the app's business.
	others := map[string]string{
		"My note.md": "# Mine", "2026-12-25.md": "daily", "list.txt": "milk", "2026-12-25 12.00.00 call.txt": "no id",
		"props.md": "---\ncreated: 2026-12-25T12:00:00\n---\nmine too", ".trash/2026-12-25 12.00.00 HOME-PC-a3f9c1.md": "deleted", "broken.md": "---\nno end",
	}
	for name, content := range others {
		put(t, filepath.Join(cfg.HistoryDir, name), content)
	}
	h.Refresh()
	entries, _ := h.Newest()
	if len(entries) != 1 || entries[0].Text != "Edited\n\n---\n\ntext" || entries[0].Machine != "HOME-PC" || !entries[0].Time.Equal(noon) {
		t.Fatalf("got %+v", entries)
	}
	if err := h.Clear(); err != nil {
		t.Fatal(err)
	}
	for name, content := range others {
		if data, _ := os.ReadFile(filepath.Join(cfg.HistoryDir, name)); string(data) != content {
			t.Errorf("%s was touched", name)
		}
	}
	if _, err := os.Stat(renamed); err == nil {
		t.Error("the renamed note was not deleted")
	}
}

func TestTwoComputersShareAFolder(t *testing.T) {
	shared := t.TempDir()
	home, cfg := testHistory(t, func(c *Config) { c.HistoryDir = shared })
	work, workCfg := testHistory(t, func(c *Config) { c.HistoryDir, c.HistoryFormat = shared, "md" })
	work.here = machine{"HOME-PC", "0b7d22"} // even with the same name
	for i, text := range []string{"one", "two", "three"} {
		at := noon.Add(time.Duration(i) * time.Minute)
		if err := home.Add("home "+text, at); err != nil {
			t.Fatal(err)
		}
		if err := work.Add("work "+text, at); err != nil {
			t.Fatal(err)
		}
	}
	home.Refresh()
	if got := texts(home); len(got) != 6 || !reflect.DeepEqual(got, texts(work)) {
		t.Errorf("home sees %q, work %q", got, texts(work))
	}
	cfg.HistoryLimit = 2
	if err := home.Add("home four", noon.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := texts(home); !slices.Contains(got, "work one") || slices.Contains(got, "home two") || home.Own() != 2 {
		t.Errorf("the limit deleted the wrong files: %q", got)
	}
	workCfg.HistoryName = "{id} {date} {time}" // files with older names stay known
	work.Refresh()
	if err := work.Clear(); err != nil {
		t.Fatal(err)
	}
	if got := texts(work); !reflect.DeepEqual(got, []string{"home four", "home three"}) {
		t.Errorf("after deleting all on one computer: %q", got)
	}
}

func TestHistoryFolderAway(t *testing.T) {
	base := t.TempDir()
	h, cfg := testHistory(t, func(c *Config) { c.HistoryDir = filepath.Join(base, "drive", "notes") })
	put(t, filepath.Join(base, "drive"), "a file, so that the folder can't exist")
	if err := h.Add("while offline", noon); err != nil {
		t.Fatal(err)
	}
	if got := texts(h); !reflect.DeepEqual(got, []string{"while offline"}) {
		t.Errorf("not shown: %q", got)
	}
	if err := os.Remove(filepath.Join(base, "drive")); err != nil {
		t.Fatal(err)
	}
	h.Refresh()
	if got := filesIn(t, cfg.HistoryDir); len(got) != 1 || len(filesIn(t, cfg.waitingDir())) != 0 || len(texts(h)) != 1 {
		t.Errorf("after it came back: %q, %q", got, texts(h))
	}
}

func TestMoveHistory(t *testing.T) {
	h, cfg := testHistory(t, func(c *Config) { c.HistoryName = "{month}/" + defaultHistoryName })
	before := cfg.historyDir()
	for i := range 3 {
		if err := h.Add("mine", noon.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	other := "2026-12-25 12.00.00 WORK-0b7d22.txt"
	put(t, filepath.Join(before, other), "from work")
	put(t, filepath.Join(before, "todo.txt"), "not ours")
	cfg.HistoryDir = filepath.Join(before, "inside") // the hardest case
	put(t, filepath.Join(cfg.HistoryDir, "12", "2026-12-25 12.00.00 HOME-PC-a3f9c1.txt"), "another text with this name")
	if n, err := h.MoveFrom(before); n != 3 || err != nil {
		t.Fatalf("moved %d, %v", n, err)
	}
	if got := filesIn(t, before); len(got) != 6 || !slices.Contains(got, other) || !slices.Contains(got, "todo.txt") ||
		!slices.Contains(got, "inside/12/2026-12-25 12.00.00 HOME-PC-a3f9c1 (2).txt") {
		t.Errorf("files: %q", got)
	}
	if got := texts(h); len(got) != 4 {
		t.Errorf("shown: %q", got)
	}
}

func TestImportOldHistory(t *testing.T) {
	h, cfg := testHistory(t, nil)
	old := filepath.Join(cfg.dir, "history.jsonl")
	content := "\n" + `{"id":1,"time":"2026-12-25T01:58:46.2850401+01:00","text":"pierwszy\nz linią"}` + "\n\n" +
		`{"id":2,"time":"2026-12-25T08:15:20+01:00","text":"drugi"}` + "\n" + `{"id":3,"te`
	put(t, old, content)
	for range 2 { // the second time as if the first one had been cut off before the end
		if err := h.importOld(old); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(old); err == nil {
			t.Error("the old file is still there")
		}
		h.Refresh()
		if got := texts(h); !reflect.DeepEqual(got, []string{"drugi", "pierwszy\nz linią"}) {
			t.Fatalf("got %q", got)
		}
		put(t, old, content)
	}
}

func TestHistoryTellsAboutChanges(t *testing.T) {
	h, cfg := testHistory(t, nil)
	h.Refresh()
	for what, change := range map[string]func(){
		"a new dictation": func() { _ = h.Add("text", noon) },
		"a file from another computer": func() {
			put(t, filepath.Join(cfg.historyDir(), "2026-12-25 13.00.00 WORK-0b7d22.txt"), "synced")
		},
	} {
		_, version := h.Newest()
		done := make(chan bool)
		go func() { h.Wait(t.Context(), version); close(done) }()
		select {
		case <-done:
			t.Fatalf("%s: did not wait", what)
		case <-time.After(50 * time.Millisecond):
		}
		change()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: no signal", what)
		}
	}
	if len(texts(h)) != 2 {
		t.Errorf("got %q", texts(h))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, version := h.Newest()
	h.Wait(ctx, version) // returns when the window is closed
}

func TestFileNames(t *testing.T) {
	for pattern, want := range map[string]string{
		"":                        "{date} {time} {id}",
		"{machine}":               "{machine} {date} {time} {id}",
		"{date} {time} {machine}": "{date} {time} {machine}-{id}",
		`{year}\{date}`:           "{year}/{date} {time} {id}",
		"{id}/note":               "{id}/note {date} {time} {id}",
		defaultHistoryName:        defaultHistoryName,
	} {
		if got := completeName(pattern); got != want {
			t.Errorf("%q becomes %q, want %q", pattern, got, want)
		}
		if err := checkName(want); err != nil {
			t.Errorf("%q: %v", want, err)
		}
	}
	for _, bad := range []string{"{date} {time} {id} {user}", "{date} {time}{id}x", "a:b {date} {time} {id}", "../{date} {time} {id}",
		"/{date} {time} {id}", "{date} {time} {id}.", "#{date} {time} {id}", strings.Repeat("x", 150) + "{date} {time} {id}"} {
		if err := checkName(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	m := machine{"PC-abc123", "a3f9c1"} // the name looks like an id
	for _, pattern := range []string{defaultHistoryName, "{id} {machine} {date} {time}", "Dictation {date}_{time}_{id}", "{machine} {id} {date} {time} {id}"} {
		name := noteName(pattern, noon, m)
		if p, ok := parseName(name, "an older pattern", m.id); !ok || p.id != m.id || !p.time.Equal(noon) {
			t.Errorf("%q after the pattern changed: %+v, %v", name, p, ok)
		}
		p, ok := parseName(name+" (12)", pattern, "")
		if !ok || p.id != m.id || !p.time.Equal(noon) || p.copy != 12 || strings.Contains(pattern, "{machine}") && p.machine != m.name {
			t.Errorf("%q: %+v, %v", name, p, ok)
		}
	}
	dir := t.TempDir()
	first := thisMachine(dir)
	if first != thisMachine(dir) || first.name == "" || !idInName.MatchString(first.id) {
		t.Errorf("this computer: %+v", first)
	}
}
