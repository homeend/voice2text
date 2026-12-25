package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

//go:embed ui
var uiFiles embed.FS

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

// webServer serves the settings and history windows, which are web pages only this computer
// can reach. Everything but the static files needs the secret token, so other web pages
// can't read the history or change settings.
type webServer struct {
	settings    *settings
	history     *history
	setup       *installer
	microphones func() []string
	listen      func(microphone string) (float64, error) // records briefly, returns the peak level
	capture     func(context.Context) (string, error)    // waits for a shortcut
	copyText    func(string) error                       //
	pasteTarget func() string                            // title of the window to paste into, or ""
	pasteBack   func()                                   // closes the history and pastes there
	closePage   func(page string)                        //
	leaveSetup  func()                                   // goes from the setup window to the settings
	quit        func()                                   // ends the app
	routes      func(api *http.ServeMux)                 // more of them, or nil
	base, token string
}

func (s *webServer) start() error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.base, s.token = "http://"+l.Addr().String(), rand.Text()
	go func() { log.Printf("windows: %v", http.Serve(l, s.handler())) }()
	return nil
}

// url is the address of "settings" or "history".
func (s *webServer) url(page string) string { return s.base + "/" + page + ".html?token=" + s.token }

func (s *webServer) handler() http.Handler {
	files, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		panic(err) // the folder is part of the program
	}
	api := http.NewServeMux()
	api.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		s.sendSettings(w, nil)
	})
	api.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.settings.Get()
		err := readJSON(w, r, &cfg)
		if err == nil {
			err = s.settings.Update(cfg)
		}
		s.sendSettings(w, err)
	})
	api.HandleFunc("GET /api/setup", func(w http.ResponseWriter, r *http.Request) { s.sendSetup(w) })
	api.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		s.setup.Start()
		s.sendSetup(w)
	})
	api.HandleFunc("POST /api/setup/stop", func(w http.ResponseWriter, r *http.Request) {
		s.setup.Stop()
		s.sendSetup(w)
	})
	// These two are for users who change their mind.
	api.HandleFunc("POST /api/setup/quit", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"error": ""})
		go s.quit()
	})
	api.HandleFunc("POST /api/setup/uninstall", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"error": errorText(startUninstall())})
	})
	api.HandleFunc("POST /api/setup/settings", func(w http.ResponseWriter, r *http.Request) {
		go s.leaveSetup() // it can close the window that is waiting for this answer
		send(w, map[string]any{"error": ""})
	})
	api.HandleFunc("POST /api/capture", func(w http.ResponseWriter, r *http.Request) {
		key, err := s.capture(r.Context())
		send(w, map[string]any{"key": key, "error": errorText(err)})
	})
	api.HandleFunc("POST /api/microphone-test", func(w http.ResponseWriter, r *http.Request) {
		level, err := s.listen(s.settings.Get().Microphone)
		send(w, map[string]any{"level": level, "error": errorText(err)})
	})
	api.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		s.sendHistory(w, nil)
	})
	api.HandleFunc("DELETE /api/history", func(w http.ResponseWriter, r *http.Request) {
		s.sendHistory(w, s.history.Clear())
	})
	api.HandleFunc("DELETE /api/history/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err == nil {
			err = s.history.Delete(id)
		}
		s.sendHistory(w, err)
	})
	// Ids are strings here: they are too large for JavaScript numbers.
	api.HandleFunc("POST /api/history/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err == nil {
			err = s.use(id, r.PathValue("action"))
		}
		send(w, map[string]any{"error": errorText(err)})
	})
	api.HandleFunc("POST /api/close/{page}", func(w http.ResponseWriter, r *http.Request) {
		s.closePage(r.PathValue("page"))
		send(w, map[string]any{"error": ""})
	})
	if s.routes != nil {
		s.routes(api)
	}
	static := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			static.ServeHTTP(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(s.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func (s *webServer) use(id int64, action string) error {
	e, err := s.history.Get(id)
	if err != nil {
		return err
	}
	if action != "copy" && action != "paste" {
		return errors.New("unknown action")
	}
	if err := s.copyText(e.Text); err != nil {
		return err
	}
	if action == "paste" {
		// In the background, because it closes the window that is waiting for this answer.
		go s.pasteBack()
	}
	return nil
}

// keyLabels are the shortcuts for people. Keys that are switched off have none.
func keyLabels(cfg Config) map[string]string {
	labels := map[string]string{}
	for _, key := range []string{cfg.Hotkey, cfg.StopKey, cfg.CancelKey, cfg.HistoryKey} {
		if c, err := parseChord(key); err == nil {
			labels[key] = c.label()
		}
	}
	return labels
}

// sendSettings always sends the settings in force, so the page can undo a refused change.
func (s *webServer) sendSettings(w http.ResponseWriter, err error) {
	cfg := s.settings.Get()
	send(w, map[string]any{
		"settings": cfg, "labels": keyLabels(cfg), "microphones": s.microphones(), "error": errorText(err),
		"system": runtime.GOOS, "version": version,
	})
}

func (s *webServer) sendSetup(w http.ResponseWriter) {
	parts, running := s.setup.Status()
	cfg := s.settings.Get()
	send(w, map[string]any{
		"parts": parts, "running": running, "ready": s.setup.Ready(), "note": setupNote(),
		"installed": isInstalled(),
		"settings":  cfg, "labels": keyLabels(cfg), "system": runtime.GOOS,
	})
}

func (s *webServer) sendHistory(w http.ResponseWriter, err error) {
	type item struct {
		ID   string `json:"id"`
		Time int64  `json:"time"`
		Text string `json:"text"`
	}
	items := []item{}
	for _, e := range s.history.Newest() {
		items = append(items, item{strconv.FormatInt(e.ID, 10), e.Time.UnixMilli(), e.Text})
	}
	send(w, map[string]any{"entries": items, "target": s.pasteTarget(), "error": errorText(err)})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("windows: %v", err)
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
