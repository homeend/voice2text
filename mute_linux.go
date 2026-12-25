package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func pactl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pactl", args...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C") // the answers are translated otherwise
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("pactl %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// defaultOutput tells which speakers are in use, and whether they are muted.
func defaultOutput() (id string, muted bool, err error) {
	if id, err = pactl("get-default-sink"); err != nil {
		return "", false, err
	}
	state, err := pactl("get-sink-mute", id)
	return id, state == "Mute: yes", err
}

func setMuted(id string, muted bool) error {
	state := "0"
	if muted {
		state = "1"
	}
	_, err := pactl("set-sink-mute", id, state)
	return err
}
