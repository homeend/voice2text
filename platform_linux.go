package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const winLabel = "Super"

func platformDefaults(c *Config) {
	c.StopKey = "win+f10"
	c.CancelKey = "win+f11"
	// Unlike Ctrl+V, this works in terminals too, because the text goes to both clipboards.
	c.Paste = "shift+insert"
}

// dataDir holds the config, the log and the models.
func dataDir() string {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, appName)
}

func attachConsole() {}

// installFirst is for Windows. Here, install.sh installs.
func installFirst() bool { return false }

func isInstalled() bool { return false }

func startUninstall() error { return errors.New("run install.sh --uninstall") }

func openLibrary(dir string) (uintptr, error) {
	return purego.Dlopen(filepath.Join(dir, "libtranscribe.so"), purego.RTLD_NOW|purego.RTLD_GLOBAL)
}

func availableMemory() uint64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(data)) {
		var kb uint64
		if n, _ := fmt.Sscanf(line, "MemAvailable: %d kB", &kb); n == 1 {
			return kb << 10
		}
	}
	return 0
}

// notify shows a message from the desktop.
func notify(text string) {
	fmt.Fprintln(os.Stderr, appName+":", text)
	cmd := exec.Command("notify-send", "--app-name="+appName, "--icon=audio-input-microphone", appName, text)
	if err := cmd.Start(); err != nil {
		log.Printf("notify: %v", err)
		return
	}
	go cmd.Wait()
}

func showError(text string) { notify(text) }

// showProblem tells the user about a failed dictation: hovering over the icon shows nothing
// on Ubuntu.
func showProblem(text string) { notify(text) }

func openLogFile(path string) { startProgram("xdg-open", path) }

func openFolder(dir string) { startProgram("xdg-open", dir) }

//go:embed folder_linux.py
var pythonFolder string

// chooseFolder lets the user pick a folder. It returns "" if they cancel.
func chooseFolder(start string) (string, error) {
	cmd := pythonCommand(pythonFolder, start)
	cmd.Stderr = log.Writer()
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("could not open the window for choosing a folder. Type the path instead")
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// systemTool finds the copy of a program that comes with the system. Homebrew and conda put their
// own first: a python3 that can't open windows, and a gsettings whose changes GNOME never sees.
func systemTool(name string) string {
	if path := "/usr/bin/" + name; unix.Access(path, unix.X_OK) == nil {
		return path
	}
	return name
}

// pythonCommand runs a script without the libraries and settings the user has for their own Python.
func pythonCommand(script string, args ...string) *exec.Cmd {
	return exec.Command(systemTool("python3"), append([]string{"-I", "-c", script}, args...)...)
}

func startProgram(name string, args ...string) bool {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		log.Printf("start %s: %v", name, err)
		return false
	}
	go cmd.Wait()
	return true
}

// clipboardTool fills a clipboard from its standard input.
type clipboardTool struct {
	name            string
	normal, primary []string
}

// clipboardTools lists what can work on this desktop, best first.
func clipboardTools() []clipboardTool {
	x11 := clipboardTool{"xclip", []string{"-selection", "clipboard"}, []string{"-selection", "primary"}}
	wayland := clipboardTool{"wl-copy", []string{"--type", "text/plain"}, []string{"--type", "text/plain", "--primary"}}
	switch {
	case os.Getenv("WAYLAND_DISPLAY") == "":
		return []clipboardTool{x11}
	case strings.Contains(os.Getenv("XDG_CURRENT_DESKTOP"), "GNOME") && os.Getenv("DISPLAY") != "":
		// On GNOME, wl-copy needs the focus for a moment and can hang without it, for
		// example in the overview. xclip doesn't, and GNOME passes its text on to
		// Wayland programs.
		return []clipboardTool{x11, wayland}
	}
	return []clipboardTool{wayland, x11}
}

