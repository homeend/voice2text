package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sync"
)

//go:embed settings.html
var settingsPage []byte

const settingsTitle = "voice2text settings" // also the page's <title>

// settings holds the current config and changes it while the app runs.
type settings struct {
	mu       sync.Mutex
	cfg      Config
	apply    func(Config) error // takes the new shortcuts, or fails and changes nothing
	onChange func(Config)
}

func (s *settings) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *settings) Update(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg.dir = s.cfg.dir
	if err := cfg.validate(); err != nil {
		return err
	}
	if err := s.apply(cfg); err != nil {
		return err
	}
	if err := cfg.save(); err != nil {
		_ = s.apply(s.cfg)
		return err
	}
	s.cfg = cfg
	s.onChange(cfg)
	return nil
}

// settingsServer shows the settings as a web page that only this computer can reach. Every
// request needs the secret token, so other web pages can't use it.
type settingsServer struct {
	settings    *settings
	microphones func() []string
	capture     func(context.Context) (string, error)
	token       string
}

// listen starts the server and returns the page's address.
func (s *settingsServer) listen() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.token = rand.Text()
	go func() { log.Printf("settings page: %v", http.Serve(l, s.handler())) }()
	return "http://" + l.Addr().String() + "/?token=" + s.token, nil
}

func (s *settingsServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write(settingsPage)
	})
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		s.sendSettings(w, nil)
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.settings.Get()
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		dec.DisallowUnknownFields()
		err := dec.Decode(&cfg)
		if err == nil {
			err = s.settings.Update(cfg)
		}
		s.sendSettings(w, err)
	})
	mux.HandleFunc("POST /api/capture", func(w http.ResponseWriter, r *http.Request) {
		key, err := s.capture(r.Context())
		send(w, map[string]any{"key": key, "error": errorText(err)})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Token")
		if r.URL.Path == "/" {
			token = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// sendSettings always sends the settings in force, so the page can undo a refused change.
func (s *settingsServer) sendSettings(w http.ResponseWriter, err error) {
	cfg := s.settings.Get()
	labels := map[string]string{}
	for _, key := range []string{cfg.Hotkey, cfg.StopKey, cfg.CancelKey} {
		if c, err := parseChord(key); err == nil {
			labels[key] = c.label()
		}
	}
	send(w, map[string]any{
		"settings": cfg, "labels": labels, "microphones": s.microphones(), "error": errorText(err),
	})
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("settings page: %v", err)
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
