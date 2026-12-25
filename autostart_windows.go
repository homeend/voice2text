package main

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

// autostart tells whether the app starts with Windows. That is only possible for the
// installed copy: a downloaded one would start with the install window.
func autostart() (on, possible bool) {
	if !isInstalled() {
		return false, false
	}
	p, err := userPlace()
	return err == nil && p.startsWithWindows(), err == nil
}

func setAutostart(on bool) error {
	p, err := userPlace()
	if err != nil {
		return err
	}
	return p.startWithWindows(on)
}

// switchedOff is where the Task Manager keeps what the user switched off there.
const switchedOff = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder`

func (p place) startsWithWindows() bool {
	for _, link := range p.existing("startup") {
		if !p.isSwitchedOff(filepath.Base(link)) {
			return true
		}
	}
	return false
}

func (p place) isSwitchedOff(link string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, p.startupKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	state, _, err := k.GetBinaryValue(link)
	return err == nil && len(state) > 0 && state[0]&1 == 1 // 2 is on, 3 is off
}

func (p place) startWithWindows(on bool) error {
	mine := filepath.Join(p.shortcuts["startup"], appName+".lnk")
	for _, link := range p.existing("startup") { // they may start an old copy
		if err := os.Remove(link); err != nil {
			return err
		}
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, p.startupKey, registry.SET_VALUE); err == nil {
		err = k.DeleteValue(filepath.Base(mine))
		k.Close()
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	if !on {
		return nil
	}
	return writeShortcut(mine, p.exe(), "Dictate text into any window")
}
