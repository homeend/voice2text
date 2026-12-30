package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Wayland doesn't let programs take global keys, so Ubuntu's own keyboard shortcuts run
// "voice2text record", and that command reaches the running app through a socket.

const (
	canHold            = false // shortcuts don't report when a key is let go
	bareWhileRecording = false // the shortcuts are always active, so Esc alone can't be one
)

// windowRef is the token that lets a new window take the focus.
type windowRef = string

type request struct {
	Command string `json:"command"`
	Token   string `json:"token,omitempty"`
}

var control struct {
	mu       sync.Mutex
	listener net.Listener
	handlers map[string]func(token string)
	capture  chan string // the command of a shortcut pressed while choosing a new one
	last     time.Time   // when the last shortcut arrived
}

var remoteCommands = []string{"record", "stop", "cancel", "history", "settings", "open", "quit"}

func socketPath() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, appName+".sock")
	}
	return filepath.Join(dataDir(), appName+".sock")
}

func sendCommand(command string) error {
	conn, err := net.DialTimeout("unix", socketPath(), time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	token := os.Getenv("XDG_ACTIVATION_TOKEN")
	if token == "" {
		token = os.Getenv("DESKTOP_STARTUP_ID")
	}
	if err := json.NewEncoder(conn).Encode(request{command, token}); err != nil {
		return err
	}
	_, err = bufio.NewReader(conn).ReadString('\n')
	return err
}

// platformCommand runs commands that exist only on Linux.
func platformCommand(args []string) (bool, error) {
	if len(args) != 1 {
		return false, nil
	}
	if args[0] == "check" {
		return true, checkSetup(os.Stdout)
	}
	if !slices.Contains(remoteCommands, args[0]) {
		return false, nil
	}
	err := sendCommand(args[0])
	if err == nil || args[0] == "stop" || args[0] == "cancel" || args[0] == "quit" {
		return true, nil // nothing to do when the app isn't running
	}
	// The app isn't running, so the shortcut starts it.
	exe, err := os.Executable()
	if err != nil {
		return true, err
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return true, err
	}
	for range 50 {
		time.Sleep(200 * time.Millisecond)
		if err = sendCommand(args[0]); err == nil {
			return true, nil
		}
	}
	return true, fmt.Errorf("the app did not start: %w", err)
}

// claimSingleInstance starts listening for commands. If the app is already running, it
// shows itself instead.
func claimSingleInstance() bool {
	if sendCommand("open") == nil {
		return false
	}
	path := socketPath()
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.Remove(path) // left over from a crash: nobody answered
	l, err := net.Listen("unix", path)
	if err != nil {
		showError(err.Error())
		return false
	}
	_ = os.Chmod(path, 0o600)
	control.listener = l
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveCommand(conn)
		}
	}()
	return true
}

func serveCommand(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	var r request
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&r); err != nil {
		return
	}
	dispatch(r)
	_, _ = io.WriteString(conn, "ok\n")
}

func dispatch(r request) {
	control.mu.Lock()
	handler := control.handlers[r.Command]
	control.last = time.Now()
	if control.capture != nil && !slices.Contains([]string{"open", "settings", "quit"}, r.Command) {
		select {
		case control.capture <- r.Command:
		default:
		}
		handler = nil
	}
	control.mu.Unlock()
	if handler != nil {
		handler(r.Token)
	}
}

func handleCommand(name string, handler func(token string)) {
	control.mu.Lock()
	defer control.mu.Unlock()
	if control.handlers == nil {
		control.handlers = map[string]func(string){}
	}
	control.handlers[name] = handler
}

func listenCommands(show, settings, quit func()) {
	handleCommand("open", func(string) { go show() })
	handleCommand("settings", func(string) { go settings() })
	handleCommand("quit", func(string) { go quit() })
}

type hotkeys struct {
	mu   sync.Mutex
	keys map[string]string // command to shortcut
}

var activeHotkeys *hotkeys

func newHotkeys(events chan<- event, onHistory func(token windowRef)) *hotkeys {
	send := func(e event) func(string) {
		return func(string) {
			select {
			case events <- e:
			default:
				log.Print("too many key presses, dropping one")
			}
		}
	}
	handleCommand("record", send(keyStart))
	handleCommand("stop", send(keyStop))
	handleCommand("cancel", send(keyCancel))
	handleCommand("history", func(token string) { go onHistory(token) })
	go func() { _, _ = openKeyboard() }() // the desktop needs a moment to notice a new keyboard
	activeHotkeys = &hotkeys{}
	return activeHotkeys
}

