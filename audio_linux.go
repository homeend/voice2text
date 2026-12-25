package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// These tools come from pulseaudio-utils. They work with PipeWire too, which Ubuntu uses.

type source struct{ name, description string }

func parseSources(list string) (sources []source) {
	for line := range strings.Lines(list) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "Name: "); ok {
			sources = append(sources, source{name: name, description: name})
		} else if text, ok := strings.CutPrefix(line, "Description: "); ok && len(sources) > 0 {
			sources[len(sources)-1].description = text
		}
	}
	seen := map[string]int{}
	var mics []source
	for _, s := range sources {
		if strings.HasSuffix(s.name, ".monitor") { // what the speakers play
			continue
		}
		seen[s.description]++
		if n := seen[s.description]; n > 1 {
			s.description += fmt.Sprintf(" #%d", n)
		}
		mics = append(mics, s)
	}
	return mics
}

func listSources() ([]source, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pactl", "list", "sources")
	cmd.Env = append(os.Environ(), "LC_ALL=C") // the output is translated otherwise
	out, err := cmd.Output()
	return parseSources(string(out)), err
}

func microphones() []string {
	sources, err := listSources()
	if err != nil {
		log.Printf("list microphones: %v", err)
	}
	names := []string{}
	for _, s := range sources {
		names = append(names, s.description)
	}
	return names
}

type pulseRecording struct {
	cmd   *exec.Cmd
	mu    sync.Mutex
	audio []byte
	done  chan struct{}
}

func startRecording(microphone string) (recorder, error) {
	args := []string{"--format=s16le", fmt.Sprintf("--rate=%d", sampleRate), "--channels=1", "--latency-msec=40", "--client-name=" + appName}
	if microphone != "" {
		sources, err := listSources()
		if err != nil {
			return nil, fmt.Errorf("list microphones: %w", err)
		}
		device := ""
		for _, s := range sources {
			if device == "" && strings.Contains(strings.ToLower(s.description), strings.ToLower(microphone)) {
				device = s.name
			}
		}
		if device == "" {
			return nil, fmt.Errorf("microphone %q is not connected", microphone)
		}
		args = append(args, "--device="+device)
	}
	r := &pulseRecording{cmd: exec.Command("parec", args...), done: make(chan struct{})}
	var problem bytes.Buffer
	r.cmd.Stderr = &problem
	out, err := r.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := r.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the microphone: %w", err)
	}
	started := make(chan struct{})
	go func() {
		defer close(r.done)
		buf := make([]byte, 8192)
		for first := true; ; {
			n, err := out.Read(buf)
			if n > 0 {
				r.mu.Lock()
				r.audio = append(r.audio, buf[:n]...)
				r.mu.Unlock()
				if first {
					close(started)
					first = false
				}
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-started: // the sound really arrives, so the start tone can play
		return r, nil
	case <-r.done:
		_ = r.cmd.Wait()
		return nil, fmt.Errorf("start the microphone: %s", strings.TrimSpace(problem.String()))
	case <-time.After(5 * time.Second):
		_ = r.cmd.Process.Kill()
		<-r.done
		_ = r.cmd.Wait()
		return nil, errors.New("the microphone sends nothing")
	}
}

func (r *pulseRecording) Stop() []float32 {
	time.Sleep(recordingTail)
	_ = r.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-r.done:
	case <-time.After(2 * time.Second):
		_ = r.cmd.Process.Kill()
		<-r.done
	}
	_ = r.cmd.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	pcm := pcm16ToFloat(r.audio)
	log.Printf("recorded %.1f s, peak level %.0f%%", float64(len(pcm))/sampleRate, 100*peak(pcm))
	return pcm
}

func playSound(s sound) {
	cmd := exec.Command("paplay", "--raw", "--format=s16le", fmt.Sprintf("--rate=%d", toneRate), "--channels=1", "--client-name="+appName)
	cmd.Stdin = bytes.NewReader(sounds[s][wavHeaderSize:])
	if err := cmd.Start(); err != nil {
		log.Printf("play sound: %v", err)
		return
	}
	go cmd.Wait()
}
