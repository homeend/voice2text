package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type settingsAnswer struct {
	Settings       Config
	Labels         map[string]string
	Microphones    []string
	Key, Error     string
	Level          float64
	Target         string
	Version        string
	Autostart      bool
	Folder         string
	HistoryFolder  string `json:"history_folder"`
	HistoryFiles   int    `json:"history_files"`
	HistoryExample string `json:"history_example"`
	InVault        bool   `json:"in_vault"`
	Entries        []struct{ ID, Text string }
}

func testServer(t *testing.T) (*webServer, func(method, path, body string) settingsAnswer) {
	cfg := defaultConfig()
	cfg.dir = t.TempDir()
	set := &settings{cfg: cfg, onChange: func(Config) {}, apply: func(c Config) error {
		if c.Hotkey == "ctrl+f5" {
			return errors.New("Ctrl+F5 is taken")
		}
		return nil
	}}
	s := &webServer{
		settings: set, token: "secret",
		microphones: func() []string { return []string{"<Mic>"} },
		capture:     func(context.Context) (string, error) { return "ctrl+shift+d", nil },
		listen:      func(string) (float64, error) { return 0.5, nil },
		history:     newHistory(set.Get),
		autostart:   func() (bool, bool) { return false, true },
		pasteTarget: func() string { return "Notepad" },
	}
	return s, func(method, path, body string) (a settingsAnswer) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Token", "secret")
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
}

func TestSettingsPageChangesConfig(t *testing.T) {
	s, call := testServer(t)
	a := call("GET", "/api/settings", "")
	if a.Version != version {
		t.Errorf("version %q", a.Version)
	}
	if a.Settings.Hotkey != "win+f9" || a.Labels["win+f9"] != winLabel+"+F9" || a.Microphones[0] != "<Mic>" {
		t.Errorf("got %+v", a)
	}
	a = call("PUT", "/api/settings", `{"mode":"start_stop","stop_key":"ctrl+space"}`)
	if a.Error != "" || a.Settings.Mode != "start_stop" || a.Settings.Hotkey != "win+f9" {
		t.Errorf("got %+v", a)
	}
	saved, err := loadConfig(s.settings.cfg.dir)
	if err != nil || saved != s.settings.Get() || saved.StopKey != "ctrl+space" {
		t.Errorf("saved %+v, %v", saved, err)
	}
	for _, bad := range []string{`{"hotkey":"ctrl+f5"}`, `{"stop_key":"win+f8"}`, `{"hotkey":"q"}`, `{"other":1}`, `{`} {
		if a := call("PUT", "/api/settings", bad); a.Error == "" || a.Settings != withoutDir(saved) {
			t.Errorf("%s: got %+v", bad, a)
		}
	}
	if again, _ := loadConfig(saved.dir); again != saved {
		t.Errorf("a refused change was saved: %+v", again)
	}
	if a := call("POST", "/api/capture", ""); a.Key != "ctrl+shift+d" {
		t.Errorf("captured %+v", a)
	}
}

func TestAutostartSwitch(t *testing.T) {
	s, call := testServer(t)
	on := false
	s.autostart = func() (bool, bool) { return on, true }
	s.setAutostart = func(want bool) error {
		if want && on {
			return errors.New("twice")
		}
		on = want
		return nil
	}
	if a := call("PUT", "/api/autostart", "true"); a.Error != "" || !a.Autostart {
		t.Errorf("on: %+v", a)
	}
	if a := call("PUT", "/api/autostart", "true"); a.Error != "twice" || !a.Autostart {
		t.Errorf("a failure: %+v", a)
	}
	if a := call("PUT", "/api/autostart", "false"); a.Error != "" || a.Autostart {
		t.Errorf("off: %+v", a)
	}
}

func withoutDir(c Config) Config { c.dir = ""; return c }

