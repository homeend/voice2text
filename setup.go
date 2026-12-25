package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The speech engine is part of the program: build.ps1 puts its archive into the bundle
// folder, which is embedded. Everything else a new computer lacks is a part that the setup
// window installs.

const engineArchive = "engine.tar.gz"

// engineDir unpacks the engine the first time and returns its folder.
var engineDir = sync.OnceValues(func() (string, error) {
	if dir := os.Getenv("VOICE2TEXT_ENGINE"); dir != "" {
		return dir, nil
	}
	files, err := fs.Sub(bundle, bundleDir)
	if err != nil {
		return "", err
	}
	return unpackEngine(files, dataDir())
})

// unpackEngine writes the engine into a folder named after its contents, so that a new
// version of the program never uses the files of an old one.
func unpackEngine(files fs.FS, parent string) (string, error) {
	hash := sha256.New()
	var extras []string // files that go next to the engine
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == ".gitkeep" {
			return err
		}
		if name != engineArchive {
			extras = append(extras, name)
		}
		f, err := files.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(hash, f)
		return err
	})
	if err != nil {
		return "", err
	}
	archive, err := files.Open(engineArchive)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("this program was built without the speech engine; build it with build.ps1")
	}
	if err != nil {
		return "", err
	}
	defer archive.Close()
	target := filepath.Join(parent, "engine-"+hex.EncodeToString(hash.Sum(nil))[:12])
	if _, err := os.Stat(target); err == nil {
		return target, nil
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	// Old versions, and folders left half unpacked.
	old, _ := filepath.Glob(filepath.Join(parent, "engine-*"))
	unfinished, err := os.MkdirTemp(parent, "engine-new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(unfinished)
	if err := unpackTar(archive, unfinished); err != nil {
		return "", fmt.Errorf("unpack the speech engine: %w", err)
	}
	for _, name := range extras {
		f, err := files.Open(name)
		if err != nil {
			return "", err
		}
		err = writeFile(filepath.Join(unfinished, name), f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	// A virus scanner can hold on to new files for a moment.
	for try := 0; ; try++ {
		if err = os.Rename(unfinished, target); err == nil {
			break
		}
		if try == 25 {
			return "", err
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, dir := range old {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("old speech engine: %v", err)
		}
	}
	return target, nil
}

// unpackTar unpacks a .tar.gz without its top folder.
func unpackTar(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		_, name, _ := strings.Cut(h.Name, "/")
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unexpected file %q", h.Name)
		}
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(name)), t); err != nil {
			return err
		}
	}
}

func writeFile(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

// download is a file with known contents.
type download struct {
	file, url string
	size      int64
	sha256    string
}

const models = "https://huggingface.co/handy-computer/"

var speechDownload = download{
	defaultModel, models + "cohere-transcribe-2.0-gguf/resolve/c5ee570b152bafdede71a08da15a10526d889209/" + defaultModel,
	2352361856, "5541edf296d1c2eac72aa299d653ad750dc1161c8986e1a3df560c3f1507d9ca",
}

var vadDownload = download{
	vadModel, models + "silero-vad-v6.2-gguf/resolve/97bbd75179f535e4708bccdf61e9278b8b60dfc7/" + vadModel,
	1241056, "0d871a800c420fdd5d1b17a3aea4296d1c39608f0ff4a9295eb76457eb1c88e6",
}

func (d download) present(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, d.file))
	return err == nil && info.Size() == d.size
}

func (d download) matches(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() != d.size {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, f)
	return err == nil && hex.EncodeToString(hash.Sum(nil)) == d.sha256
}

