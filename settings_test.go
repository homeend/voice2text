package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type settingsAnswer struct {
	Settings    Config
	Labels      map[string]string
	Microphones []string
	Key, Error  string
}

func testServer(t *testing.T) (*settingsServer, func(method, path, body string) settingsAnswer) {
	cfg := defaultConfig()
	cfg.dir = t.TempDir()
	set := &settings{cfg: cfg, onChange: func(Config) {}, apply: func(c Config) error {
		if c.Hotkey == "ctrl+f5" {
			return errors.New("Ctrl+F5 is taken")
		}
		return nil
	}}
	s := &settingsServer{
		settings: set, token: "secret",
		microphones: func() []string { return []string{"<Mic>"} },
		capture:     func(context.Context) (string, error) { return "ctrl+shift+d", nil },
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
	if a.Settings.Hotkey != "win+f9" || a.Labels["win+f9"] != "Win+F9" || a.Labels["esc"] != "Esc" || a.Microphones[0] != "<Mic>" {
		t.Errorf("got %+v", a)
	}
	a = call("PUT", "/api/settings", `{"mode":"start_stop","stop_key":"space"}`)
	if a.Error != "" || a.Settings.Mode != "start_stop" || a.Settings.Hotkey != "win+f9" {
		t.Errorf("got %+v", a)
	}
	saved, err := loadConfig(s.settings.cfg.dir)
	if err != nil || saved != s.settings.Get() || saved.StopKey != "space" {
		t.Errorf("saved %+v, %v", saved, err)
	}
	for _, bad := range []string{`{"hotkey":"ctrl+f5"}`, `{"stop_key":"esc"}`, `{"hotkey":"q"}`, `{"other":1}`, `{`} {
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

func withoutDir(c Config) Config { c.dir = ""; return c }

func TestSettingsPageNeedsToken(t *testing.T) {
	s, _ := testServer(t)
	for _, r := range []*http.Request{
		httptest.NewRequest("GET", "/", nil),
		httptest.NewRequest("GET", "/?token=wrong", nil),
		httptest.NewRequest("GET", "/api/settings?token=secret", nil),
		httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"mode":"hold"}`)),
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
}