func TestSettingsPageNeedsToken(t *testing.T) {
	s, _ := testServer(t)
	for _, r := range []*http.Request{
		httptest.NewRequest("GET", "/api/settings?token=secret", nil),
		httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"mode":"hold"}`)),
		httptest.NewRequest("GET", "/api/history", nil),
		httptest.NewRequest("DELETE", "/api/history", nil),
	} {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s: got %d", r.Method, r.URL, w.Code)
		}
	}
	if s.settings.Get().Mode != "toggle" {
		t.Error("a request without the token changed the settings")
	}
	for _, page := range []string{"settings.html", "history.html", "setup.html", "setup.js", "common.js", "history.js", "settings.css", "arrow.svg"} {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, httptest.NewRequest("GET", "/"+page, nil))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: got %d", page, w.Code)
		}
	}
}

func TestHistoryPage(t *testing.T) {
	s, call := testServer(t)
	var copied string
	pasted := make(chan bool, 1)
	s.copyText = func(text string) error { copied = text; return nil }
	s.pasteBack = func() { pasted <- true }
	for _, text := range []string{"one", "two", "three"} {
		if err := s.history.Add(text, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	a := call("GET", "/api/history", "")
	if len(a.Entries) != 3 || a.Entries[0].Text != "three" || a.Target != "Notepad" {
		t.Fatalf("got %+v", a)
	}
	if r := call("POST", "/api/history/"+a.Entries[1].ID+"/copy", ""); r.Error != "" || copied != "two" || len(pasted) != 0 {
		t.Errorf("copy: %+v, copied %q", r, copied)
	}
	if r := call("POST", "/api/history/"+a.Entries[2].ID+"/paste", ""); r.Error != "" || copied != "one" || !<-pasted {
		t.Errorf("paste: %+v, copied %q", r, copied)
	}
	if r := call("DELETE", "/api/history/"+a.Entries[0].ID, ""); len(r.Entries) != 2 || r.Entries[0].Text != "two" {
		t.Errorf("delete: %+v", r)
	}
	if r := call("POST", "/api/history/"+a.Entries[0].ID+"/copy", ""); r.Error == "" {
		t.Error("a deleted text was copied")
	}
	if r := call("DELETE", "/api/history", ""); len(r.Entries) != 0 || r.Error != "" {
		t.Errorf("delete all: %+v", r)
	}
	if r := call("POST", "/api/microphone-test", ""); r.Level != 0.5 {
		t.Errorf("microphone test: %+v", r)
	}
}

func TestHistoryFolder(t *testing.T) {
	s, call := testServer(t)
	if err := s.history.Add("text", time.Now()); err != nil {
		t.Fatal(err)
	}
	before := s.settings.Get().historyDir()
	vault := t.TempDir()
	if err := os.Mkdir(filepath.Join(vault, ".obsidian"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.chooseFolder = func(start string) (string, error) {
		if start != before {
			t.Errorf("starts in %s", start)
		}
		return vault, nil
	}
	send := func(folder string, move bool) settingsAnswer {
		body, _ := json.Marshal(map[string]any{"folder": folder, "move": move})
		return call("POST", "/api/history-folder", string(body))
	}
	chosen := call("POST", "/api/history-folder/choose", "")
	if chosen.Folder != filepath.Join(vault, "voice2text") {
		t.Fatalf("in a vault: %+v", chosen)
	}
	for _, bad := range []string{"notes", filepath.Join(before, "file.txt")} {
		put(t, filepath.Join(before, "file.txt"), "")
		if a := send(bad, true); a.Error == "" || s.settings.Get().HistoryDir != "" {
			t.Errorf("%s: %+v", bad, a)
		}
	}
	a := send(" \""+chosen.Folder+"\" ", true)
	if a.Error != "" || a.HistoryFolder != chosen.Folder || a.HistoryFiles != 1 || !a.InVault || len(filesIn(t, chosen.Folder)) != 1 {
		t.Errorf("moved: %+v", a)
	}
	if a := send("", false); a.HistoryFolder != before || a.HistoryFiles != 0 || a.InVault || s.settings.Get().HistoryDir != "" {
		t.Errorf("back to the usual folder: %+v", a)
	}
	a = call("PUT", "/api/settings", `{"history_format":"md","history_name":"{machine}"}`)
	if a.Error != "" || a.Settings.HistoryName != "{machine} {date} {time} {id}" || !strings.HasSuffix(a.HistoryExample, s.history.here.id+".md") {
		t.Errorf("names: %+v", a)
	}
	if a := call("PUT", "/api/settings", `{"history_name":"{what}"}`); a.Error == "" {
		t.Error("an unknown placeholder was accepted")
	}
}

func TestOldLimitBecomesEverything(t *testing.T) {
	for old, want := range map[string]int{`{"history_limit":1000}`: -1, `{"history_limit":100}`: 100, `{"history_limit":1000,"history_format":"txt"}`: 1000, `{}`: -1} {
		dir := t.TempDir()
		put(t, configPath(dir), old)
		if cfg, err := loadConfig(dir); err != nil || cfg.HistoryLimit != want {
			t.Errorf("%s: %d, %v", old, cfg.HistoryLimit, err)
		}
	}
}