// get puts the file into dir. A download that was interrupted continues where it stopped.
func (d download) get(ctx context.Context, dir, existing string, progress func(int64)) error {
	if d.present(dir) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(dir, d.file)
	if d.matches(existing) {
		log.Printf("using %s", existing)
		_ = os.Remove(target)
		if os.Link(existing, target) == nil { // takes no extra space
			return nil
		}
		f, err := os.Open(existing)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeFile(target, f)
	}
	part := target + ".part"
	for failures := 0; ; {
		gained, err := d.resume(ctx, part, progress)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return errStopped
		}
		log.Printf("download %s: %v", d.file, err)
		if gained > 0 {
			failures = 0
		} else if failures++; failures == 5 {
			return fmt.Errorf("the download stopped: %w", err)
		}
		select {
		case <-ctx.Done():
			return errStopped
		case <-time.After(time.Duration(failures) * time.Second):
		}
	}
	if !d.matches(part) {
		_ = os.Remove(part)
		return errors.New("the download was damaged; try again")
	}
	return os.Rename(part, target)
}

const downloadStall = 30 * time.Second

var errStopped = errors.New("stopped by the user")

// resume downloads what is missing at the end of a file, and returns how much it got.
func (d download) resume(stop context.Context, part string, progress func(int64)) (gained int64, err error) {
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	at, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	restart := func() error {
		at = 0
		if err := f.Truncate(0); err != nil {
			return err
		}
		_, err := f.Seek(0, io.SeekStart)
		return err
	}
	if at > d.size {
		if err := restart(); err != nil {
			return 0, err
		}
	}
	progress(at)
	if at == d.size {
		return 0, nil
	}
	ctx, cancel := context.WithCancelCause(stop)
	defer cancel(nil)
	stall := time.AfterFunc(downloadStall, func() { cancel(errors.New("no answer from the server")) })
	defer stall.Stop()
	defer func() {
		if err != nil && context.Cause(ctx) != nil {
			err = context.Cause(ctx)
		}
	}()
	r, err := http.NewRequestWithContext(ctx, "GET", d.url, nil)
	if err != nil {
		return 0, err
	}
	if at > 0 {
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", at))
	}
	answer, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, err
	}
	defer answer.Body.Close()
	switch answer.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK: // the server starts from the beginning
		if err := restart(); err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("the server answered %s", answer.Status)
	}
	buf := make([]byte, 1<<18)
	for at < d.size {
		n, err := answer.Body.Read(buf[:min(int64(len(buf)), d.size-at)])
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return gained, err
			}
			at, gained = at+int64(n), gained+int64(n)
			progress(at)
			stall.Reset(downloadStall)
		}
		if err != nil && at < d.size {
			return gained, err
		}
	}
	return gained, nil
}

// part is something the app needs that a new computer may lack.
type part struct {
	name, hint string
	essential  bool  // nothing can be transcribed without it
	size, done int64 // done is what an earlier download left
	missing    func() bool
	install    func(ctx context.Context, progress func(int64)) error
}

type partStatus struct {
	Name  string `json:"name"`
	Hint  string `json:"hint"`
	State string `json:"state"` // "missing", "working", "done" or "failed"
	Done  int64  `json:"done"`
	Size  int64  `json:"size"`
	Error string `json:"error"`
}

// installer gets the missing parts.
type installer struct {
	parts    []part
	finished func() // called after each run that the user didn't stop
	stopFile string // remembers that the user stopped, or ""

	mu      sync.Mutex
	status  []partStatus // only parts that were missing at the start
	running bool
	stop    context.CancelFunc
}

func newInstaller(all []part) *installer {
	s := &installer{finished: func() {}}
	for _, p := range all {
		if p.missing() {
			s.parts = append(s.parts, p)
			s.status = append(s.status, partStatus{Name: p.name, Hint: p.hint, State: "missing", Size: p.size, Done: p.done})
		}
	}
	return s
}

