package main

import (
	"image/color"
	"math"
)

// The bar is drawn here, because a window without corners and edges of its own needs a picture
// with transparency. All sizes are for a normal screen; scale is 2 on one with 200 %.

const (
	barHeight, barCell, barPadding = 32.0, 36.0, 4.0
)

var (
	barGround = color.NRGBA{0x1B, 0x1D, 0x21, 0xF2}
	barEdge   = color.NRGBA{0x5A, 0x60, 0x6A, 0xFF}
	barHover  = color.NRGBA{0x3E, 0x43, 0x4B, 0xFF}
	barWhite  = color.NRGBA{0xF1, 0xF3, 0xF5, 0xFF}
	barRed    = color.NRGBA{0xF0, 0x4F, 0x4F, 0xFF}
	barBlue   = color.NRGBA{0x5B, 0x9B, 0xFF, 0xFF}
)

// barCells is the number of places for icons: the buttons, and a sign for what is going on.
func barCells(s state) int {
	if s == stateIdle {
		return 1
	}
	return 1 + len(barActions(s))
}

func barSize(s state, scale float64) (width, height int) {
	return int(math.Ceil((float64(barCells(s))*barCell + 2*barPadding) * scale)), int(math.Ceil(barHeight * scale))
}

// barHit tells which button is at a place, or -1.
func barHit(s state, x, scale float64) int {
	cell := int(math.Floor((x/scale - barPadding) / barCell))
	first := barCells(s) - len(barActions(s))
	if cell < first || cell >= barCells(s) {
		return -1
	}
	return cell - first
}

// canvas has premultiplied pixels in the order that Windows wants: blue, green, red, alpha.
type canvas struct {
	pixels        []byte
	width, height int
	scale         float64
}

// fill paints everything where the distance to a shape is negative. Edges are smooth.
func (c *canvas) fill(paint color.NRGBA, strength float64, distance func(x, y float64) float64) {
	for y := range c.height {
		for x := range c.width {
			d := distance((float64(x)+0.5)/c.scale, (float64(y)+0.5)/c.scale) * c.scale
			alpha := min(max(0.5-d, 0), 1) * strength * float64(paint.A) / 255
			if alpha == 0 {
				continue
			}
			p := c.pixels[4*(y*c.width+x):][:4]
			for i, v := range []byte{paint.B, paint.G, paint.R, 0xFF} {
				p[i] = byte(math.Round(float64(v)*alpha + float64(p[i])*(1-alpha)))
			}
		}
	}
}

func box(cx, cy, halfWidth, halfHeight, radius float64) func(x, y float64) float64 {
	return func(x, y float64) float64 {
		dx, dy := math.Abs(x-cx)-halfWidth+radius, math.Abs(y-cy)-halfHeight+radius
		return math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0) - radius
	}
}

func line(x1, y1, x2, y2, thickness float64) func(x, y float64) float64 {
	return func(x, y float64) float64 {
		dx, dy := x2-x1, y2-y1
		t := min(max(((x-x1)*dx+(y-y1)*dy)/(dx*dx+dy*dy), 0), 1)
		return math.Hypot(x-x1-t*dx, y-y1-t*dy) - thickness/2
	}
}

// lowerArc is the lower half of a ring.
func lowerArc(cx, cy, radius, thickness float64) func(x, y float64) float64 {
	return func(x, y float64) float64 {
		if y < cy {
			return math.Hypot(math.Abs(x-cx)-radius, y-cy) - thickness/2
		}
		return math.Abs(math.Hypot(x-cx, y-cy)-radius) - thickness/2
	}
}

// drawBar paints the bar. Hover is the button under the mouse or -1, and phase, from 0 to 1,
// is the place in the animation.
func drawBar(s state, hover int, phase, scale float64) *canvas {
	width, height := barSize(s, scale)
	c := &canvas{make([]byte, 4*width*height), width, height, scale}
	w, h := float64(width)/scale, float64(height)/scale
	strength := 1.0
	if s == stateIdle && hover < 0 {
		strength = 0.7 // it is always there, so it should not draw attention
	}
	c.fill(barEdge, strength, box(w/2, h/2, w/2, h/2, h/2))
	c.fill(barGround, 1, box(w/2, h/2, w/2-1, h/2-1, h/2-1))
	center := func(cell int) float64 { return barPadding + (float64(cell)+0.5)*barCell }
	y := h / 2
	first := barCells(s) - len(barActions(s))
	if hover >= 0 {
		c.fill(barHover, 1, box(center(first+hover), y, 15, 12.5, 12.5))
	}
	if x := center(0); s == stateRecording {
		pulse := 0.5 - 0.5*math.Cos(2*math.Pi*phase)
		c.fill(barRed, 0.35*pulse, box(x, y, 10, 10, 10))
		c.fill(barRed, 1, box(x, y, 6, 6, 6))
	} else if s == stateWorking {
		for i := range 3 {
			glow := 0.5 + 0.5*math.Cos(2*math.Pi*(phase-float64(i)/3))
			c.fill(barBlue, 0.25+0.75*glow, box(x+float64(i-1)*8, y, 2.7, 2.7, 2.7))
		}
	}
	for i, action := range barActions(s) {
		x := center(first + i)
		switch action {
		case keyStart:
			c.fill(barWhite, strength, box(x, y-3, 3, 5.5, 3))
			c.fill(barWhite, strength, lowerArc(x, y-1.5, 5.7, 1.7))
			c.fill(barWhite, strength, line(x, y+4.5, x, y+7.5, 1.7))
			c.fill(barWhite, strength, line(x-3, y+7.8, x+3, y+7.8, 1.7))
		case keyStop:
			c.fill(barWhite, 1, box(x, y, 5.5, 5.5, 1.5))
		case keyCancel:
			c.fill(barWhite, 1, line(x-4.5, y-4.5, x+4.5, y+4.5, 2))
			c.fill(barWhite, 1, line(x+4.5, y-4.5, x-4.5, y+4.5, 2))
		}
	}
	return c
}
