// voice2text: press a global key, speak, and the text is pasted into the active window.
package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

const appName = "voice2text"

const developmentVersion = "development build"

var version = developmentVersion // set by build.ps1

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		if !installFirst() {
			runTray(false)
		}
		return
	}
	if len(args) == 1 && args[0] == "start" {
		runTray(true)
		return
	}
	if args[0] == "worker" {
		if err := runWorker(args[1:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "worker:", err)
			os.Exit(1)
		}
		return
	}
	attachConsole()
	if err := runCommand(args); err != nil {
		fmt.Fprintln(os.Stderr, appName+":", err)
		os.Exit(1)
	}
}

func runCommand(args []string) error {
	if done, err := platformCommand(args); done {
		return err
	}
	switch {
	case args[0] == "version" && len(args) == 1:
		fmt.Println(version)
		return nil
	case args[0] == "setup" && len(args) == 1:
		cfg, err := loadConfig(dataDir())
		if err != nil {
			return err
		}
		if err := setupInTerminal(cfg, os.Stdout); err != nil {
			return err
		}
		fmt.Println(setupNote())
		return nil
	case args[0] == "mics" && len(args) == 1:
		for _, name := range microphones() {
			fmt.Println(name)
		}
		return nil
	case args[0] == "transcribe" && len(args) == 2:
		cfg, err := loadConfig(dataDir())
		if err != nil {
			return err
		}
		pcm, err := readWav(args[1])
		if err != nil {
			return err
		}
		eng := newEngine(func() Config { return cfg }, os.Stderr)
		defer eng.Unload()
		text, err := eng.Transcribe(pcm)
		if err != nil {
			return err
		}
		fmt.Println(text)
		return nil
	}
	return errors.New("usage: voice2text [start | setup | version | mics | transcribe <16 kHz mono 16-bit file.wav>]")
}

// openLog starts a new log at each launch, so it can't grow without bound.
func openLog(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	log.SetOutput(f)
	return f, nil
}

func readWav(path string) ([]float32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	bad := fmt.Errorf("%s: need a 16 kHz mono 16-bit PCM WAV file", path)
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, bad
	}
	formatOK := false
	for o := 12; o+8 <= len(b); {
		id, size := string(b[o:o+4]), int(binary.LittleEndian.Uint32(b[o+4:]))
		body := b[o+8:]
		if size > len(body) {
			size = len(body)
		}
		body = body[:size]
		switch id {
		case "fmt ":
			formatOK = size >= 16 &&
				binary.LittleEndian.Uint16(body[2:]) == 1 &&
				binary.LittleEndian.Uint32(body[4:]) == sampleRate &&
				binary.LittleEndian.Uint16(body[14:]) == 16
		case "data":
			if !formatOK {
				return nil, bad
			}
			return pcm16ToFloat(body), nil
		}
		o += 8 + size + size%2
	}
	return nil, bad
}

func pcm16ToFloat(b []byte) []float32 {
	pcm := make([]float32, len(b)/2)
	for i := range pcm {
		pcm[i] = float32(int16(binary.LittleEndian.Uint16(b[i*2:]))) / 32768
	}
	return pcm
}
