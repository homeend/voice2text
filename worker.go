package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The engine runs in its own process, because a native library that runs out of memory
// aborts the whole process. Requests are a sample count followed by the samples; replies
// are one JSON object per line.
type reply struct {
	Ready   bool   `json:"ready,omitempty"`
	Backend string `json:"backend,omitempty"`
	Text    string `json:"text,omitempty"`
	Error   string `json:"error,omitempty"`
}

const (
	sampleRate = 16000
	maxSamples = 30 * 60 * sampleRate
	chunkLimit = 30 * sampleRate
)

// These mirror the structs in transcribe.h 0.6.0. openNative checks their sizes.
type loadParams struct {
	size         uint64
	backend      int32
	device       uintptr
	noMmap       bool
	metadataOnly bool
}

type sessionParams struct {
	size     uint64
	nThreads int32
	kvType   int32
	nCtx     int32
}

type runParams struct {
	size                                uint64
	task, timestamps, pnc, itn, diarize int32
	language, targetLanguage            *byte
	keepSpecialTags                     bool
	family                              uintptr
	specKDrafts                         int32
	vocabulary                          uintptr
	nVocabulary                         int32
	prompt, prefix                      *byte
	transcriptStyle                     int32
}

type vadParams struct {
	size                    uint64
	threshold, negThreshold float64
	minSpeechMs             int32
	minSilenceMs            int32
	speechPadMs             int32
	maxSpeechMs             int32
}

type vadResult struct {
	size       uint64
	nProbs     int32
	firstFrame int64
	nSegments  int32
}

type vadSegment struct {
	size       uint64
	start, end int64
}

const (
	backendCPU    = 1
	backendVulkan = 3

	statusInputTooLong     = 17
	statusOutputTruncated  = 18
	statusOutputRepetition = 19
)

type native struct {
	structSize    func(int32) uintptr
	statusString  func(int32) string
	initBackends  func(string) int32
	loadInit      func(*loadParams)
	sessionInit   func(*sessionParams)
	runInit       func(*runParams)
	vadInit       func(*vadParams)
	vadResultInit func(*vadResult)
	vadSegInit    func(*vadSegment)
	loadModel     func(string, *loadParams, *uintptr) int32
	modelBackend  func(uintptr) string
	newSession    func(uintptr, *sessionParams, *uintptr) int32
	run           func(uintptr, *float32, int32, *runParams) int32
	fullText      func(uintptr) string
	newVad        func(uintptr, uintptr, *uintptr) int32
	vadRun        func(uintptr, *float32, int32, *vadParams) int32
	vadGetResult  func(uintptr, *vadResult) int32
	vadGetSegment func(uintptr, int32, *vadSegment) int32
}

func openNative(dir string) (*native, error) {
	lib, err := openLibrary(dir)
	if err != nil {
		return nil, fmt.Errorf("speech engine in %s: %w", dir, err)
	}
	n := &native{}
	for name, fn := range map[string]any{
		"transcribe_abi_struct_size":        &n.structSize,
		"transcribe_status_string":          &n.statusString,
		"transcribe_init_backends":          &n.initBackends,
		"transcribe_model_load_params_init": &n.loadInit,
		"transcribe_session_params_init":    &n.sessionInit,
		"transcribe_run_params_init":        &n.runInit,
		"transcribe_vad_params_init":        &n.vadInit,
		"transcribe_vad_result_init":        &n.vadResultInit,
		"transcribe_vad_segment_init":       &n.vadSegInit,
		"transcribe_model_load_file":        &n.loadModel,
		"transcribe_model_backend":          &n.modelBackend,
		"transcribe_session_init":           &n.newSession,
		"transcribe_run":                    &n.run,
		"transcribe_full_text":              &n.fullText,
		"transcribe_vad_session_init":       &n.newVad,
		"transcribe_vad_run":                &n.vadRun,
		"transcribe_vad_get_result":         &n.vadGetResult,
		"transcribe_vad_get_segment":        &n.vadGetSegment,
	} {
		purego.RegisterLibFunc(fn, lib, name)
	}
	// Indexes are transcribe_abi_struct values. A mismatch would corrupt memory.
	for id, size := range map[int32]uintptr{
		0: unsafe.Sizeof(loadParams{}), 1: unsafe.Sizeof(sessionParams{}), 2: unsafe.Sizeof(runParams{}),
		26: unsafe.Sizeof(vadParams{}), 27: unsafe.Sizeof(vadResult{}), 28: unsafe.Sizeof(vadSegment{}),
	} {
		if got := n.structSize(id); got != size {
			return nil, fmt.Errorf("speech engine version mismatch: struct %d is %d bytes, expected %d", id, got, size)
		}
	}
	return n, n.check("start", n.initBackends(dir))
}

func (n *native) check(what string, status int32) error {
	if status == 0 {
		return nil
	}
	return fmt.Errorf("%s: %s", what, n.statusString(status))
}

func (n *native) load(path string, backend int32) (uintptr, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	var p loadParams
	n.loadInit(&p)
	p.backend = backend
	var model uintptr
	return model, n.check("load "+filepath.Base(path), n.loadModel(path, &p, &model))
}

type transcriber struct {
	*native
	session  uintptr
	vad      uintptr
	language *byte
}

