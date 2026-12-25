package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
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
		got, err := parseChord(in)
		if err != nil || !reflect.DeepEqual(got, want) || got.String() != strings.ToLower(in) {
			t.Errorf("parseChord(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "ctrl+", "foo+a", "ctrl+f25", "ctrl+ctrl+a", "ctrl"} {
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
	write("\xef\xbb\xbf" + `{"mode":"toggle","stop_key":"win+f9","cancel_key":"none"}`)
	if cfg, err := loadConfig(dir); err != nil || cfg.CancelKey != "none" || cfg.Hotkey != "win+f9" {
		t.Errorf("partial config: %+v, %v", cfg, err)
	}
	for _, bad := range []string{`{"mode":"x"}`, `{"hotkey":"a"}`, `{"hotkey":"esc"}`, `{"cancel_key":"win+f9"}`, `{"mode":"start_stop","stop_key":"Win+F9"}`, `{"typo":1}`, `{"device":"tpu"}`, `{"bar":"maybe"}`, `{"bar_position":"moon"}`, `{`} {
		write(bad)
		if _, err := loadConfig(dir); err == nil {
			t.Errorf("config %s was accepted", bad)
		}
	}
}

func TestBarView(t *testing.T) {
	for setting, shown := range map[string][3]bool{"always": {true, true, true}, "active": {false, true, true}, "never": {}} {
		cfg := defaultConfig()
		cfg.Bar = setting
		for s, want := range shown {
			if got := cfg.barView(state(s)); got.Show != want {
				t.Errorf("%s in state %d: %+v", setting, s, got)
			}
		}
	}
}

func TestActionText(t *testing.T) {
	cfg := defaultConfig()
	cfg.Hotkey, cfg.StopKey, cfg.CancelKey = "ctrl+f9", "ctrl+f10", "ctrl+f11"
	check := func(e event, now state, want string) {
		t.Helper()
		if got := actionText(cfg, e, now); got != want {
			t.Errorf("%s: got %q, want %q", cfg.Mode, got, want)
		}
	}
	check(keyStart, stateIdle, "Start dictation (Ctrl+F9)")
	check(keyStop, stateRecording, "Stop dictation (Ctrl+F9)")
	check(keyCancel, stateRecording, "Cancel dictation (Ctrl+F11)")
	check(keyCancel, stateWorking, "Cancel transcription")
	cfg.Mode = "start_stop"
	check(keyStop, stateRecording, "Stop dictation (Ctrl+F10)")
	cfg.Mode = "hold"
	check(keyStart, stateIdle, "Start dictation")
	cfg.CancelKey = "none"
	check(keyCancel, stateRecording, "Cancel dictation")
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

// runApp feeds key events to an app and returns the texts it copied and the keys it pasted with.
func runApp(t *testing.T, cfg Config, a app, keys ...event) (copied, pasted []string) {
	t.Helper()
	recording, silent := false, false
	a.cfg = func() Config { return cfg }
	a.preload = func() error { return nil }
	a.setState = func(state, string) {}
	a.play = func(sound) {}
	a.quiet = func(on bool) {
		if on == silent || on && !recording {
			t.Errorf("sound of other programs: quiet(%v) at the wrong time", on)
		}
		silent = on
	}
	a.remember = func(string) {}
	a.copyText = func(s string) error { copied = append(copied, s); return nil }
	a.paste = func(keys string) error { pasted = append(pasted, keys); return nil }
	if a.record == nil {
		a.record = func(string) (recorder, error) { return fakeRecording{1}, nil }
	}
	if a.setRecording == nil {
		a.setRecording = func(on bool) error { recording = on; return nil }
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
	if recording {
		t.Error("the stop and cancel keys were not given back")
	}
	if silent {
		t.Error("other programs stay silent")
	}
	return copied, pasted
}

func say(text string) func([]float32) (string, error) {
	return func([]float32) (string, error) { return text, nil }
}

func TestCancelTranscription(t *testing.T) {
	var copied []string
	states := make(chan state, 32)
	started, goOn := make(chan bool), make(chan bool)
	cfg := defaultConfig()
	a := app{cfg: func() Config { return cfg }, preload: func() error { return nil }, setState: func(s state, _ string) { states <- s },
		play: func(sound) {}, quiet: func(bool) {}, remember: func(string) {}, setRecording: func(bool) error { return nil },
		copyText: func(s string) error { copied = append(copied, s); return nil }, paste: func(string) error { return nil },
		record:     func(string) (recorder, error) { return fakeRecording{1}, nil },
		transcribe: func([]float32) (string, error) { started <- true; <-goOn; return "text", nil }}
	events, done := make(chan event), make(chan bool)
	go func() { a.run(events); close(done) }()
	expect := func(want ...state) {
		t.Helper()
		for _, s := range want {
			select {
			case got := <-states:
				if got != s {
					t.Fatalf("state %d, want %d", got, s)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no state %d", s)
			}
		}
	}
	events <- keyStart
	events <- keyStop
	<-started
	expect(stateRecording, stateWorking)
	events <- keyCancel // while it is transcribing
	expect(stateIdle)
	events <- keyCancel // nothing left to cancel
	events <- keyStart  // the next one is not affected
	events <- keyStop
	expect(stateRecording, stateWorking)
	goOn <- true
	expect(stateWorking)
	<-started
	goOn <- true
	expect(stateIdle)
	close(events)
	<-done
	if !reflect.DeepEqual(copied, []string{"text "}) {
		t.Errorf("copied %q", copied)
	}
}

func TestAppModes(t *testing.T) {
	cases := []struct {
		mode string
		keys []event
		want int // number of texts
	}{
		{"hold", []event{keyStart, keyStartUp, keyStart, keyStartUp}, 2},
		{"hold", []event{keyStart, keyCancel, keyStartUp}, 0},
		{"toggle", []event{keyStart, keyStartUp, keyStart, keyStartUp}, 1},
		{"toggle", []event{keyStart, keyStartUp, keyCancel, keyStart, keyStartUp, keyStart}, 1},
		{"start_stop", []event{keyStart, keyStartUp, keyStart, keyStartUp}, 0},
		{"start_stop", []event{keyStart, keyStartUp, keyStop, keyStop}, 1},
		{"start_stop", []event{keyStart, keyStartUp, keyCancel, keyStop}, 0},
	}
	for _, c := range cases {
		cfg := defaultConfig()
		cfg.Mode = c.mode
		copied, pasted := runApp(t, cfg, app{transcribe: say(" hello ")}, c.keys...)
		if len(copied) != c.want || len(pasted) != c.want {
			t.Errorf("%s %v: copied %q, pasted %q; want %d", c.mode, c.keys, copied, pasted, c.want)
		}
		if c.want > 0 && (copied[0] != "hello " || pasted[0] != cfg.Paste) {
			t.Errorf("%s: copied %q, pasted with %q", c.mode, copied[0], pasted[0])
		}
	}
	cfg := defaultConfig()
	cfg.Paste, cfg.AppendSpace = "none", false
	if copied, pasted := runApp(t, cfg, app{transcribe: say("hello")}, keyStart, keyStart); !reflect.DeepEqual(copied, []string{"hello"}) || pasted != nil {
		t.Errorf("copy only: copied %q, pasted %q", copied, pasted)
	}
}

func TestAppProblems(t *testing.T) {
	cfg := defaultConfig()
	if copied, _ := runApp(t, cfg, app{transcribe: say("")}, keyStart, keyStart); copied != nil {
		t.Errorf("silence overwrote the clipboard: %q", copied)
	}
	broken := func([]float32) (string, error) { return "", errors.New("boom") }
	if copied, _ := runApp(t, cfg, app{transcribe: broken}, keyStart, keyStart); copied != nil {
		t.Errorf("failure overwrote the clipboard: %q", copied)
	}
	noMic := func(string) (recorder, error) { return nil, errors.New("no microphone") }
	if copied, _ := runApp(t, cfg, app{record: noMic, transcribe: say("x")}, keyStart, keyStop, keyCancel); copied != nil {
		t.Errorf("no microphone: copied %q", copied)
	}
	// A recording that can't be stopped must not start.
	noKeys := func(on bool) error {
		if on {
			return errors.New("taken")
		}
		return nil
	}
	if copied, _ := runApp(t, cfg, app{setRecording: noKeys, transcribe: say("x")}, keyStart, keyStop); copied != nil {
		t.Errorf("no stop key: copied %q", copied)
	}
}

func TestProblemIsForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var shown string
		a := app{
			cfg: defaultConfig, preload: func() error { return nil }, transcribe: say(""),
			record:       func(string) (recorder, error) { return fakeRecording{0}, nil },
			setRecording: func(bool) error { return nil },
			setState:     func(_ state, problem string) { shown = problem },
			play:         func(sound) {}, quiet: func(bool) {},
		}
		events := make(chan event)
		go a.run(events)
		dictate := func() { events <- keyStart; events <- keyStart; synctest.Wait() }
		check := func(when, want string) {
			t.Helper()
			synctest.Wait()
			if shown != want {
				t.Errorf("%s: %q, want %q", when, shown, want)
			}
		}
		const silence = "Last dictation: heard nothing. Check the microphone"
		dictate()
		check("right after", silence)
		time.Sleep(problemTime - 10*time.Second)
		check("before the minute is over", silence)
		dictate() // counts from the newest one
		time.Sleep(20 * time.Second)
		check("after another one", silence)
		time.Sleep(problemTime)
		check("later", "")
		close(events)
	})
}
