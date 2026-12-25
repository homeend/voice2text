package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Config struct {
	Mode               string `json:"mode"`                 // "toggle", "start_stop" or "hold"
	Hotkey             string `json:"hotkey"`               // for example "win+f9"
	StopKey            string `json:"stop_key"`             // used by "start_stop"
	CancelKey          string `json:"cancel_key"`           // or "none"
	HistoryKey         string `json:"history_key"`          // or "none"
	Language           string `json:"language"`             // "auto", "pl", "en", ...
	Microphone         string `json:"microphone"`           // part of the device name; empty = Windows default
	Device             string `json:"device"`               // "auto", "gpu" or "cpu"
	Paste              string `json:"paste"`                // keys sent to paste, or "none" for clipboard only
	AppendSpace        bool   `json:"append_space"`         // so consecutive dictations don't run together
	Sounds             bool   `json:"sounds"`               //
	MuteOthers         bool   `json:"mute_others"`          // silence the speakers while recording
	Bar                string `json:"bar"`                  // button on the screen: "always", "active" or "never"
	BarPosition        string `json:"bar_position"`         // one of barPositions
	HistoryLimit       int    `json:"history_limit"`        // -1 = keep everything, 0 = store nothing
	HistoryDir         string `json:"history_dir"`          // empty = next to the config
	HistoryFormat      string `json:"history_format"`       // "txt" or "md"
	HistoryName        string `json:"history_name"`         // pattern of the file names, see note.go
	UnloadAfterMinutes int    `json:"unload_after_minutes"` // 0 = keep the model loaded
	Model              string `json:"model"`                // file in the models folder, or a full path

	dir string
}

const (
	defaultModel = "cohere-transcribe-2.0-Q8_0.gguf"
	vadModel     = "silero-vad-v6.2-F32.gguf"
)

func defaultConfig() Config {
	c := Config{
		Mode:               "toggle",
		Hotkey:             "win+f9",
		StopKey:            "win+f10",
		CancelKey:          "esc",
		HistoryKey:         "win+f8",
		Language:           "auto",
		Device:             "auto",
		Paste:              "ctrl+v",
		AppendSpace:        true,
		Sounds:             true,
		MuteOthers:         true,
		Bar:                "always",
		BarPosition:        "bottom",
		HistoryLimit:       -1,
		HistoryFormat:      "txt",
		HistoryName:        defaultHistoryName,
		UnloadAfterMinutes: 15,
		Model:              defaultModel,
	}
	platformDefaults(&c)
	return c
}

func configPath(dir string) string { return filepath.Join(dir, "config.json") }

// loadConfig reads the config, writing the defaults on first run.
func loadConfig(dir string) (Config, error) {
	cfg := defaultConfig()
	cfg.dir = dir
	path := configPath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, cfg.save()
	}
	if err != nil {
		return cfg, err
	}
	// Notepad and PowerShell can save a byte order mark, which JSON doesn't allow.
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if !bytes.Contains(data, []byte(`"history_format"`)) && cfg.HistoryLimit == 1000 {
		cfg.HistoryLimit = -1 // the default before each dictation was a file
	}
	if err := cfg.validate(); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) save() error {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// Replacing the file in one step can't leave half a config behind.
	tmp := configPath(c.dir) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, configPath(c.dir))
}

// activeStopKey is the separate stop key, or "" when the mode doesn't use one.
func (c Config) activeStopKey() string {
	if c.Mode == "start_stop" {
		return c.StopKey
	}
	return ""
}

func (c Config) validateKeys() error {
	used := map[string]string{}
	for _, k := range []struct {
		name, use string
		active    bool // in the current mode
		always    bool // not only while recording
	}{
		{c.Hotkey, "start", true, true},
		{c.StopKey, "stop", c.activeStopKey() != "", !bareWhileRecording},
		{c.CancelKey, "cancel", true, !bareWhileRecording},
		{c.HistoryKey, "history", true, true},
	} {
		if k.name == "none" && (k.use == "cancel" || k.use == "history") {
			continue
		}
		key, err := parseChord(k.name)
		if err != nil {
			return fmt.Errorf("%s key: %w", k.use, err)
		}
		if k.always && len(key.mods) == 0 && !key.rarelyTyped() {
			return fmt.Errorf("%s alone would stop working in every other program. Add Ctrl, Shift, Alt or Win", key.label())
		}
		if !k.active {
			continue
		}
		if other, taken := used[key.String()]; taken {
			return fmt.Errorf("%s is already the %s key", key.label(), other)
		}
		used[key.String()] = k.use
	}
	return nil
}

