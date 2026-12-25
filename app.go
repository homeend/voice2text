package main

import (
	"log"
	"math"
	"strings"
	"sync/atomic"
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
	soundCancel
	soundError
)

const (
	maxRecording = 5 * time.Minute

	// People press the key while finishing the last word.
	recordingTail = 200 * time.Millisecond

	// How long the icon tells about a failed dictation.
	problemTime = time.Minute
)

type event int

const (
	keyStart event = iota
	keyStartUp
	keyStop
	keyCancel
)

type recorder interface {
	// Stop ends the recording and returns 16 kHz mono samples.
	Stop() []float32
}

// app turns key events into text. Its functions are fields so tests can replace them.
type app struct {
	cfg        func() Config
	preload    func() error
	transcribe func([]float32) (string, error)
	record     func(microphone string) (recorder, error)
	// setRecording switches the stop and cancel keys on and off.
	setRecording func(bool) error
	remember     func(string)
	copyText     func(string) error
	paste        func(keys string) error
	setState     func(state, string)
	play         func(sound)
	quiet        func(bool) // silences everything else on the computer, or stops doing that
}

// run handles key events until the channel closes. Recordings are transcribed in order in
// the background, so a new one can start while the last is still being worked on.
func (a *app) run(events <-chan event) {
	type job struct {
		number int64
		pcm    []float32
	}
	jobs := make(chan job, 16)
	var cancelled atomic.Int64 // jobs up to this number are not wanted any more
	done := make(chan struct{})
	finished := make(chan string, 16)
	go func() {
		defer close(done)
		for j := range jobs {
			finished <- a.deliver(j.pcm, func() bool { return j.number > cancelled.Load() })
		}
	}()
	defer func() {
		close(jobs)
		<-done
	}()

	var rec recorder
	var limit <-chan time.Time
	var last, ended int64 // numbers of the newest job, and of the last one that is done
	working := func() bool { return last > max(ended, cancelled.Load()) }
	problem := ""
	var forget <-chan time.Time // when the problem is old news
	setProblem := func(text string) {
		problem, forget = text, nil
		if text != "" {
			forget = time.After(problemTime)
		}
	}
	show := func() {
		switch {
		case rec != nil:
			a.setState(stateRecording, "")
		case working():
			a.setState(stateWorking, "")
		default:
			a.setState(stateIdle, problem)
		}
	}
	start := func() {
		setProblem("")
		go func() {
			if err := a.preload(); err != nil {
				log.Printf("load model: %v", err)
			}
		}()
		r, err := a.record(a.cfg().Microphone)
		if err == nil {
			if err = a.setRecording(true); err != nil {
				r.Stop()
				_ = a.setRecording(false)
			}
		}
		if err != nil {
			log.Printf("record: %v", err)
			setProblem(err.Error())
			a.play(soundError)
			show()
			return
		}
		rec, limit = r, time.After(maxRecording)
		a.play(soundStart)
		a.quiet(true)
		show()
	}
	end := func() []float32 {
		pcm := rec.Stop()
		a.quiet(false)
		rec, limit = nil, nil
		if err := a.setRecording(false); err != nil {
			log.Printf("release keys: %v", err)
		}
		return pcm
	}
	stop := func() {
		pcm := end()
		a.play(soundStop)
		last++
		jobs <- job{last, pcm}
		show()
	}
	for {
		select {
		case ev, open := <-events:
			switch {
			case !open:
				if rec != nil {
					end()
				}
				return
			case ev == keyStart && rec == nil:
				start()
			case rec == nil && ev == keyCancel && working():
				cancelled.Store(last)
				a.play(soundCancel)
				log.Print("transcription cancelled")
				show()
			case rec == nil:
				// The key was pressed just as the recording ended.
			case ev == keyCancel:
				end()
				a.play(soundCancel)
				log.Print("recording cancelled")
				show()
			case ev == keyStop,
				ev == keyStart && a.cfg().Mode == "toggle",
				ev == keyStartUp && a.cfg().Mode == "hold":
				stop()
			}
		case <-limit:
			log.Printf("stopped recording after %v", maxRecording)
			stop()
		case text := <-finished:
			ended++
			setProblem(text)
			show()
		case <-forget:
			setProblem("")
			show()
		}
	}
}

// deliver transcribes a recording and hands over the text, if it is still wanted by then. It
// returns a problem to show.
func (a *app) deliver(pcm []float32, wanted func() bool) string {
	if !wanted() {
		return ""
	}
	text, err := a.transcribe(pcm)
	if !wanted() {
		return ""
	}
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
			return "Last dictation: heard nothing. Check the microphone"
		}
		return "No speech heard"
	}
	a.remember(text)
	cfg := a.cfg()
	if cfg.AppendSpace {
		text += " "
	}
	if err := a.copyText(text); err != nil {
		log.Printf("copy to clipboard: %v", err)
		a.play(soundError)
		return "Could not use the clipboard"
	}
	if cfg.Paste == "none" {
		return ""
	}
	if err := a.paste(cfg.Paste); err != nil {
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
