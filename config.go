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
	Hotkey             string `json:"hotkey"`               // for example "win+f9"
	Mode               string `json:"mode"`                 // "hold" or "toggle"
	Language           string `json:"language"`             // "auto", "pl", "en", ...
	Microphone         string `json:"microphone"`           // part of the device name; empty = Windows default
	Device             string `json:"device"`               // "auto", "gpu" or "cpu"
	Paste              string `json:"paste"`                // keys sent to paste, or "none" for clipboard only
	AppendSpace        bool   `json:"append_space"`         // so consecutive dictations don't run together
	Sounds             bool   `json:"sounds"`               //
	UnloadAfterMinutes int    `json:"unload_after_minutes"` // 0 = keep the model loaded
	Model              string `json:"model"`                // file in the models folder, or a full path

	dir string
}

const vadModel = "silero-vad-v6.2-F32.gguf"

func defaultConfig() Config {
	return Config{
		Hotkey:             "win+f9",
		Mode:               "hold",
		Language:           "auto",
		Device:             "auto",
		Paste:              "ctrl+v",
		AppendSpace:        true,
		Sounds:             true,
		UnloadAfterMinutes: 15,
		Model:              "cohere-transcribe-2.0-Q8_0.gguf",
	}
}

func configPath(dir string) string { return filepath.Join(dir, "config.json") }

// loadConfig reads the config, writing the defaults on first run.
func loadConfig(dir string) (Config, error) {
	cfg := defaultConfig()
	cfg.dir = dir
	path := configPath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return cfg, err
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return cfg, err
		}
		return cfg, os.WriteFile(path, append(data, '\n'), 0o644)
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
	if err := cfg.validate(); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	if _, err := parseChord(c.Hotkey); err != nil {
		return fmt.Errorf("hotkey: %w", err)
	}
	if c.Paste != "none" {
		if _, err := parseChord(c.Paste); err != nil {
			return fmt.Errorf("paste: %w", err)
		}
	}
	if !slices.Contains([]string{"hold", "toggle"}, c.Mode) {
		return fmt.Errorf(`mode: %q is not "hold" or "toggle"`, c.Mode)
	}
	if !slices.Contains([]string{"auto", "gpu", "cpu"}, c.Device) {
		return fmt.Errorf(`device: %q is not "auto", "gpu" or "cpu"`, c.Device)
	}
	if c.Model == "" {
		return errors.New("model: must not be empty")
	}
	if c.UnloadAfterMinutes < 0 {
		return errors.New("unload_after_minutes: must not be negative")
	}
	return nil
}

func (c Config) modelPath() string {
	if filepath.IsAbs(c.Model) {
		return c.Model
	}
	return filepath.Join(c.dir, "models", c.Model)
}

func (c Config) vadPath() string { return filepath.Join(c.dir, "models", vadModel) }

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
	// A bare letter would stop that letter from being typed anywhere.
	if len(c.mods) == 0 && (c.key == 0x20 || c.key >= '0' && c.key <= 'Z') {
		return c, fmt.Errorf("%q: add ctrl, shift, alt or win", s)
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
