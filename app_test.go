package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseChord(t *testing.T) {
	good := map[string]chord{
		"win+f9":       {[]uint16{vkLWin}, 0x78},
		"Ctrl+Shift+D": {[]uint16{vkCtrl, vkShift}, 'D'},
		"shift+insert": {[]uint16{vkShift}, 0x2D},
		"f13":          {nil, 0x7C},
		"pause":        {nil, 0x13},
	}
	for in, want := range good {
		if got, err := parseChord(in); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("parseChord(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "a", "space", "ctrl+", "foo+a", "ctrl+f25", "ctrl+ctrl+a", "ctrl"} {
		if got, err := parseChord(in); err == nil {
			t.Errorf("parseChord(%q) = %v, want an error", in, got)
		}
	}
}

func TestGroupSpans(t *testing.T) {
	cases := []struct {
		in   []span
		want [][]span
	}{
		{nil, nil},
		{[]span{{0, 40}, {50, 90}}, [][]span{{{0, 40}, {50, 90}}}},
		{[]span{{0, 60}, {70, 130}}, [][]span{{{0, 60}}, {{70, 130}}}},
		{[]span{{0, 110}}, [][]span{{{0, 110}}}},
		{[]span{{0, 250}}, [][]span{{{0, 100}}, {{100, 200}}, {{200, 250}}}},
	}
	for _, c := range cases {
		if got := groupSpans(c.in, 100); !reflect.DeepEqual(got, c.want) {
			t.Errorf("groupSpans(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	first, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := loadConfig(dir)
	if err != nil || first != again {
		t.Fatalf("reloaded %+v, %v; want %+v", again, err, first)
	}
	write := func(s string) {
		if err := os.WriteFile(configPath(dir), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("\xef\xbb\xbf" + `{"mode":"toggle"}`)
	if cfg, err := loadConfig(dir); err != nil || cfg.Mode != "toggle" || cfg.Hotkey != "win+f9" {
		t.Errorf("partial config: %+v, %v", cfg, err)
	}
	for _, bad := range []string{`{"mode":"x"}`, `{"hotkey":"a"}`, `{"typo":1}`, `{"device":"tpu"}`, `{`} {
		write(bad)
		if _, err := loadConfig(dir); err == nil {
			t.Errorf("config %s was accepted", bad)
		}
	}
}

func TestReadWav(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wav")
	wav := tones(440) // 22050 Hz, so it must be refused
	if err := os.WriteFile(path, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readWav(path); err == nil {
		t.Error("a 22 kHz file was accepted")
	}
	copy(wav[24:], []byte{0x80, 0x3E, 0, 0}) // 16000
	if err := os.WriteFile(path, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	if pcm, err := readWav(path); err != nil || len(pcm) != (len(wav)-44)/2 {
		t.Errorf("got %d samples, %v", len(pcm), err)
	}
}

func TestRequestRoundTrip(t *testing.T) {
	var b bytes.Buffer
	for _, pcm := range [][]float32{{0.5, -1}, {}, {0.25}} {
		if err := writeRequest(&b, pcm); err != nil {
			t.Fatal(err)
		}
		if got, err := readRequest(&b); err != nil || !reflect.DeepEqual(got, pcm) {
			t.Errorf("got %v, %v; want %v", got, err, pcm)
		}
	}
}

type fakeRecording []float32

func (f fakeRecording) Stop() []float32 { return f }

func runApp(t *testing.T, a *app, keys ...event) (copied []string, pastes int) {
	t.Helper()
	a.preload = func() error { return nil }
	a.setState = func(state, string) {}
	a.play = func(sound) {}
	a.copyText = func(s string) error { copied = append(copied, s); return nil }
	if a.paste == nil {
		a.paste = func() error { pastes++; return nil }
	}
	if a.record == nil {
		a.record = func() (recording, error) { return fakeRecording{1}, nil }
	}
	events := make(chan event)
	done := make(chan struct{})
	go func() { a.run(events); close(done) }()
	for _, k := range keys {
		events <- k
	}
	close(events)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("app did not finish")
	}
	return copied, pastes
}

func TestAppModes(t *testing.T) {
	say := func([]float32) (string, error) { return " hello ", nil }
	copied, pastes := runApp(t, &app{mode: "hold", appendSpace: true, transcribe: say}, keyDown, keyUp, keyDown, keyUp)
	if !reflect.DeepEqual(copied, []string{"hello ", "hello "}) || pastes != 2 {
		t.Errorf("hold: copied %q, %d pastes", copied, pastes)
	}
	copied, _ = runApp(t, &app{mode: "toggle", transcribe: say}, keyDown, keyUp, keyDown, keyUp)
	if !reflect.DeepEqual(copied, []string{"hello"}) {
		t.Errorf("toggle: copied %q", copied)
	}
}

func TestAppProblems(t *testing.T) {
	silent := func([]float32) (string, error) { return "", nil }
	if copied, pastes := runApp(t, &app{mode: "hold", transcribe: silent}, keyDown, keyUp); copied != nil || pastes != 0 {
		t.Errorf("silence overwrote the clipboard: %q, %d pastes", copied, pastes)
	}
	broken := func([]float32) (string, error) { return "", errors.New("boom") }
	if copied, _ := runApp(t, &app{mode: "hold", transcribe: broken}, keyDown, keyUp); copied != nil {
		t.Errorf("failure overwrote the clipboard: %q", copied)
	}
	// Without a microphone, the key release must not try to stop a recording.
	noMic := func() (recording, error) { return nil, errors.New("no microphone") }
	if copied, _ := runApp(t, &app{mode: "hold", record: noMic, transcribe: silent}, keyDown, keyUp); copied != nil {
		t.Errorf("no microphone: copied %q", copied)
	}
}
