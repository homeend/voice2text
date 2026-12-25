package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func autostartFile() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "autostart", appName+".desktop"), err
}

// autostart tells whether the app starts when the user logs in.
func autostart() (on, possible bool) {
	path, err := autostartFile()
	if err != nil {
		return false, false
	}
	data, err := os.ReadFile(path)
	text := string(data)
	// The desktop's own tools switch it off without deleting the file.
	return err == nil && !strings.Contains(text, "X-GNOME-Autostart-enabled=false") && !strings.Contains(text, "Hidden=true"), true
}

func setAutostart(on bool) error {
	path, err := autostartFile()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// The special characters of quoted commands, and % which stands for arguments.
	exe = strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`, "%", "%%").Replace(exe)
	// The delay gives the desktop time to show its bar, where the icon goes.
	return os.WriteFile(path, fmt.Appendf(nil, `[Desktop Entry]
Type=Application
Name=voice2text
Comment=Dictate text into any window
Exec="%s"
Icon=audio-input-microphone
X-GNOME-Autostart-Delay=3
`, exe), 0o644)
}
