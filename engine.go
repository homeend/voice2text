package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// gpuMemoryNeeded is the memory Windows must still be able to hand out before "auto" picks
// the GPU. The Cohere model takes about 3.5 GB there, but under 1 GB on the CPU, where the
// model file is mapped instead of copied.
const gpuMemoryNeeded = 6 << 30

const (
	loadTimeout       = 2 * time.Minute
	transcribeTimeout = 5 * time.Minute
)

// engine owns the worker process: it starts it on demand, replaces it after a crash, and
// stops it when idle.
type engine struct {
	cfg    func() Config
	logs   io.Writer
	mu     sync.Mutex
	worker *workerProc
	idle   *time.Timer
}

type workerProc struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	replies chan reply // closed when the process ends
	device  string     // where it was started, which a fallback can change
	source  modelSource
}

// modelSource is the settings that need a new worker when they change.
type modelSource struct{ path, vad, language, device string }

func sourceOf(cfg Config) modelSource {
	return modelSource{cfg.modelPath(), cfg.vadPath(), cfg.Language, cfg.Device}
}

func newEngine(cfg func() Config, logs io.Writer) *engine { return &engine{cfg: cfg, logs: logs} }

// Preload starts the worker so the model is ready by the time recording ends.
func (e *engine) Preload() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.start("")
}

// Refresh applies changed settings to a loaded model.
func (e *engine) Refresh() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.worker == nil {
		return
	}
	if err := e.start(""); err != nil {
		log.Printf("apply settings: %v", err)
	}
}

func (e *engine) Transcribe(pcm []float32) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.start(""); err != nil {
		return "", err
	}
	text, err := e.request(pcm)
	if err != nil && e.worker.device == "gpu" {
		log.Printf("GPU transcription failed, retrying on the CPU: %v", err)
		e.stop()
		if err := e.start("cpu"); err != nil {
			return "", err
		}
		text, err = e.request(pcm)
	}
	if err != nil {
		e.stop()
	}
	return text, err
}

func (e *engine) Unload() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stop()
}

func (e *engine) pickDevice() string {
	if device := e.cfg().Device; device != "auto" {
		return device
	}
	if free := availableMemory(); free < gpuMemoryNeeded {
		log.Printf("using the CPU: only %.1f GB of memory left to allocate", float64(free)/(1<<30))
		return "cpu"
	}
	return "gpu"
}

// start makes sure a worker with the current settings is running. It keeps its device.
// Without a device, the settings decide.
func (e *engine) start(device string) error {
	e.keepAlive()
	if e.worker != nil && e.worker.source != sourceOf(e.cfg()) {
		e.stop()
		e.keepAlive()
	}
	if e.worker != nil {
		select {
		case r, open := <-e.worker.replies:
			log.Printf("speech engine stopped while idle (open=%v, %q)", open, r.Error)
			e.stop()
		default:
			return nil
		}
	}
	if device == "" {
		device = e.pickDevice()
	}
	err := e.launch(device)
	if err != nil && device == "gpu" {
		log.Printf("GPU start failed, using the CPU: %v", err)
		err = e.launch("cpu")
	}
	return err
}

func (e *engine) launch(device string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	begin := time.Now()
	src := sourceOf(e.cfg())
	cmd := exec.Command(exe, "worker", engineDir(exe), src.path, src.vad, device, src.language)
	cmd.Stderr = e.logs
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	w := &workerProc{cmd: cmd, in: in, replies: make(chan reply, 1), device: device, source: src}
	go w.readReplies(out)
	e.worker = w
	r, err := w.wait(loadTimeout)
	if err != nil {
		e.stop()
		return err
	}
	log.Printf("model ready on %s in %d ms", r.Backend, time.Since(begin).Milliseconds())
	return nil
}

func engineDir(exe string) string {
	if dir := os.Getenv("VOICE2TEXT_ENGINE"); dir != "" {
		return dir
	}
	return filepath.Join(filepath.Dir(exe), "engine")
}

func (w *workerProc) readReplies(out io.Reader) {
	defer close(w.replies)
	dec := json.NewDecoder(bufio.NewReader(out))
	for {
		var r reply
		if err := dec.Decode(&r); err != nil {
			return
		}
		w.replies <- r
	}
}

func (w *workerProc) wait(timeout time.Duration) (reply, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r, open := <-w.replies:
		if !open {
			return r, errors.New("the speech engine crashed; see the log")
		}
		if r.Error != "" {
			return r, errors.New(r.Error)
		}
		return r, nil
	case <-timer.C:
		return reply{}, fmt.Errorf("the speech engine did not answer within %v", timeout)
	}
}

func (e *engine) request(pcm []float32) (string, error) {
	defer e.keepAlive()
	begin := time.Now()
	if err := writeRequest(e.worker.in, pcm); err != nil {
		return "", err
	}
	r, err := e.worker.wait(transcribeTimeout)
	if err == nil {
		log.Printf("transcribed %.1f s on the %s in %d ms",
			float64(len(pcm))/sampleRate, e.worker.device, time.Since(begin).Milliseconds())
	}
	return r.Text, err
}

// keepAlive restarts the idle countdown.
func (e *engine) keepAlive() {
	if e.idle != nil {
		e.idle.Stop()
	}
	minutes := e.cfg().UnloadAfterMinutes
	if minutes == 0 {
		return
	}
	e.idle = time.AfterFunc(time.Duration(minutes)*time.Minute, func() {
		log.Print("idle, unloading the model")
		e.Unload()
	})
}

func (e *engine) stop() {
	if e.idle != nil {
		e.idle.Stop()
	}
	if e.worker == nil {
		return
	}
	w := e.worker
	e.worker = nil
	_ = w.cmd.Process.Kill()
	for range w.replies { // let the reader finish before Wait closes its pipe
	}
	_ = w.cmd.Wait()
}
