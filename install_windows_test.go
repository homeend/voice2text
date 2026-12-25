package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func testPlace(t *testing.T) place {
	dir := t.TempDir()
	p := place{dir: filepath.Join(dir, "Program ąę & files", appName), key: `Software\voice2text-test`, startupKey: `Software\voice2text-test-startup`, shortcuts: map[string]string{}}
	for _, name := range []string{"start", "desktop", "startup"} {
		p.shortcuts[name] = filepath.Join(dir, name)
		if err := os.Mkdir(p.shortcuts[name], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, p.key)
		_ = registry.DeleteKey(registry.CURRENT_USER, p.startupKey)
	})
	return p
}

func setVersion(t *testing.T, v string) {
	before := version
	version = v
	t.Cleanup(func() { version = before })
}

func TestInstall(t *testing.T) {
	p := testPlace(t)
	setVersion(t, "v1.0.0")
	noStop := func() error { return nil }
	want := p.wanted()
	if !want["start"] || !want["desktop"] || want["startup"] || p.version() != "" {
		t.Errorf("new computer: %v, version %q", want, p.version())
	}
	// A real program, so that the update can replace it while it runs.
	ping := filepath.Join(os.Getenv("SystemRoot"), "System32", "ping.exe")
	source := filepath.Join(t.TempDir(), "voice2text (1).exe")
	program, err := os.ReadFile(ping)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, program, 0o755); err != nil {
		t.Fatal(err)
	}
	// Shortcuts to the downloaded copy, and one to something else with a similar name.
	stale := filepath.Join(p.shortcuts["startup"], "voice2text.exe - Shortcut.lnk")
	other := filepath.Join(p.shortcuts["desktop"], "voice2text folder.lnk")
	for link, target := range map[string]string{stale: source, other: p.shortcuts["start"]} {
		if err := writeShortcut(link, target, ""); err != nil {
			t.Fatal(err)
		}
	}
	if want := p.wanted(); !want["startup"] {
		t.Error("an old copy starts with Windows, but that is not suggested")
	}
	if err := p.install(source, map[string]bool{"start": true, "startup": true}, noStop); err != nil {
		t.Fatal(err)
	}
	if p.version() != "v1.0.0" {
		t.Errorf("version %q", p.version())
	}
	for name, yes := range map[string]bool{"start": true, "desktop": false, "startup": true} {
		link := filepath.Join(p.shortcuts[name], "voice2text.lnk")
		if got := shortcutTarget(link); yes && !sameFile(got, p.exe()) || !yes && got != "" {
			t.Errorf("%s: the shortcut starts %q", name, got)
		}
		if p.wanted()[name] != yes {
			t.Errorf("%s: the choice is forgotten", name)
		}
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("the shortcut to the old copy is still there")
	}

	running := exec.Command(p.exe(), "-n", "60", "127.0.0.1")
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	version = "v1.1.0"
	if err := os.WriteFile(source, []byte("version 1.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = p.install(source, p.wanted(), noStop)
	_ = running.Process.Kill()
	_ = running.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.exe()); string(got) != "version 1.1" || p.version() != "v1.1.0" {
		t.Errorf("after the update: %d bytes, version %q", len(got), p.version())
	}
	if err := p.install(p.exe(), p.wanted(), noStop); err != nil {
		t.Errorf("installing from the program folder: %v", err)
	}

	if err := p.uninstall(); err != nil {
		t.Fatal(err)
	}
	if err := p.removeProgram(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the program folder to go", func() bool { _, err := os.Stat(p.dir); return os.IsNotExist(err) })
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(p.dir)), "st*", "*")); len(left) != 0 || p.version() != "" {
		t.Errorf("left behind: %v, version %q", left, p.version())
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("deleted a shortcut that has nothing to do with the app")
	}
}

func TestStartWithWindows(t *testing.T) {
	p := testPlace(t)
	check := func(what string, want bool, files int) {
		t.Helper()
		links, _ := filepath.Glob(filepath.Join(p.shortcuts["startup"], "*.lnk"))
		if p.startsWithWindows() != want || len(links) != files {
			t.Errorf("%s: %v, %d shortcuts", what, p.startsWithWindows(), len(links))
		}
	}
	turn := func(on bool) {
		t.Helper()
		if err := p.startWithWindows(on); err != nil {
			t.Fatal(err)
		}
	}
	turn(false)
	check("never on", false, 0)
	turn(true)
	turn(true)
	check("on", true, 1)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.startupKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if err := k.SetBinaryValue("voice2text.lnk", []byte{3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8}); err != nil {
		t.Fatal(err)
	}
	check("switched off in the Task Manager", false, 1)
	turn(true)
	check("on again", true, 1)
	turn(false)
	check("off", false, 0)
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v0.1.2", "v0.1.10", -1}, {"v0.2.0", "v0.1.9", 1}, {"v0.1.2", "v0.1.2", 0},
		{"v0.1.2", "v0.1.2-3-gabc1234", -1}, {"v0.1.2-3-gabc1234-dirty", "v0.1.3", -1}, {"v0.1.2-dirty", "v0.1.2", 0},
	} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s and %s: %d", c.a, c.b, got)
		}
	}
}

func TestInstallPage(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir()) // the user's data
	setVersion(t, "v1.0.0")
	source := filepath.Join(t.TempDir(), "voice2text.exe")
	if err := os.WriteFile(source, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	var started []string
	stopped := 0
	w := &installWindow{place: testPlace(t), source: source, pages: &pages{}, viewers: make(chan int, 4),
		stop:  func() error { stopped++; return nil },
		start: func(name string, args ...string) bool { started = append([]string{name}, args...); return true }}
	s := &webServer{token: "secret", routes: w.routes}
	call := func(method, body string) (a struct {
		Change, Error string
		Complete      bool
		Shortcuts     map[string]bool
	}) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/install", strings.NewReader(body))
		r.Header.Set("X-Token", "secret")
		rec := httptest.NewRecorder()
		s.handler().ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := call("GET", ""); a.Change != "install" || !a.Shortcuts["desktop"] {
		t.Errorf("before: %+v", a)
	}
	if a := call("POST", "nonsense"); a.Error == "" || stopped != 0 {
		t.Errorf("bad request: %+v", a)
	}
	a := call("POST", `{"start":true,"desktop":false,"startup":false}`)
	if a.Error != "" || a.Complete || stopped != 1 || len(started) != 2 || started[0] != w.place.exe() || started[1] != "start" {
		t.Errorf("install: %+v, started %q", a, started)
	}
	if a := call("GET", ""); a.Change != "same" || a.Shortcuts["desktop"] || !a.Shortcuts["start"] {
		t.Errorf("after: %+v", a)
	}
	version = "v1.0.1"
	if a := call("GET", ""); a.Change != "update" {
		t.Errorf("a newer file: %+v", a)
	}
	version = "v0.9.0"
	if a := call("GET", ""); a.Change != "older" {
		t.Errorf("an older file: %+v", a)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for begin := time.Now(); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Since(begin) > 10*time.Second {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