// modelPart downloads the speech model and the small one that finds speech.
func modelPart(cfg func() Config) part {
	needed := func() (list []download, size int64) {
		all := []download{vadDownload}
		if cfg().Model == defaultModel { // another one is the user's own file
			all = append(all, speechDownload)
		}
		for _, d := range all {
			if !d.present(modelDir(cfg().dir)) {
				list, size = append(list, d), size+d.size
			}
		}
		return list, size
	}
	list, size := needed()
	done := int64(0)
	for _, d := range list {
		if info, err := os.Stat(filepath.Join(modelDir(cfg().dir), d.file+".part")); err == nil {
			done += info.Size()
		}
	}
	return part{
		name: "Speech model", hint: "A download of " + megabytes(size) + ". It turns your voice into text on this computer.",
		essential: true, size: size, done: done,
		missing: func() bool { list, _ := needed(); return len(list) > 0 },
		install: func(ctx context.Context, progress func(int64)) error {
			list, size := needed()
			finished := int64(0)
			for _, d := range list {
				existing := ""
				if home, err := os.UserHomeDir(); err == nil { // T3 Code uses the same files
					existing = filepath.Join(home, ".t3", "userdata", "speech", "models", d.file)
				}
				if err := d.get(ctx, modelDir(cfg().dir), existing, func(n int64) { progress(finished + n) }); err != nil {
					return err
				}
				finished += d.size
				progress(min(finished, size))
			}
			return nil
		},
	}
}

func megabytes(n int64) string {
	if n >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	}
	return fmt.Sprintf("%.0f MB", float64(n)/1e6)
}

// interrupted reports whether only a model is missing that the app was downloading before,
// until something other than the user stopped it.
func (s *installer) interrupted() bool {
	_, err := os.Stat(s.stopFile)
	return len(s.parts) == 1 && s.parts[0].done > 0 && err != nil
}

// Ready reports whether speech can be transcribed.
func (s *installer) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.parts {
		if p.essential && s.status[i].State != "done" {
			return false
		}
	}
	return true
}

// Complete reports whether nothing is missing.
func (s *installer) Complete() bool {
	parts, _ := s.Status()
	for _, p := range parts {
		if p.State != "done" {
			return false
		}
	}
	return true
}

func (s *installer) Status() (parts []partStatus, running bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]partStatus{}, s.status...), s.running
}

// Start installs in the background, unless that is already happening.
func (s *installer) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		s.running = true
		_ = os.Remove(s.stopFile)
		ctx, stop := context.WithCancel(context.Background())
		s.stop = stop
		go s.run(ctx)
	}
}

// Stop ends a download. What it got so far stays, for the next time.
func (s *installer) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return
	}
	s.stop()
	if s.stopFile != "" {
		if err := os.WriteFile(s.stopFile, nil, 0o644); err != nil {
			log.Printf("setup: %v", err)
		}
	}
}

func (s *installer) run(ctx context.Context) {
	set := func(i int, change func(*partStatus)) {
		s.mu.Lock()
		defer s.mu.Unlock()
		change(&s.status[i])
	}
	parts, _ := s.Status()
	for i, p := range parts {
		if p.State == "done" || ctx.Err() != nil {
			continue
		}
		set(i, func(p *partStatus) { p.State, p.Error = "working", "" })
		err := s.parts[i].install(ctx, func(n int64) { set(i, func(p *partStatus) { p.Done = n }) })
		set(i, func(p *partStatus) {
			p.State = "done"
			if errors.Is(err, errStopped) {
				p.State = "missing"
			} else if err != nil {
				p.State, p.Error = "failed", err.Error()
				log.Printf("setup, %s: %v", p.Name, err)
			}
		})
	}
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
	if ctx.Err() == nil || s.Complete() {
		s.finished()
	}
	s.stop()
}

// setupInTerminal does the whole setup without a window.
func setupInTerminal(cfg Config, out io.Writer) error {
	fmt.Fprintln(out, "Speech engine")
	if _, err := engineDir(); err != nil {
		return err
	}
	var errs []error
	for _, p := range allParts(func() Config { return cfg }) {
		if !p.missing() {
			fmt.Fprintf(out, "%s: ready\n", p.name)
			continue
		}
		fmt.Fprintf(out, "%s: %s\n", p.name, p.hint)
		shown := time.Now()
		err := p.install(context.Background(), func(n int64) {
			if p.size > 0 && time.Since(shown) > 5*time.Second {
				shown = time.Now()
				fmt.Fprintf(out, "  %d%%\n", n*100/p.size)
			}
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.name, err))
			continue
		}
		fmt.Fprintf(out, "%s: ready\n", p.name)
	}
	return errors.Join(errs...)
}

func allParts(cfg func() Config) []part { return append(systemParts(), modelPart(cfg)) }
