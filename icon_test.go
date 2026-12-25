package main

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func TestTrayIcons(t *testing.T) {
	near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 2 }
	picture := trayPicture(iconBlue, iconWhite)
	for place, want := range map[[2]int]color.NRGBA{{0, 0}: {}, {4, 16}: iconBlue, {16, 11}: iconWhite, {16, 25}: iconWhite, {16, 29}: iconBlue} {
		if got := picture.NRGBAAt(place[0], place[1]); !near(got.R, want.R) || !near(got.G, want.G) || !near(got.B, want.B) || !near(got.A, want.A) {
			t.Errorf("at %v: %v, want %v", place, got, want)
		}
	}
	if dir := os.Getenv("VOICE2TEXT_SCREENS"); dir != "" {
		for s, name := range []string{"ready", "recording", "working"} {
			if err := os.WriteFile(filepath.Join(dir, "tray-"+name+".ico"), trayIcons[state(s)], 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