// copyText fills both clipboards: the normal one, and the one for the middle mouse button,
// which is where terminals look on Shift+Insert.
func copyText(text string) error {
	run := func(name string, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	}
	var errs []error
	for _, tool := range clipboardTools() {
		err := run(tool.name, tool.normal)
		if err == nil {
			if err := run(tool.name, tool.primary); err != nil {
				log.Printf("second clipboard: %v", err)
			}
			return nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// keyboard is a virtual keyboard. Wayland has no other way to press keys in other programs.
type keyboard struct {
	out   io.Writer
	ready time.Time
}

var openedKeyboard struct {
	mu sync.Mutex
	*keyboard
}

// openKeyboard keeps trying until it works, because the setup can allow it later.
func openKeyboard() (*keyboard, error) {
	openedKeyboard.mu.Lock()
	defer openedKeyboard.mu.Unlock()
	if openedKeyboard.keyboard != nil {
		return openedKeyboard.keyboard, nil
	}
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("can't press keys for you, run voice2text setup and restart: %w", err)
	}
	if err := setUpKeyboard(int(f.Fd())); err != nil {
		f.Close()
		return nil, fmt.Errorf("virtual keyboard: %w", err)
	}
	openedKeyboard.keyboard = &keyboard{out: f, ready: time.Now().Add(time.Second)}
	return openedKeyboard.keyboard, nil
}

// From linux/uinput.h and linux/input-event-codes.h.
const (
	uiSetEvBit  = 0x40045564
	uiSetKeyBit = 0x40045565
	uiDevSetup  = 0x405c5503
	uiDevCreate = 0x5501

	evSyn, evKey = 0, 1
)

func setUpKeyboard(fd int) error {
	if err := unix.IoctlSetInt(fd, uiSetEvBit, evKey); err != nil {
		return err
	}
	// The desktop only takes a device for a keyboard if it has the usual keys.
	for key := 1; key < 128; key++ {
		if err := unix.IoctlSetInt(fd, uiSetKeyBit, key); err != nil {
			return err
		}
	}
	setup := uinputSetup{bus: 0x03, vendor: 0x7632, product: 0x7478, version: 1}
	copy(setup.name[:], "voice2text keyboard")
	if err := ioctlSetup(fd, &setup); err != nil {
		return err
	}
	return unix.IoctlSetInt(fd, uiDevCreate, 0)
}

// linuxKeys are the keys a paste shortcut can use.
var linuxKeys = map[uint16]uint16{
	vkCtrl: 29, vkShift: 42, vkAlt: 56, vkLWin: 125, 0x2D: 110, 0x0D: 28, 0x20: 57,
	'Q': 16, 'W': 17, 'E': 18, 'R': 19, 'T': 20, 'Y': 21, 'U': 22, 'I': 23, 'O': 24, 'P': 25,
	'A': 30, 'S': 31, 'D': 32, 'F': 33, 'G': 34, 'H': 35, 'J': 36, 'K': 37, 'L': 38,
	'Z': 44, 'X': 45, 'C': 46, 'V': 47, 'B': 48, 'N': 49, 'M': 50,
}

func (k *keyboard) press(c chord) error {
	var codes []uint16
	for _, vk := range append(append([]uint16{}, c.mods...), c.key) {
		code, ok := linuxKeys[vk]
		if !ok {
			return fmt.Errorf("%s can't be used for pasting", c.label())
		}
		codes = append(codes, code)
	}
	send := func(code uint16, value int32) error {
		var b bytes.Buffer
		for _, e := range []struct {
			kind, code uint16
			value      int32
		}{{evKey, code, value}, {evSyn, 0, 0}} {
			b.Write(make([]byte, 16)) // the kernel fills in the time
			_ = binary.Write(&b, binary.NativeEndian, e)
		}
		_, err := k.out.Write(b.Bytes())
		time.Sleep(8 * time.Millisecond) // some programs miss keys pressed at the same instant
		return err
	}
	var errs []error
	for _, code := range codes {
		errs = append(errs, send(code, 1))
	}
	for i := len(codes) - 1; i >= 0; i-- {
		errs = append(errs, send(codes[i], 0))
	}
	return errors.Join(errs...)
}

// sendChord types a shortcut into the active window.
func sendChord(c chord) error {
	k, err := openKeyboard()
	if err != nil {
		return err
	}
	control.mu.Lock()
	last := control.last
	control.mu.Unlock()
	// Programs can't see on Wayland whether the shortcut's own keys are still held, which
	// would spoil the paste, so allow time to let go of them. Copying also takes the focus
	// away for an instant.
	time.Sleep(max(200*time.Millisecond, time.Until(last.Add(600*time.Millisecond)), time.Until(k.ready)))
	return k.press(c)
}

func encodeIcon(picture *image.NRGBA) []byte {
	var out bytes.Buffer
	_ = png.Encode(&out, picture) // writing to memory can't fail
	return out.Bytes()
}

// checkSetup reports what works on this computer, for finding problems.
func checkSetup(out io.Writer) error {
	failed := 0
	report := func(what string, err error, hint string) {
		if err == nil {
			fmt.Fprintf(out, "ok       %s\n", what)
			return
		}
		failed++
		fmt.Fprintf(out, "PROBLEM  %s: %v\n         %s\n", what, err, hint)
	}
	fmt.Fprintf(out, "version  %s\n", version)
	fmt.Fprintf(out, "desktop  %s, %s\n", os.Getenv("XDG_CURRENT_DESKTOP"), os.Getenv("XDG_SESSION_TYPE"))
	cfg, err := loadConfig(dataDir())
	report("settings", err, "Fix or delete "+configPath(dataDir()))
	mics := microphones()
	if len(mics) == 0 {
		err = errors.New("none found")
	}
	report(fmt.Sprintf("microphones %q", mics), err, "Install pulseaudio-utils")
	level, err := microphoneLevel(cfg.Microphone)
	report(fmt.Sprintf("recording, level %.1f%%", level*100), err, "Is a microphone connected?")
	tool := clipboardTools()[0].name
	_, err = exec.LookPath(tool)
	report("clipboard with "+tool, err, "Install wl-clipboard and xclip")
	_, err = openKeyboard()
	report("pasting", err, "Run voice2text setup, then restart the computer")
	_, err = gsettings("get", mediaKeys, "custom-keybindings")
	report("shortcuts", err, `Add shortcuts by hand that run "voice2text record", "cancel" and "history"`)
	python := func(script string) error {
		out, err := pythonCommand(script, "--check").CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	report("windows", python(pythonWindow), "Install python3-gi and gir1.2-webkit2-4.1. Until then, they open in the browser")
	report("button on the screen", python(pythonBar), "Install python3-gi and gir1.2-gtk-3.0")
	eng := newEngine(func() Config { return cfg }, io.Discard)
	defer eng.Unload()
	err = eng.Preload()
	device := ""
	if err == nil {
		device = " on the " + eng.worker.device
	}
	report("speech model"+device, err, "Run voice2text setup")
	if failed > 0 {
		return fmt.Errorf("%d problems found", failed)
	}
	return nil
}
