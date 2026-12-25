package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

// The engine starts its own program as the worker, which here is this test binary.
func TestMain(m *testing.M) {
	if len(os.Args) == 7 && os.Args[1] == "worker" {
		fakeWorker(os.Args[5], os.Args[3])
		return
	}
	_ = os.Setenv("VOICE2TEXT_ENGINE", "unused") // the fake worker needs none
	os.Exit(m.Run())
}

// fakeWorker fails on the GPU in the way its model name asks for.
func fakeWorker(device, model string) {
	out := json.NewEncoder(os.Stdout)
	if device == "gpu" && strings.Contains(model, "load-fails") {
		_ = out.Encode(reply{Error: "out of memory"})
		return
	}
	_ = out.Encode(reply{Ready: true, Backend: device})
	for {
		pcm, err := readRequest(os.Stdin)
		if err != nil {
			return
		}
		if strings.Contains(model, "always-crashes") || device == "gpu" && strings.Contains(model, "run-crashes") {
			os.Exit(9)
		}
		_ = out.Encode(reply{Text: fmt.Sprintf("%d on %s", len(pcm), device)})
	}
}

func TestEngineFallsBackToCPU(t *testing.T) {
	for model, want := range map[string]string{
		"works": "3 on gpu", "load-fails": "3 on cpu", "run-crashes": "3 on cpu",
	} {
		cfg := defaultConfig()
		cfg.Device, cfg.Model, cfg.dir = "gpu", model, t.TempDir()
		e := newEngine(func() Config { return cfg }, io.Discard)
		for range 2 {
			if got, err := e.Transcribe(make([]float32, 3)); err != nil || got != want {
				t.Errorf("%s: got %q, %v; want %q", model, got, err, want)
			}
		}
		e.Unload()
		if got, err := e.Transcribe(make([]float32, 3)); err != nil || got != want {
			t.Errorf("%s after unloading: got %q, %v; want %q", model, got, err, want)
		}
		e.Unload()
	}
}

func TestEngineReportsCrash(t *testing.T) {
	cfg := defaultConfig()
	cfg.Device, cfg.Model, cfg.dir = "gpu", "always-crashes", t.TempDir()
	e := newEngine(func() Config { return cfg }, io.Discard)
	defer e.Unload()
	for range 2 {
		if got, err := e.Transcribe(make([]float32, 3)); err == nil {
			t.Errorf("got %q, want an error", got)
		}
	}
}

func TestEngineAppliesSettings(t *testing.T) {
	cfg := defaultConfig()
	cfg.Device, cfg.Model, cfg.dir = "gpu", "works", t.TempDir()
	e := newEngine(func() Config { return cfg }, io.Discard)
	defer e.Unload()
	for _, device := range []string{"gpu", "cpu", "gpu"} {
		cfg.Device = device
		e.Refresh()
		if got, err := e.Transcribe(make([]float32, 3)); err != nil || got != "3 on "+device {
			t.Errorf("got %q, %v; want it on the %s", got, err, device)
		}
	}
}
