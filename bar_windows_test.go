package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestBarPlace(t *testing.T) {
	area := rect{-1920, 0, 0, 1040} // a screen to the left of the main one, with a taskbar
	for _, position := range barPositions {
		x, y := barPlace(position, area, 100, 40, 10)
		want := map[string][2]int32{
			"bottom": {-1010, 990}, "bottom-left": {-1910, 990}, "bottom-right": {-110, 990}, "left": {-1910, 500},
			"right": {-110, 500}, "top": {-1010, 10}, "top-left": {-1910, 10}, "top-right": {-110, 10},
		}[position]
		if want != [2]int32{x, y} {
			t.Errorf("%s: %d, %d; want %v", position, x, y, want)
		}
	}
}

func TestBarButtons(t *testing.T) {
	for s, want := range map[state][]event{stateIdle: {keyStart}, stateRecording: {keyStop, keyCancel}, stateWorking: {keyCancel}} {
		for _, scale := range []float64{1, 1.5, 2} {
			width, _ := barSize(s, scale)
			var got []event
			last := -1
			for x := range width {
				if i := barHit(s, float64(x), scale); i >= 0 && i != last {
					last = i
					got = append(got, barActions(s)[i])
				}
			}
			if len(got) != len(want) || got[0] != want[0] || got[len(got)-1] != want[len(want)-1] {
				t.Errorf("state %d at %v: %v, want %v", s, scale, got, want)
			}
		}
	}
}

// TestBarPicture saves pictures of all states on a light and a dark ground.
func TestBarPicture(t *testing.T) {
	dir := os.Getenv("VOICE2TEXT_SCREENS")
	if dir == "" {
		t.Skip("needs VOICE2TEXT_SCREENS")
	}
	picture := image.NewRGBA(image.Rect(0, 0, 700, 420))
	for y := range 420 {
		for x := range 700 {
			ground := color.RGBA{0xF4, 0xF5, 0xF7, 0xFF}
			if x >= 350 {
				ground = color.RGBA{0x20, 0x20, 0x20, 0xFF}
			}
			picture.Set(x, y, ground)
		}
	}
	for row, show := range []struct {
		state state
		hover int
		phase float64
	}{{stateIdle, -1, 0}, {stateIdle, 0, 0}, {stateRecording, -1, 0.5}, {stateRecording, 0, 0.1}, {stateWorking, -1, 0.3}} {
		for column := range 2 {
			c := drawBar(show.state, show.hover, show.phase, 2)
			for y := range c.height {
				for x := range c.width {
					p := c.pixels[4*(y*c.width+x):][:4]
					at := picture.RGBAAt(20+350*column+x, 10+82*row+y)
					mix := func(over, under byte) byte { return byte(int(over) + int(under)*(255-int(p[3]))/255) }
					picture.Set(20+350*column+x, 10+82*row+y, color.RGBA{mix(p[2], at.R), mix(p[1], at.G), mix(p[0], at.B), 0xFF})
				}
			}
		}
	}
	f, err := os.Create(filepath.Join(dir, "bar.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, picture); err != nil {
		t.Fatal(err)
	}
}
