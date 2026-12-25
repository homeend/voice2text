package main

import (
	"bytes"
	"encoding/binary"
	"image"
)

// encodeIcon makes an .ico file of a 32x32 picture.
func encodeIcon(picture *image.NRGBA) []byte {
	const n = 32
	var pixels bytes.Buffer
	for y := range n {
		for x := range n {
			c := picture.NRGBAAt(x, n-1-y) // the file starts with the lowest row
			pixels.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	pixels.Write(make([]byte, n*n/8)) // the old-style mask, unused with alpha

	var ico bytes.Buffer
	put := func(v any) { _ = binary.Write(&ico, binary.LittleEndian, v) }
	put([]uint16{0, 1, 1})                       // header: one icon
	put([]byte{n, n, 0, 0})                      // size
	put([]uint16{1, 32})                         // planes, bits per pixel
	put([]uint32{uint32(40 + pixels.Len()), 22}) // data length and offset
	put([]uint32{40, n, 2 * n})                  // bitmap header; height covers image and mask
	put([]uint16{1, 32})
	put(make([]uint32, 6))
	ico.Write(pixels.Bytes())
	return ico.Bytes()
}
