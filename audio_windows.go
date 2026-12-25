package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winmm = windows.NewLazySystemDLL("winmm.dll")

	procWaveInGetNumDevs      = winmm.NewProc("waveInGetNumDevs")
	procWaveInGetDevCaps      = winmm.NewProc("waveInGetDevCapsW")
	procWaveInOpen            = winmm.NewProc("waveInOpen")
	procWaveInPrepareHeader   = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHeader = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer       = winmm.NewProc("waveInAddBuffer")
	procWaveInStart           = winmm.NewProc("waveInStart")
	procWaveInReset           = winmm.NewProc("waveInReset")
	procWaveInClose           = winmm.NewProc("waveInClose")
	procWaveInGetErrorText    = winmm.NewProc("waveInGetErrorTextW")
	procPlaySound             = winmm.NewProc("PlaySoundW")
)

const (
	bufferCount = 8
	bufferBytes = sampleRate / 20 * 2 // 50 ms of 16-bit samples

	// People release the key while finishing the last word.
	recordingTail = 200 * time.Millisecond
)

type waveFormat struct {
	tag, channels                 uint16
	samplesPerSec, avgBytesPerSec uint32
	blockAlign, bitsPerSample     uint16
	extraSize                     uint16
}

type waveHeader struct {
	data          uintptr
	bufferLength  uint32
	bytesRecorded uint32
	user          uintptr
	flags         uint32
	loops         uint32
	next          uintptr
	reserved      uintptr
}

const headerDone = 1

// microphones lists input devices. Windows cuts these names to 31 characters, so different
// devices can share one; repeats get a number.
func microphones() []string {
	count, _, _ := procWaveInGetNumDevs.Call()
	names := make([]string, count)
	seen := map[string]int{}
	for i := range names {
		var caps struct {
			manufacturer, product uint16
			driverVersion         uint32
			name                  [32]uint16
			formats               uint32
			channels, reserved    uint16
		}
		if r, _, _ := procWaveInGetDevCaps.Call(uintptr(i), uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps)); r == 0 {
			names[i] = windows.UTF16ToString(caps.name[:])
		}
		seen[names[i]]++
		if n := seen[names[i]]; n > 1 {
			names[i] += fmt.Sprintf(" #%d", n)
		}
	}
	return names
}

func findMicrophone(wanted string) (uintptr, error) {
	const defaultDevice = 0xFFFFFFFF
	if wanted == "" {
		return defaultDevice, nil
	}
	for i, name := range microphones() {
		if strings.Contains(strings.ToLower(name), strings.ToLower(wanted)) {
			return uintptr(i), nil
		}
	}
	return 0, fmt.Errorf("microphone %q is not connected", wanted)
}

type waveRecording struct {
	handle  uintptr
	ready   windows.Handle
	stop    chan struct{}
	done    chan []byte
	headers [bufferCount]waveHeader
	buffers [bufferCount][bufferBytes]byte
	pin     runtime.Pinner
}

func startRecording(microphone string) (recorder, error) {
	device, err := findMicrophone(microphone)
	if err != nil {
		return nil, err
	}
	ready, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	r := &waveRecording{ready: ready, stop: make(chan struct{}), done: make(chan []byte, 1)}
	// Windows writes into these buffers while Go code runs.
	r.pin.Pin(r)
	const formatPCM, callbackEvent = 1, 0x50000
	format := waveFormat{
		tag: formatPCM, channels: 1, samplesPerSec: sampleRate,
		avgBytesPerSec: sampleRate * 2, blockAlign: 2, bitsPerSample: 16,
	}
	if err := waveCall(procWaveInOpen, uintptr(unsafe.Pointer(&r.handle)), device,
		uintptr(unsafe.Pointer(&format)), uintptr(ready), 0, callbackEvent); err != nil {
		r.release()
		return nil, fmt.Errorf("open the microphone: %w", err)
	}
	for i := range r.headers {
		r.headers[i] = waveHeader{data: uintptr(unsafe.Pointer(&r.buffers[i])), bufferLength: bufferBytes}
		if err = r.headerCall(procWaveInPrepareHeader, i); err != nil {
			break
		}
		if err = r.headerCall(procWaveInAddBuffer, i); err != nil {
			break
		}
	}
	if err == nil {
		err = waveCall(procWaveInStart, r.handle)
	}
	if err != nil {
		r.close()
		return nil, fmt.Errorf("start the microphone: %w", err)
	}
	go r.collect()
	return r, nil
}

func (r *waveRecording) Stop() []float32 {
	time.Sleep(recordingTail)
	close(r.stop)
	pcm := pcm16ToFloat(<-r.done)
	log.Printf("recorded %.1f s, peak level %.0f%%", float64(len(pcm))/sampleRate, 100*peak(pcm))
	return pcm
}

// collect copies filled buffers out in order and hands them back to Windows.
func (r *waveRecording) collect() {
	var audio []byte
	next := 0
	drain := func(reuse bool) {
		for range bufferCount {
			h := &r.headers[next]
			if h.flags&headerDone == 0 {
				return
			}
			audio = append(audio, r.buffers[next][:h.bytesRecorded]...)
			h.flags &^= headerDone
			h.bytesRecorded = 0
			if reuse {
				if err := r.headerCall(procWaveInAddBuffer, next); err != nil {
					log.Printf("microphone: %v", err)
				}
			}
			next = (next + 1) % bufferCount
		}
	}
	for {
		select {
		case <-r.stop:
			drain(false)
			_ = waveCall(procWaveInReset, r.handle) // returns the part-filled buffer
			drain(false)
			r.close()
			r.done <- audio
			return
		default:
			_, _ = windows.WaitForSingleObject(r.ready, 20)
			drain(true)
		}
	}
}

func (r *waveRecording) close() {
	_ = waveCall(procWaveInReset, r.handle)
	for i := range r.headers {
		_ = r.headerCall(procWaveInUnprepareHeader, i)
	}
	_ = waveCall(procWaveInClose, r.handle)
	r.release()
}

func (r *waveRecording) release() {
	_ = windows.CloseHandle(r.ready)
	r.pin.Unpin()
}

func (r *waveRecording) headerCall(p *windows.LazyProc, i int) error {
	return waveCall(p, r.handle, uintptr(unsafe.Pointer(&r.headers[i])), unsafe.Sizeof(r.headers[i]))
}

func waveCall(p *windows.LazyProc, args ...uintptr) error {
	code, _, _ := p.Call(args...)
	if code == 0 {
		return nil
	}
	var text [256]uint16
	procWaveInGetErrorText.Call(code, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return fmt.Errorf("%s (code %d)", strings.TrimSpace(windows.UTF16ToString(text[:])), code)
}

var sounds = map[sound][]byte{
	soundStart:  tones(660, 880),
	soundStop:   tones(880, 660),
	soundCancel: tones(440, 440),
	soundError:  tones(300, 300, 220),
}

func playSound(s sound) {
	const async, noDefault, memory = 1, 2, 4
	procPlaySound.Call(uintptr(unsafe.Pointer(&sounds[s][0])), 0, async|noDefault|memory)
}

// tones builds a quiet WAV file of short notes.
func tones(notes ...float64) []byte {
	const rate, noteLength = 22050, 22050 * 7 / 100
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