// runWorker serves requests until the parent closes stdin.
// args: engine folder, model, VAD model, "gpu" or "cpu", language.
func runWorker(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 5 {
		return errors.New("worker needs 5 arguments")
	}
	replies := json.NewEncoder(out)
	t, backend, err := newTranscriber(args[0], args[1], args[2], args[3], args[4])
	if err != nil {
		return errors.Join(err, replies.Encode(reply{Error: err.Error()}))
	}
	if err := replies.Encode(reply{Ready: true, Backend: backend}); err != nil {
		return err
	}
	r := bufio.NewReaderSize(in, 1<<16)
	for {
		pcm, err := readRequest(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		res := reply{}
		if res.Text, err = t.transcribe(pcm); err != nil {
			res.Error = err.Error()
		}
		if err := replies.Encode(res); err != nil {
			return err
		}
	}
}

func writeRequest(w io.Writer, pcm []float32) error {
	if err := binary.Write(w, binary.LittleEndian, uint32(len(pcm))); err != nil {
		return err
	}
	return binary.Write(w, binary.LittleEndian, pcm)
}

func readRequest(r io.Reader) ([]float32, error) {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return nil, err
	}
	if count > maxSamples {
		return nil, fmt.Errorf("recording of %d samples is too long", count)
	}
	pcm := make([]float32, count)
	return pcm, binary.Read(r, binary.LittleEndian, pcm)
}

func newTranscriber(dir, modelPath, vadPath, device, language string) (*transcriber, string, error) {
	n, err := openNative(dir)
	if err != nil {
		return nil, "", err
	}
	backend := int32(backendCPU)
	if device == "gpu" {
		backend = backendVulkan
	}
	model, err := n.load(modelPath, backend)
	if err != nil {
		return nil, "", err
	}
	vadHandle, err := n.load(vadPath, backendCPU)
	if err != nil {
		return nil, "", err
	}
	t := &transcriber{native: n}
	var sp sessionParams
	n.sessionInit(&sp)
	// One thread per core slows down badly when the machine is busy, so use half.
	sp.nThreads = int32(max(2, runtime.NumCPU()/2))
	if err := n.check("open session", n.newSession(model, &sp, &t.session)); err != nil {
		return nil, "", err
	}
	if err := n.check("open VAD session", n.newVad(vadHandle, 0, &t.vad)); err != nil {
		return nil, "", err
	}
	if language != "auto" && language != "" {
		t.language = &append([]byte(language), 0)[0]
	}
	return t, n.modelBackend(model), nil
}

func (t *transcriber) transcribe(pcm []float32) (string, error) {
	if len(pcm) == 0 {
		return "", nil
	}
	speech, err := t.findSpeech(pcm)
	if err != nil {
		// Silence detection is a refinement: without it, transcribe everything.
		fmt.Fprintln(os.Stderr, "worker:", err)
		speech = []span{{0, len(pcm)}}
	}
	var texts []string
	for _, group := range groupSpans(speech, chunkLimit) {
		var chunk []float32
		for _, s := range group {
			chunk = append(chunk, pcm[s.start:s.end]...)
		}
		text, err := t.runChunk(chunk)
		if err != nil {
			return "", err
		}
		if text = strings.TrimSpace(text); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " "), nil
}

// findSpeech returns the parts with speech. Models invent text for silence.
func (t *transcriber) findSpeech(pcm []float32) ([]span, error) {
	var p vadParams
	t.vadInit(&p)
	p.minSpeechMs = 100 // keeps short words such as "no"
	p.minSilenceMs = 1000
	p.speechPadMs = 300
	p.maxSpeechMs = chunkLimit / sampleRate * 1000
	if err := t.check("find speech", t.vadRun(t.vad, &pcm[0], int32(len(pcm)), &p)); err != nil {
		return nil, err
	}
	var result vadResult
	t.vadResultInit(&result)
	if err := t.check("find speech", t.vadGetResult(t.vad, &result)); err != nil {
		return nil, err
	}
	spans := make([]span, 0, result.nSegments)
	for i := range result.nSegments {
		var s vadSegment
		t.vadSegInit(&s)
		if err := t.check("find speech", t.vadGetSegment(t.vad, i, &s)); err != nil {
			return nil, err
		}
		spans = append(spans, span{int(s.start), int(s.end)})
	}
	return spans, nil
}

// runChunk splits a chunk in half when the model couldn't get through it.
func (t *transcriber) runChunk(pcm []float32) (string, error) {
	var p runParams
	t.runInit(&p)
	p.timestamps = 0
	p.language = t.language
	status := t.run(t.session, &pcm[0], int32(len(pcm)), &p)
	switch status {
	case statusInputTooLong, statusOutputTruncated, statusOutputRepetition:
		if len(pcm) < 2*sampleRate {
			return t.fullText(t.session), nil
		}
		first, err := t.runChunk(pcm[:len(pcm)/2])
		if err != nil {
			return "", err
		}
		second, err := t.runChunk(pcm[len(pcm)/2:])
		return strings.TrimSpace(first) + " " + strings.TrimSpace(second), err
	}
	return t.fullText(t.session), t.check("transcribe", status)
}

type span struct{ start, end int }

// groupSpans packs speech into chunks of about limit samples, cutting only spans that are
// far too long on their own. VAD already splits long speech at pauses.
func groupSpans(spans []span, limit int) [][]span {
	var groups [][]span
	size := 0
	add := func(s span) {
		length := s.end - s.start
		if length <= 0 {
			return
		}
		if len(groups) == 0 || size+length > limit {
			groups = append(groups, nil)
			size = 0
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], s)
		size += length
	}
	for _, s := range spans {
		for s.end-s.start > limit+limit/6 {
			add(span{s.start, s.start + limit})
			s.start += limit
		}
		add(s)
	}
	return groups
}
