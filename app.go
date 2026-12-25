package main

import (
	"log"
	"math"
	"strings"
	"time"
)

type state int

const (
	stateIdle state = iota
	stateRecording
	stateWorking
)

type sound int

const (
	soundStart sound = iota
	soundStop
	soundError
)

const maxRecording = 5 * time.Minute

type event int

const (
	keyDown event = iota
	keyUp
)

type recording interface {
	// Stop ends the recording and returns 16 kHz mono samples.
	Stop() []float32
}

// app turns key events into text. Its functions are fields so tests can replace them.
type app struct {
	mode        string
	appendSpace bool
	preload     func() error
	transcribe  func([]float32) (string, error)
	record      func() (recording, error)
	copyText    func(string) error
	paste       func() error // nil = clipboard only
	setState    func(state, string)
	play        func(sound)
}

// run handles key events until the channel closes. Recordings are transcribed in order in
// the background, so a new one can start while the last is still being worked on.
func (a *app) run(events <-chan event) {
	jobs := make(chan []float32, 16)
	done := make(chan struct{})
	finished := make(chan string, 16)
	go func() {
		defer close(done)
		for pcm := range jobs {
			finished <- a.deliver(pcm)
		}
	}()
	defer func() {
		close(jobs)
		<-done
	}()

	var rec recording
	var limit <-chan time.Time
	pending := 0
	problem := ""
	show := func() {
		switch {
		case rec != nil:
			a.setState(stateRecording, "")
		case pending > 0:
			a.setState(stateWorking, "")
		default:
			a.setState(stateIdle, problem)
		}
	}
	start := func() {
		problem = ""
		go func() {
			if err := a.preload(); err != nil {
				log.Printf("load model: %v", err)
			}
		}()
		r, err := a.record()
		if err != nil {
			log.Printf("record: %v", err)
			problem = err.Error()
			a.play(soundError)
			show()
			return
		}
		rec, limit = r, time.After(maxRecording)
		a.play(soundStart)
		show()
	}
	stop := func() {
		pcm := rec.Stop()
		rec, limit = nil, nil
		a.play(soundStop)
		pending++
		jobs <- pcm
		show()
	}
	for {
		select {
		case ev, open := <-events:
			switch {
			case !open:
				if rec != nil {
					rec.Stop()
				}
				return
			case ev == keyDown && rec == nil:
				start()
			case ev == keyDown && a.mode == "toggle", ev == keyUp && a.mode == "hold" && rec != nil:
				stop()
			}
		case <-limit:
			log.Printf("stopped recording after %v", maxRecording)
			stop()
		case problem = <-finished:
			pending--
			show()
		}
	}
}

// deliver transcribes a recording and hands over the text. It returns a problem to show.
func (a *app) deliver(pcm []float32) string {
	text, err := a.transcribe(pcm)
	if err != nil {
		log.Printf("transcribe: %v", err)
		a.play(soundError)
		return err.Error()
	}
	text = strings.TrimSpace(text)
	if text == "" {
		log.Print("no speech in the recording")
		if peak(pcm) < 0.002 {
			a.play(soundError)
			return "The microphone sends almost no sound; is it on?"
		}
		return "No speech heard"
	}
	if a.appendSpace {
		text += " "
	}
	if err := a.copyText(text); err != nil {
		log.Printf("copy to clipboard: %v", err)
		a.play(soundError)
		return "Could not use the clipboard"
	}
	if a.paste == nil {
		return ""
	}
	if err := a.paste(); err != nil {
		log.Printf("paste: %v", err)
		a.play(soundError)
		return "Not pasted; the text is in the clipboard"
	}
	return ""
}

// peak is the loudest sample, from 0 to 1.
func peak(pcm []float32) float64 {
	top := 0.0
	for _, v := range pcm {
		top = max(top, math.Abs(float64(v)))
	}
	return top
}