func (c Config) validate() error {
	if err := c.validateKeys(); err != nil {
		return err
	}
	if c.Mode == "hold" && !canHold {
		return errors.New("holding a key is not possible on this system")
	}
	if c.Paste != "none" {
		if _, err := parseChord(c.Paste); err != nil {
			return fmt.Errorf("paste: %w", err)
		}
	}
	if !slices.Contains([]string{"toggle", "start_stop", "hold"}, c.Mode) {
		return fmt.Errorf(`mode: %q is not "toggle", "start_stop" or "hold"`, c.Mode)
	}
	if !slices.Contains([]string{"auto", "gpu", "cpu"}, c.Device) {
		return fmt.Errorf(`device: %q is not "auto", "gpu" or "cpu"`, c.Device)
	}
	if !c.validBar() {
		return fmt.Errorf("bar: %q at %q is not possible", c.Bar, c.BarPosition)
	}
	if c.Model == "" {
		return errors.New("model: must not be empty")
	}
	if c.HistoryLimit < -1 {
		return errors.New("history_limit: must be -1 or more")
	}
	if c.HistoryDir != "" && !filepath.IsAbs(c.HistoryDir) {
		return errors.New("history folder: write the full path")
	}
	if !slices.Contains([]string{"txt", "md"}, c.HistoryFormat) {
		return fmt.Errorf(`history_format: %q is not "txt" or "md"`, c.HistoryFormat)
	}
	if err := checkName(c.HistoryName); err != nil {
		return err
	}
	if c.UnloadAfterMinutes < 0 {
		return errors.New("unload_after_minutes: must not be negative")
	}
	return nil
}

func modelDir(dir string) string { return filepath.Join(dir, "models") }

func (c Config) modelPath() string {
	if filepath.IsAbs(c.Model) {
		return c.Model
	}
	return filepath.Join(modelDir(c.dir), c.Model)
}

func (c Config) vadPath() string { return filepath.Join(modelDir(c.dir), vadModel) }

// chord is a key with modifiers, as Windows virtual-key codes.
type chord struct {
	mods []uint16
	key  uint16
}

const (
	vkShift = 0x10
	vkCtrl  = 0x11
	vkAlt   = 0x12
	vkLWin  = 0x5B
	vkRWin  = 0x5C
)

var modifierKeys = map[string]uint16{"ctrl": vkCtrl, "shift": vkShift, "alt": vkAlt, "win": vkLWin}

var namedKeys = map[string]uint16{
	"space": 0x20, "pause": 0x13, "scrolllock": 0x91, "insert": 0x2D, "delete": 0x2E,
	"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
	"esc": 0x1B, "enter": 0x0D, "tab": 0x09, "backspace": 0x08,
	"left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"num0": 0x60, "num1": 0x61, "num2": 0x62, "num3": 0x63, "num4": 0x64,
	"num5": 0x65, "num6": 0x66, "num7": 0x67, "num8": 0x68, "num9": 0x69,
	"num*": 0x6A, "num-": 0x6D, "num.": 0x6E, "num/": 0x6F,
}

func parseChord(s string) (chord, error) {
	var c chord
	parts := strings.Split(strings.ToLower(s), "+")
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if i < len(parts)-1 {
			vk, ok := modifierKeys[p]
			if !ok {
				return c, fmt.Errorf("%q: %q is not ctrl, shift, alt or win", s, p)
			}
			if slices.Contains(c.mods, vk) {
				return c, fmt.Errorf("%q: %q is repeated", s, p)
			}
			c.mods = append(c.mods, vk)
			continue
		}
		c.key = keyCode(p)
		if c.key == 0 {
			return c, fmt.Errorf("%q: unknown key %q", s, p)
		}
	}
	return c, nil
}

func keyCode(name string) uint16 {
	if vk, ok := namedKeys[name]; ok {
		return vk
	}
	if len(name) == 1 && (name[0] >= 'a' && name[0] <= 'z' || name[0] >= '0' && name[0] <= '9') {
		return uint16(strings.ToUpper(name)[0])
	}
	for n := 1; n <= 24; n++ {
		if name == fmt.Sprintf("f%d", n) {
			return uint16(0x70 + n - 1)
		}
	}
	return 0
}

// keyName is the reverse of keyCode, or "" for a key without a name.
func keyName(vk uint16) string {
	for name, code := range namedKeys {
		if code == vk {
			return name
		}
	}
	switch {
	case vk >= '0' && vk <= '9' || vk >= 'A' && vk <= 'Z':
		return strings.ToLower(string(rune(vk)))
	case vk >= 0x70 && vk < 0x70+24:
		return fmt.Sprintf("f%d", vk-0x70+1)
	}
	return ""
}

// String writes the shortcut the way parseChord reads it, always in the same order.
func (c chord) String() string {
	var parts []string
	for _, name := range []string{"ctrl", "shift", "alt", "win"} {
		if slices.Contains(c.mods, modifierKeys[name]) {
			parts = append(parts, name)
		}
	}
	return strings.Join(append(parts, keyName(c.key)), "+")
}

// label is the shortcut for people, such as "Ctrl+Shift+D".
func (c chord) label() string {
	parts := strings.Split(c.String(), "+")
	for i, p := range parts {
		if p == "win" {
			parts[i] = winLabel
		} else if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "+")
}

// rarelyTyped reports whether the key can be taken from all programs without a modifier.
func (c chord) rarelyTyped() bool {
	return c.key >= 0x70 && c.key < 0x70+24 ||
		slices.Contains([]string{"pause", "scrolllock", "insert"}, keyName(c.key))
}