// SetRecording has nothing to do: the stop and cancel keys are always active.
func (h *hotkeys) SetRecording(bool) error { return nil }

const (
	mediaKeys    = "org.gnome.settings-daemon.plugins.media-keys"
	shortcutPath = "/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/"
)

func gsettings(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, systemTool("gsettings"), args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("gsettings %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

var quoted = regexp.MustCompile(`'((?:[^'\\]|\\.)*)'`)

// quotedStrings reads the strings from a value printed by gsettings.
func quotedStrings(value string) (list []string) {
	for _, m := range quoted.FindAllStringSubmatch(value, -1) {
		list = append(list, strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(m[1]))
	}
	return list
}

func quote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func quoteList(list []string) string {
	if len(list) == 0 {
		return "@as []"
	}
	var items []string
	for _, s := range list {
		items = append(items, quote(s))
	}
	return "[" + strings.Join(items, ", ") + "]"
}

func ourPath(command string) string { return shortcutPath + appName + "-" + command + "/" }

func isOurs(path string) bool { return strings.HasPrefix(path, shortcutPath+appName+"-") }

// Apply writes the shortcuts to Ubuntu's keyboard settings, or changes nothing if one is taken.
func (h *hotkeys) Apply(cfg Config) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	wanted := map[string]string{}
	for command, key := range map[string]string{
		"record": cfg.Hotkey, "stop": cfg.activeStopKey(), "cancel": cfg.CancelKey, "history": cfg.HistoryKey,
	} {
		if key != "" && key != "none" {
			wanted[command] = key
		}
	}
	current, err := gsettings("get", mediaKeys, "custom-keybindings")
	if err != nil {
		log.Printf("shortcuts: this desktop needs them set by hand (%v)", err)
		h.keys = wanted
		return nil
	}
	paths := quotedStrings(current)
	used := usedShortcuts(paths)
	bindings := map[string]string{}
	for command, key := range wanted {
		c, err := parseChord(key)
		if err != nil {
			return err
		}
		if owner, taken := used[c.String()]; taken {
			return fmt.Errorf("%s is already used by Ubuntu for %q", c.label(), owner)
		}
		bindings[command] = accelerator(c)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	paths = slices.DeleteFunc(paths, isOurs)
	titles := map[string]string{"record": "start and stop", "stop": "stop", "cancel": "cancel", "history": "history"}
	for _, command := range []string{"record", "stop", "cancel", "history"} {
		binding, ok := bindings[command]
		if !ok {
			continue
		}
		schema := mediaKeys + ".custom-keybinding:" + ourPath(command)
		for _, kv := range [][2]string{
			{"name", "voice2text: " + titles[command]},
			{"command", `"` + exe + `" ` + command},
			{"binding", binding},
		} {
			if _, err := gsettings("set", schema, kv[0], quote(kv[1])); err != nil {
				return err
			}
		}
		paths = append(paths, ourPath(command))
	}
	if _, err := gsettings("set", mediaKeys, "custom-keybindings", quoteList(paths)); err != nil {
		return err
	}
	h.keys = wanted
	return nil
}

// Release gives the keys back when the app quits.
func (h *hotkeys) Release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if control.listener != nil {
		_ = control.listener.Close()
	}
	current, err := gsettings("get", mediaKeys, "custom-keybindings")
	if err != nil {
		return
	}
	paths := slices.DeleteFunc(quotedStrings(current), isOurs)
	if _, err := gsettings("set", mediaKeys, "custom-keybindings", quoteList(paths)); err != nil {
		log.Printf("shortcuts: %v", err)
	}
	for _, command := range []string{"record", "stop", "cancel", "history"} {
		_, _ = gsettings("reset-recursively", mediaKeys+".custom-keybinding:"+ourPath(command))
	}
}

// usedShortcuts maps every shortcut that isn't ours to what it does.
func usedShortcuts(customPaths []string) map[string]string {
	used := map[string]string{}
	add := func(owner, value string) {
		for _, s := range quotedStrings(value) {
			if c, ok := parseAccelerator(s); ok {
				used[c.String()] = owner
			}
		}
	}
	for _, schema := range []string{
		"org.gnome.desktop.wm.keybindings", "org.gnome.shell.keybindings", "org.gnome.mutter.keybindings",
		"org.gnome.mutter.wayland.keybindings", mediaKeys,
	} {
		list, err := gsettings("list-recursively", schema)
		if err != nil {
			continue // not every version has them all
		}
		for line := range strings.Lines(list) {
			if parts := strings.SplitN(strings.TrimSpace(line), " ", 3); len(parts) == 3 && parts[1] != "custom-keybindings" {
				add(parts[1], parts[2])
			}
		}
	}
	for _, path := range customPaths {
		if isOurs(path) {
			continue
		}
		schema := mediaKeys + ".custom-keybinding:" + path
		binding, err := gsettings("get", schema, "binding")
		if err != nil {
			continue
		}
		name, _ := gsettings("get", schema, "name")
		add(strings.Join(quotedStrings(name), ""), binding)
	}
	return used
}

// gnomeKeys are the keys whose GNOME name isn't simply ours in capitals or small letters.
var gnomeKeys = map[string]string{
	"esc": "Escape", "enter": "Return", "tab": "Tab", "backspace": "BackSpace", "space": "space",
	"insert": "Insert", "delete": "Delete", "home": "Home", "end": "End", "pageup": "Page_Up", "pagedown": "Page_Down",
	"left": "Left", "right": "Right", "up": "Up", "down": "Down", "pause": "Pause", "scrolllock": "Scroll_Lock",
	"num0": "KP_0", "num1": "KP_1", "num2": "KP_2", "num3": "KP_3", "num4": "KP_4",
	"num5": "KP_5", "num6": "KP_6", "num7": "KP_7", "num8": "KP_8", "num9": "KP_9",
	"num*": "KP_Multiply", "num-": "KP_Subtract", "num.": "KP_Decimal", "num/": "KP_Divide",
}

// accelerator writes a shortcut the way GNOME does, such as "<Super>F9".
func accelerator(c chord) string {
	var b strings.Builder
	for _, m := range []struct {
		vk   uint16
		name string
	}{{vkCtrl, "<Control>"}, {vkShift, "<Shift>"}, {vkAlt, "<Alt>"}, {vkLWin, "<Super>"}} {
		if slices.Contains(c.mods, m.vk) {
			b.WriteString(m.name)
		}
	}
	name := keyName(c.key)
	if special, ok := gnomeKeys[name]; ok {
		name = special
	} else if len(name) > 1 {
		name = strings.ToUpper(name) // F9
	}
	return b.String() + name
}

var acceleratorModifier = regexp.MustCompile(`<([^>]+)>`)

func parseAccelerator(s string) (chord, bool) {
	var c chord
	for _, m := range acceleratorModifier.FindAllStringSubmatch(s, -1) {
		vk, ok := map[string]uint16{
			"control": vkCtrl, "ctrl": vkCtrl, "primary": vkCtrl, "shift": vkShift,
			"alt": vkAlt, "mod1": vkAlt, "super": vkLWin, "mod4": vkLWin,
		}[strings.ToLower(m[1])]
		if !ok {
			return c, false
		}
		c.mods = append(c.mods, vk)
	}
	name := acceleratorModifier.ReplaceAllString(s, "")
	for ours, gnome := range gnomeKeys {
		if strings.EqualFold(gnome, name) {
			c.key = keyCode(ours)
			return c, true
		}
	}
	c.key = keyCode(strings.ToLower(name))
	return c, c.key != 0
}

// captureChord waits while the settings page itself reads the new shortcut. It only answers
// when that is one of the app's own shortcuts, which never reaches the page.
func captureChord(ctx context.Context) (string, error) {
	pressed := make(chan string, 1)
	control.mu.Lock()
	if control.capture != nil {
		control.mu.Unlock()
		return "", errors.New("already waiting for a shortcut")
	}
	control.capture = pressed
	control.mu.Unlock()
	defer func() {
		control.mu.Lock()
		control.capture = nil
		control.mu.Unlock()
	}()
	select {
	case command := <-pressed:
		activeHotkeys.mu.Lock()
		defer activeHotkeys.mu.Unlock()
		return activeHotkeys.keys[command], nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(10 * time.Second):
		return "", errors.New("no shortcut was pressed")
	}
}
