//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAccelerators(t *testing.T) {
	for ours, gnome := range map[string]string{
		"win+f9": "<Super>F9", "ctrl+shift+d": "<Control><Shift>d", "alt+pageup": "<Alt>Page_Up",
		"pause": "Pause", "ctrl+num5": "<Control>KP_5", "win+space": "<Super>space",
	} {
		c, err := parseChord(ours)
		if err != nil {
			t.Fatal(err)
		}
		if got := accelerator(c); got != gnome {
			t.Errorf("accelerator(%s) = %s, want %s", ours, got, gnome)
		}
		if back, ok := parseAccelerator(gnome); !ok || back.String() != ours {
			t.Errorf("parseAccelerator(%s) = %s, %v", gnome, back, ok)
		}
	}
	if c, ok := parseAccelerator("<Primary><Mod4>Return"); !ok || c.String() != "ctrl+win+enter" {
		t.Errorf("got %s, %v", c, ok)
	}
	if _, ok := parseAccelerator("XF86AudioMute"); ok {
		t.Error("a key without a name of ours was accepted")
	}
}

func TestLinuxAutostart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	check := func(what string, want bool) {
		t.Helper()
		if on, possible := autostart(); on != want || !possible {
			t.Errorf("%s: %v, %v", what, on, possible)
		}
	}
	turn := func(on bool) {
		t.Helper()
		if err := setAutostart(on); err != nil {
			t.Fatal(err)
		}
	}
	turn(false)
	check("never on", false)
	turn(true)
	check("on", true)
	path, _ := autostartFile()
	exe, _ := os.Executable()
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "\nExec=\""+exe+"\"\n") {
		t.Errorf("starts something else: %s", data)
	}
	if tool, err := exec.LookPath("desktop-file-validate"); err == nil {
		if out, err := exec.Command(tool, path).CombinedOutput(); err != nil {
			t.Errorf("%s", out)
		}
	}
	if err := os.WriteFile(path, append(data, "X-GNOME-Autostart-enabled=false\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	check("switched off in the system", false)
	turn(true)
	check("on again", true)
	turn(false)
	check("off", false)
}

// TestInstallPackages runs the script with an apt-get that refuses some packages.
func TestInstallPackages(t *testing.T) {
	if data, _ := os.ReadFile("/etc/os-release"); !strings.Contains(string(data), "UBUNTU_CODENAME=") {
		t.Skip("not Ubuntu")
	}
	const apt = `#!/bin/sh
case "$*" in
*update*) exit 0 ;;
*nowhere*) exit 1 ;;
*outdated*) case "$*" in *sourcelist=/tmp/voice2text.*) ;; *) exit 1 ;; esac ;;
esac
for last; do :; done
echo "got $last"
`
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/apt-get", []byte(apt), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, c := range []struct {
		packages string
		works    bool
		want     []string
	}{
		{"one two", true, []string{"got two"}},
		{"one outdated two", true, []string{"got one", "got two", "got outdated"}},
		{"nowhere outdated two", false, []string{"got two", "got outdated", "Ubuntu could not install: nowhere"}},
	} {
		out, err := exec.Command("/bin/sh", "-c", "set -e\npackages='"+c.packages+"'\n"+installPackages).CombinedOutput()
		if (err == nil) != c.works {
			t.Errorf("%s: %v", c.packages, err)
		}
		var got []string
		for line := range strings.Lines(string(out)) {
			if strings.HasPrefix(line, "got ") || strings.HasPrefix(line, "Ubuntu could") {
				got = append(got, strings.TrimSpace(line))
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q\n%s", c.packages, got, c.want, out)
		}
	}
}

// TestSystemTools has another Python and gsettings first in the PATH, like with Homebrew or conda.
func TestSystemTools(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"python3", "gsettings", "only-here"} {
		if err := os.WriteFile(dir+"/"+name, []byte("#!/bin/sh\necho wrong\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if got := systemTool("only-here"); got != "only-here" {
		t.Errorf("a program that the system lacks: %s", got)
	}
	for _, name := range []string{"python3", "gsettings"} {
		if _, err := os.Stat("/usr/bin/" + name); err != nil {
			t.Logf("no %s here", name)
		} else if got := systemTool(name); got != "/usr/bin/"+name {
			t.Errorf("got %s", got)
		}
	}
	if _, err := os.Stat("/usr/bin/python3"); err == nil {
		t.Setenv("PYTHONHOME", dir) // breaks Python, unless it is ignored
		out, err := pythonCommand("import sys; print(sys.argv[1])", "right").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "right" {
			t.Errorf("python: %s, %v", out, err)
		}
	}
}

func TestGsettingsStrings(t *testing.T) {
	for _, list := range [][]string{nil, {"/a/"}, {"/a/", `it's a \ "test"`}} {
		if got := quotedStrings(quoteList(list)); !reflect.DeepEqual(got, list) {
			t.Errorf("%s: got %q, want %q", quoteList(list), got, list)
		}
	}
}

func TestParseSources(t *testing.T) {
	list := `Source #1
	State: SUSPENDED
	Name: alsa_output.pci.monitor
	Description: Monitor of Speakers
Source #2
	Name: usb.mic
	Description: USB Microphone
		device.description = "x"
Source #3
	Name: usb.mic2
	Description: USB Microphone
`
	want := []source{{"usb.mic", "USB Microphone"}, {"usb.mic2", "USB Microphone #2"}}
	if got := parseSources(list); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestVirtualKeyboardEvents(t *testing.T) {
	var out bytes.Buffer
	c, _ := parseChord("shift+insert")
	if err := (&keyboard{out: &out}).press(c); err != nil {
		t.Fatal(err)
	}
	type inputEvent struct {
		Seconds, Micros int64
		Kind, Code      uint16
		Value           int32
	}
	var keys [][2]int
	for i := 0; out.Len() > 0; i++ {
		var e inputEvent
		if err := binary.Read(&out, binary.NativeEndian, &e); err != nil {
			t.Fatal(err)
		}
		if wantKind := uint16(1 - i%2); e.Kind != wantKind {
			t.Fatalf("event %d has type %d, want %d", i, e.Kind, wantKind)
		}
		if e.Kind == evKey {
			keys = append(keys, [2]int{int(e.Code), int(e.Value)})
		}
	}
	if want := [][2]int{{42, 1}, {110, 1}, {110, 0}, {42, 0}}; !reflect.DeepEqual(keys, want) {
		t.Errorf("got %v, want %v", keys, want)
	}
	if c, _ := parseChord("ctrl+f5"); (&keyboard{out: &out}).press(c) == nil {
		t.Error("a key without a code was accepted")
	}
}

func TestCommandsReachTheApp(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_ACTIVATION_TOKEN", "token-1")
	if sendCommand("record") == nil {
		t.Fatal("a command was accepted before the app started")
	}
	if err := os.WriteFile(socketPath(), nil, 0o600); err != nil { // left by a crash
		t.Fatal(err)
	}
	if !claimSingleInstance() {
		t.Fatal("could not start")
	}
	defer control.listener.Close()
	events := make(chan event, 4)
	tokens := make(chan string, 1)
	h := newHotkeys(events, func(token string) { tokens <- token })
	h.keys = map[string]string{"record": "win+f9"}
	for command, want := range map[string]event{"record": keyStart, "stop": keyStop, "cancel": keyCancel} {
		if err := sendCommand(command); err != nil {
			t.Fatal(err)
		}
		if got := <-events; got != want {
			t.Errorf("%s: got event %d, want %d", command, got, want)
		}
	}
	if err := sendCommand("history"); err != nil || <-tokens != "token-1" {
		t.Errorf("history: %v", err)
	}
	shown := make(chan string, 1)
	listenCommands(func() { shown <- "app" }, func() { shown <- "settings" }, func() {})
	if claimSingleInstance() || <-shown != "app" {
		t.Error("a second copy started instead of showing the first")
	}
	if err := sendCommand("settings"); err != nil || <-shown != "settings" {
		t.Errorf("settings: %v", err)
	}

	// While choosing a shortcut, the app's own keys are an answer and not a command.
	answer := make(chan string)
	go func() { key, _ := captureChord(context.Background()); answer <- key }()
	time.Sleep(100 * time.Millisecond)
	if err := sendCommand("record"); err != nil {
		t.Fatal(err)
	}
	if key := <-answer; key != "win+f9" || len(events) != 0 {
		t.Errorf("captured %q, %d events", key, len(events))
	}
}

// TestGnomeShortcuts changes real GNOME settings, kept in a file of its own.
func TestGnomeShortcuts(t *testing.T) {
	t.Setenv("GSETTINGS_BACKEND", "keyfile")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := gsettings("get", mediaKeys, "custom-keybindings"); err != nil {
		t.Skipf("no GNOME here: %v", err)
	}
	foreign := shortcutPath + "custom0/"
	set := func(args ...string) {
		t.Helper()
		if _, err := gsettings(append([]string{"set"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	set(mediaKeys+".custom-keybinding:"+foreign, "name", "'My terminal'")
	set(mediaKeys+".custom-keybinding:"+foreign, "binding", "'<Control><Alt>y'")
	set(mediaKeys, "custom-keybindings", quoteList([]string{foreign}))
	paths := func() []string {
		list, err := gsettings("get", mediaKeys, "custom-keybindings")
		if err != nil {
			t.Fatal(err)
		}
		return quotedStrings(list)
	}
	h := &hotkeys{}
	cfg := defaultConfig()
	if err := h.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	if got, want := paths(), []string{foreign, ourPath("record"), ourPath("cancel"), ourPath("history")}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, _ := gsettings("get", mediaKeys+".custom-keybinding:"+ourPath("record"), "binding"); got != "'<Super>F9'" {
		t.Errorf("binding: %s", got)
	}
	exe, _ := os.Executable()
	if got, _ := gsettings("get", mediaKeys+".custom-keybinding:"+ourPath("record"), "command"); got != `'"`+exe+`" record'` {
		t.Errorf("command: %s", got)
	}
	for key, owner := range map[string]string{"ctrl+alt+y": "My terminal", "alt+f4": "close"} {
		bad := cfg
		bad.Hotkey = key
		if err := h.Apply(bad); err == nil || !strings.Contains(err.Error(), owner) {
			t.Errorf("%s: got %v, want it refused because of %s", key, err, owner)
		}
	}
	cfg.Mode, cfg.HistoryKey = "start_stop", "none"
	if err := h.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	if got, want := paths(), []string{foreign, ourPath("record"), ourPath("stop"), ourPath("cancel")}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	h.Release()
	if got := paths(); !reflect.DeepEqual(got, []string{foreign}) {
		t.Errorf("after quitting: %q", got)
	}
}

func TestLinuxClipboards(t *testing.T) {
	if os.Getenv("VOICE2TEXT_DESKTOP") == "" {
		t.Skip("overwrites the clipboard; set VOICE2TEXT_DESKTOP to run")
	}
	const text = "Zażółć gęślą jaźń\ndruga linia "
	if err := copyText(text); err != nil {
		t.Fatal(err)
	}
	tool := clipboardTools()[0]
	read := [][]string{{"wl-paste", "--no-newline"}, {"wl-paste", "--no-newline", "--primary"}}
	if tool.name == "xclip" {
		read = [][]string{append([]string{"xclip", "-o"}, tool.normal...), append([]string{"xclip", "-o"}, tool.primary...)}
	}
	for _, args := range read {
		out, err := exec.Command(args[0], args[1:]...).Output()
		if err != nil || string(out) != text {
			t.Errorf("%v: %q, %v", args, out, err)
		}
	}
}

func TestLinuxMicrophone(t *testing.T) {
	if os.Getenv("VOICE2TEXT_DESKTOP") == "" {
		t.Skip("uses the microphone; set VOICE2TEXT_DESKTOP to run")
	}
	mics := microphones()
	t.Logf("microphones: %q", mics)
	for _, name := range append([]string{""}, mics...) {
		r, err := startRecording(name)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(700 * time.Millisecond)
		pcm := r.Stop()
		if s := float64(len(pcm)) / sampleRate; s < 0.6 || s > 1.4 {
			t.Errorf("%q: recorded %.2f s, want about 0.9", name, s)
		}
	}
	if _, err := startRecording("no such microphone"); err == nil {
		t.Error("an unknown microphone was accepted")
	}
	playSound(soundStart)
}
