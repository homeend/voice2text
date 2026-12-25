package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
)

// The icon of the program, a white microphone on red.
//
//go:embed ui/icon.png
var programIcon []byte

var (
	iconRed   = color.NRGBA{0xC6, 0x2F, 0x2F, 0xFF}
	iconBlue  = color.NRGBA{0x25, 0x63, 0xEB, 0xFF}
	iconWhite = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
)

// The icon near the clock is the program's icon, in other colours while something is going on.
var trayIcons = map[state][]byte{
	stateIdle:      encodeIcon(trayPicture(iconRed, iconWhite)),
	stateRecording: encodeIcon(trayPicture(iconWhite, iconRed)),
	stateWorking:   encodeIcon(trayPicture(iconBlue, iconWhite)),
}

// trayPicture is the program's icon, small and in other colours.
func trayPicture(ground, microphone color.NRGBA) *image.NRGBA {
	big, err := png.Decode(bytes.NewReader(programIcon))
	if err != nil {
		panic(err) // it is part of the program
	}
	const n = 32
	step := big.Bounds().Dx() / n
	small := image.NewNRGBA(image.Rect(0, 0, n, n))
	for i := range n * n {
		// Each small pixel is the average of a square of big ones.
		var white, alpha float64
		for j := range step * step {
			c := color.NRGBAModel.Convert(big.At(i%n*step+j%step, i/n*step+j/step)).(color.NRGBA)
			a := float64(c.A) / 0xFF
			alpha += a
			// The icon has two colours, and green tells how much of each there is.
			white += a * min(max((float64(c.G)-float64(iconRed.G))/float64(0xFF-iconRed.G), 0), 1)
		}
		if alpha == 0 {
			continue
		}
		white /= alpha
		mix := func(a, b uint8) uint8 { return uint8(float64(a)*(1-white) + float64(b)*white + 0.5) }
		small.SetNRGBA(i%n, i/n, color.NRGBA{
			mix(ground.R, microphone.R), mix(ground.G, microphone.G), mix(ground.B, microphone.B),
			uint8(alpha/float64(step*step)*0xFF + 0.5),
		})
	}
	return small
}
