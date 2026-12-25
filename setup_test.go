package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func testArchive(t *testing.T, files map[string]string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	w := tar.NewWriter(gz)
	for name, text := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestUnpackEngine(t *testing.T) {
	dir := t.TempDir()
	archive := testArchive(t, map[string]string{"top/engine.dll": "one", "top/licenses/ggml/LICENSE": "MIT"})
	files := fstest.MapFS{engineArchive: {Data: archive}, "runtime.dll": {Data: []byte("vc")}, ".gitkeep": {}}
	first, err := unpackEngine(files, dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"engine.dll": "one", "licenses/ggml/LICENSE": "MIT", "runtime.dll": "vc"} {
		if got, err := os.ReadFile(filepath.Join(first, name)); err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	if again, err := unpackEngine(files, dir); err != nil || again != first {
		t.Errorf("second start: got %s, %v; want %s", again, err, first)
	}
	files["runtime.dll"] = &fstest.MapFile{Data: []byte("vc 2")}
	second, err := unpackEngine(files, dir)
	if err != nil || second == first {
		t.Errorf("new version: got %s, %v", second, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 1 || left[0] != second {
		t.Errorf("left behind: %v", left)
	}

	bad := fstest.MapFS{engineArchive: {Data: testArchive(t, map[string]string{"top/../../evil": "x"})}}
	if got, err := unpackEngine(bad, dir); err == nil {
		t.Errorf("unpacked a file outside the folder into %s", got)
	}
	if _, err := unpackEngine(fstest.MapFS{}, dir); err == nil || !strings.Contains(err.Error(), "build.ps1") {
		t.Errorf("without an engine: %v", err)
	}
}

func TestDownload(t *testing.T) {
	content := []byte(strings.Repeat("0123456789", 100_000))
	sum := sha256.Sum256(content)
	requests := 0
	ranges := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if !ranges {
			r.Header.Del("Range")
		}
		if requests == 1 { // the connection breaks in the middle
			w.Header().Set("Content-Length", "1000000")
			_, _ = w.Write(content[:400_000])
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()
	d := download{"model", server.URL, int64(len(content)), hex.EncodeToString(sum[:])}
	check := func(what, dir string) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(dir, "model")); err != nil || !bytes.Equal(got, content) {
			t.Errorf("%s: got %d bytes, %v", what, len(got), err)
		}
		if _, err := os.Stat(filepath.Join(dir, "model.part")); err == nil {
			t.Errorf("%s: left the partial file behind", what)
		}
	}

	dir := t.TempDir()
	last := int64(0)
	if err := d.get(t.Context(), dir, "", func(n int64) { last = n }); err != nil {
		t.Fatal(err)
	}
	check("broken connection", dir)
	if requests != 2 || last != d.size {
		t.Errorf("%d requests, progress %d", requests, last)
	}

	ranges = false
	restarted := t.TempDir()
	if err := os.WriteFile(filepath.Join(restarted, "model.part"), content[:500], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.get(t.Context(), restarted, "", func(int64) {}); err != nil {
		t.Fatal(err)
	}
	check("server without ranges", restarted)

	requests = 5
	reused := t.TempDir()
	if err := d.get(t.Context(), reused, filepath.Join(dir, "model"), func(int64) {}); err != nil || requests != 5 {
		t.Errorf("reuse: %v, %d requests", err, requests)
	}
	check("reuse", reused)

	d.sha256 = strings.Repeat("0", 64)
	damaged := t.TempDir()
	if err := d.get(t.Context(), damaged, "", func(int64) {}); err == nil || d.present(damaged) {
		t.Errorf("accepted a file with the wrong checksum: %v", err)
	}
}

func TestSetupPage(t *testing.T) {
	s, call := testServer(t)
	have := map[string]bool{"ready": true}
	refused := errors.New("no password")
	finished := make(chan bool, 1)
	one := func(name string, essential bool, install func() error) part {
		return part{name: name, essential: essential, size: 10, missing: func() bool { return !have[name] },
			install: func(_ context.Context, progress func(int64)) error {
				progress(5)
				err := install()
				have[name] = err == nil
				return err
			}}
	}
	s.setup = newInstaller([]part{
		one("ready", true, nil),
		one("packages", false, func() error { return refused }),
		one("model", true, func() error { return nil }),
	})
	s.setup.finished = func() { finished <- true }
	if parts, _ := s.setup.Status(); len(parts) != 2 || s.setup.Ready() || s.setup.Complete() {
		t.Fatalf("at the start: %+v", parts)
	}
	post := func() {
		r := httptest.NewRequest("POST", "/api/setup", nil)
		r.Header.Set("X-Token", "secret")
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"running":`) ||
			!strings.Contains(w.Body.String(), `"win+f9":"`+winLabel+`+F9"`) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		<-finished
	}
	post()
	parts, running := s.setup.Status()
	if parts[0].State != "failed" || parts[0].Error != "no password" || parts[1].State != "done" || running {
		t.Errorf("after the first try: %+v", parts)
	}
	if !s.setup.Ready() || s.setup.Complete() {
		t.Error("dictation needs only the model")
	}
	refused = nil
	post()
	if !s.setup.Complete() {
		t.Errorf("after the second try: %+v", s.setup.status)
	}

	left := make(chan bool)
	s.leaveSetup = func() { left <- true }
	if a := call("POST", "/api/setup/settings", ""); a.Error != "" || !<-left {
		t.Errorf("open settings: %+v", a)
	}
}

func TestSetupKeepsOwnModel(t *testing.T) {
	cfg := defaultConfig()
	cfg.dir = t.TempDir()
	get := func() Config { return cfg }
	if size := modelPart(get).size; size != vadDownload.size+speechDownload.size {
		t.Errorf("new computer: %d bytes", size)
	}
	cfg.Model = "mine.gguf"
	if size := modelPart(get).size; size != vadDownload.size {
		t.Errorf("own model: %d bytes", size)
	}
}

func TestStopSetup(t *testing.T) {
	content := []byte(strings.Repeat("0123456789", 100_000))
	sum := sha256.Sum256(content)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "" { // the first time, the rest never comes
			w.Header().Set("Content-Length", "1000000")
			_, _ = w.Write(content[:400_000])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	}))
	defer server.Close()
	d := download{"model", server.URL, int64(len(content)), hex.EncodeToString(sum[:])}

	s, call := testServer(t)
	dir := t.TempDir()
	newOne := func() *installer {
		done := int64(0)
		if info, err := os.Stat(filepath.Join(dir, "model.part")); err == nil {
			done = info.Size()
		}
		i := newInstaller([]part{{name: "model", essential: true, size: d.size, done: done,
			missing: func() bool { return !d.present(dir) },
			install: func(ctx context.Context, progress func(int64)) error { return d.get(ctx, dir, "", progress) }}})
		i.stopFile = filepath.Join(dir, "stopped")
		return i
	}
	wait := func(what string, ok func(partStatus, bool) bool) {
		t.Helper()
		for begin := time.Now(); ; time.Sleep(5 * time.Millisecond) {
			parts, running := s.setup.Status()
			if ok(parts[0], running) {
				return
			}
			if time.Since(begin) > 5*time.Second {
				t.Fatalf("%s: %+v, running %v", what, parts, running)
			}
		}
	}
	s.setup = newOne()
	finished := make(chan bool, 1)
	s.setup.finished = func() { finished <- true }
	s.setup.Start()
	wait("downloading", func(p partStatus, _ bool) bool { return p.Done == 400_000 })
	call("POST", "/api/setup/stop", "")
	wait("stopped", func(p partStatus, running bool) bool { return !running && p.State == "missing" && p.Done == 400_000 })
	if len(finished) != 0 || s.setup.Ready() {
		t.Error("a stopped setup counts as finished")
	}

	s.setup = newOne() // the next start of the app
	if parts, _ := s.setup.Status(); parts[0].Done != 400_000 || s.setup.interrupted() {
		t.Errorf("goes on by itself although the user stopped it: %+v", parts)
	}
	s.setup.finished = func() { finished <- true }
	call("POST", "/api/setup", "")
	<-finished
	if !d.matches(filepath.Join(dir, "model")) || !s.setup.Complete() {
		t.Error("could not continue after stopping")
	}

	if err := os.WriteFile(filepath.Join(dir, "model.part"), content[:10], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "model")); err != nil {
		t.Fatal(err)
	}
	if !newOne().interrupted() {
		t.Error("a download that broke off doesn't go on at the next start")
	}
}
