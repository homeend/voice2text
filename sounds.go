package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"time"
)

const (
	toneRate      = 22050
	wavHeaderSize = 44
)

var sounds = map[sound][]byte{
	soundStart:  tones(660, 880),
	soundStop:   tones(880, 660),
	soundCancel: tones(440, 440),
	soundError:  tones(300, 300, 220),
}

// soundLength is how long a sound takes, with some time for it to begin.
func soundLength(s sound) time.Duration {
	return time.Duration(len(sounds[s])-wavHeaderSize)*time.Second/(2*toneRate) + 120*time.Millisecond
}

// tones builds a quiet WAV file of short notes.
func tones(notes ...float64) []byte {
	const rate, noteLength = toneRate, toneRate * 7 / 100
	var pcm bytes.Buffer
	for _, hz := range notes {
		for i := range noteLength {
			fade := math.Sin(math.Pi * float64(i) / noteLength)
			v := int16(4000 * fade * math.Sin(2*math.Pi*hz*float64(i)/rate))
			_ = binary.Write(&pcm, binary.LittleEndian, v)
		}
	}
	var wav bytes.Buffer
	put := func(v any) { _ = binary.Write(&wav, binary.LittleEndian, v) }
	put([]byte("RIFF"))
	put(uint32(36 + pcm.Len()))
	put([]byte("WAVEfmt "))
	put(uint32(16))
	put([]uint16{1, 1})
	put([]uint32{rate, rate * 2})
	put([]uint16{2, 16})
	put([]byte("data"))
	put(uint32(pcm.Len()))
	wav.Write(pcm.Bytes())
	return wav.Bytes()
}
