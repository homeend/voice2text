package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The downloaded file is the program and its own installer: started from anywhere but its
// program folder, it offers to install or update.

// place is where an installed app keeps its things, apart from the user's data.
type place struct {
	dir        string
	key        string            // in the registry, for Windows' list of installed apps
	shortcuts  map[string]string // folders by the names that the install window uses
	startupKey string            // in the registry, what the user switched off in the Task Manager
}

func userPlace() (place, error) {
	p := place{key: `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + appName, startupKey: switchedOff, shortcuts: map[string]string{}}
	if trialDir != "" {
		p.dir, p.key, p.startupKey = filepath.Join(trialDir, "program"), p.key+" trial", p.key+" trial"
		for _, name := range []string{"start", "desktop", "startup"} {
			p.shortcuts[name] = filepath.Join(trialDir, name)
			if err := os.MkdirAll(p.shortcuts[name], 0o755); err != nil {
				return p, err
			}
		}
		return p, nil
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_UserProgramFiles, windows.KF_FLAG_CREATE)
	if err != nil {
		return p, err
	}
	p.dir = filepath.Join(programs, appName)
	for name, id := range map[string]*windows.KNOWNFOLDERID{
		"start": windows.FOLDERID_Programs, "desktop": windows.FOLDERID_Desktop, "startup": windows.FOLDERID_Startup,
	} {
		if p.shortcuts[name], err = windows.KnownFolderPath(id, windows.KF_FLAG_CREATE); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (p place) exe() string { return filepath.Join(p.dir, appName+".exe") }

// version is the installed one, or "".
func (p place) version() string {
	if _, err := os.Stat(p.exe()); err != nil {
		return ""
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, p.key, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("DisplayVersion")
	return v
}

// existing lists the shortcuts to any copy of the app in a folder.
func (p place) existing(name string) (paths []string) {
	links, _ := filepath.Glob(filepath.Join(p.shortcuts[name], appName+"*.lnk"))
	for _, link := range links {
		if isApp(shortcutTarget(link)) {
			paths = append(paths, link)
		}
	}
	return paths
}

// isApp also accepts the names that browsers give to later downloads, "voice2text (1).exe".
func isApp(path string) bool {
	ok, _ := filepath.Match(appName+"*.exe", strings.ToLower(filepath.Base(path)))
	return ok
}

// wanted is what the install window suggests: what the user chose before, or the usual.
func (p place) wanted() map[string]bool {
	want := map[string]bool{"start": true, "desktop": true, "startup": false}
	for name := range want {
		if p.version() != "" || len(p.existing(name)) > 0 {
			want[name] = len(p.existing(name)) > 0
		}
	}
	want["startup"] = p.startsWithWindows()
	return want
}

// install puts the program into its folder, over an older one. Stop ends running copies.
func (p place) install(source string, want map[string]bool, stop func() error) error {
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}
	fresh, old := p.exe()+".new", p.exe()+".old"
	defer os.Remove(fresh)
	if !sameFile(source, p.exe()) {
		f, err := os.Open(source)
		if err != nil {
			return err
		}
		defer f.Close()
		// A new file, so it doesn't inherit the mark that makes Windows warn about downloads.
		if err := writeFile(fresh, f); err != nil {
			return err
		}
	}
	if err := stop(); err != nil {
		return err
	}
	if _, err := os.Stat(fresh); err == nil {
		// Even a file that is still in use can be renamed, so an update never stops halfway.
		_ = os.Remove(old)
		if err := rename(p.exe(), old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := rename(fresh, p.exe()); err != nil {
			_ = rename(old, p.exe())
			return err
		}
		_ = os.Remove(old)
	}
	if err := p.startWithWindows(want["startup"]); err != nil {
		return err
	}
	for name, folder := range p.shortcuts {
		if name == "startup" {
			continue
		}
		mine := filepath.Join(folder, appName+".lnk")
		for _, link := range p.existing(name) { // they may start an old copy
			if want[name] && strings.EqualFold(link, mine) {
				continue // replaced below; without a Start menu entry, Windows could forget the pin
			}
			if err := os.Remove(link); err != nil {
				return err
			}
		}
		if want[name] {
			if err := writeShortcut(mine, p.exe(), "Dictate text into any window"); err != nil {
				return err
			}
		}
	}
	return p.register()
}

// rename waits for virus scanners, which can hold on to new files for a moment.
func rename(from, to string) error {
	for try := 0; ; try++ {
		err := os.Rename(from, to)
		if err == nil || errors.Is(err, fs.ErrNotExist) || try == 25 {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// register adds the app to Windows' list of installed apps.
func (p place) register() error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	size := uint32(0)
	if info, err := os.Stat(p.exe()); err == nil {
		size = uint32(info.Size() >> 10)
	}
	var errs []error
	for name, value := range map[string]string{
		"DisplayName": appName, "DisplayVersion": version, "Publisher": "homeend", "DisplayIcon": p.exe(),
		"InstallLocation": p.dir, "URLInfoAbout": "https://github.com/homeend/voice2text",
		"UninstallString": `"` + p.exe() + `" uninstall`, "QuietUninstallString": `"` + p.exe() + `" uninstall --quiet`,
	} {
		errs = append(errs, k.SetStringValue(name, value))
	}
	for name, value := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": size} {
		errs = append(errs, k.SetDWordValue(name, value))
	}
	return errors.Join(errs...)
}

// uninstall removes everything but the program file, which may be running, and the user's data.
func (p place) uninstall() error {
	var errs []error
	for _, link := range p.existing("start") {
		if err := unpin(link); err != nil {
			log.Printf("taskbar: %v", err)
		}
	}
	for name := range p.shortcuts {
		for _, link := range p.existing(name) {
			errs = append(errs, os.Remove(link))
		}
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, p.key); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// removeProgram deletes the program file as soon as this process has ended.
func (p place) removeProgram() error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Dir = os.TempDir() // or its folder would be in use
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW, CmdLine: fmt.Sprintf(
		`cmd.exe /d /c "(for /l %%i in (1,1,30) do @if exist "%[1]s" (del /f /q "%[1]s" & ping -n 2 127.0.0.1 >nul)) & del /f /q "%[1]s.old" & rd "%[2]s""`, p.exe(), p.dir)}
	return cmd.Start()
}

var versionParts = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-(\d+)-g)?`)

// compareVersions returns -1 if a is older than b, and 1 if it is newer.
func compareVersions(a, b string) int {
	parse := func(s string) (numbers []int) {
		if m := versionParts.FindStringSubmatch(s); m != nil {
			for _, part := range m[1:] {
				n, _ := strconv.Atoi(part) // the last one is often missing
				numbers = append(numbers, n)
			}
		}
		return numbers
	}
	return slices.Compare(parse(a), parse(b))
}

// stopRunning ends every other copy of the app, wherever it was started from.
func stopRunning() error {
	if name, err := windows.UTF16PtrFromString(instanceName(quitSignal)); err == nil {
		if h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name); err == nil {
			_ = windows.SetEvent(h)
			windows.CloseHandle(h)
			for begin := time.Now(); len(otherCopies()) > 0 && time.Since(begin) < 8*time.Second; {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	// Versions before 0.1.3 can't be asked to quit.
	for _, id := range otherCopies() {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, id)
		if err != nil {
			continue // it ended by itself
		}
		err = windows.TerminateProcess(h, 1)
		if err == nil {
			_, err = windows.WaitForSingleObject(h, 5000)
		}
		windows.CloseHandle(h)
		if err != nil && slices.Contains(otherCopies(), id) {
			return fmt.Errorf("could not stop the running voice2text: %w", err)
		}
	}
	for _, page := range []string{"settings", "history", "setup"} { // they no longer work
		(&pages{}).closePage(page)
	}
	return nil
}

func otherCopies() (ids []uint32) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	me := windows.GetCurrentProcessId()
	var mySession uint32
	_ = windows.ProcessIdToSessionId(me, &mySession)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &e); err == nil; err = windows.Process32Next(snapshot, &e) {
		var session uint32
		if e.ProcessID != me && isApp(windows.UTF16ToString(e.ExeFile[:])) &&
			windows.ProcessIdToSessionId(e.ProcessID, &session) == nil && session == mySession &&
			(trialDir == "" || strings.HasPrefix(programOf(e.ProcessID), trialDir)) {
			ids = append(ids, e.ProcessID)
		}
	}
	return ids
}

func programOf(id uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(h, 0, &path[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(path[:size])
}

// isInstalled reports whether this is the installed copy.
func isInstalled() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	p, err := userPlace()
	return err == nil && sameFile(exe, p.exe())
}

// startUninstall asks the user and then removes the app, like Windows' list of installed apps.
func startUninstall() error {
	exe, err := os.Executable()
	if err == nil && !startProgram(exe, "uninstall") {
		err = errors.New("could not start it")
	}
	return err
}

// installFirst shows the install window, unless this is the installed copy.
func installFirst() bool {
	source, err := os.Executable()
	if err != nil || version == developmentVersion {
		return false
	}
	p, err := userPlace()
	if err != nil {
		showError(err.Error())
		return false
	}
	if sameFile(source, p.exe()) {
		return false
	}
	if !claimInstaller() {
		return true
	}
	dir := dataDir()
	if logs, err := openLog(dir, "install.log"); err == nil {
		defer logs.Close()
	}
	w := &installWindow{place: p, source: source, stop: stopRunning, start: startProgram, viewers: make(chan int)}
	server := &webServer{routes: w.routes}
	w.pages = &pages{dir: dir, url: server.url}
	server.closePage = w.pages.closePage
	if err := server.start(); err != nil {
		showError(err.Error())
		return true
	}
	w.pages.open("install")
	w.wait()
	return true
}

// claimInstaller returns false if the install window is open already, and brings it to the front.
func claimInstaller() bool {
	name, _ := windows.UTF16PtrFromString(instanceName(" installer"))
	for range 100 {
		h, err := windows.CreateMutex(nil, false, name)
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return true
		}
		windows.CloseHandle(h)
		if h := anyPageWindow("install"); h != 0 {
			procSetForegroundWindow.Call(uintptr(h))
			return false
		}
		time.Sleep(100 * time.Millisecond) // its window is just opening, or was just closed
	}
	return false
}

// installWindow answers the page that installs the app.
type installWindow struct {
	place   place
	source  string
	stop    func() error
	start   func(name string, args ...string) bool
	pages   *pages
	viewers chan int // 1 when a page opens, -1 when it closes
	working sync.Mutex
}

// wait returns when the page is closed and nothing is being installed.
func (w *installWindow) wait() {
	const reload = 2 * time.Second
	viewers := 0
	closed := time.NewTimer(time.Minute) // for the window to open
	for {
		select {
		case n := <-w.viewers:
			if viewers += n; viewers > 0 {
				closed.Stop()
			} else {
				closed.Reset(reload)
			}
		case <-closed.C:
			w.working.Lock()
			return
		}
	}
}

func (w *installWindow) routes(api *http.ServeMux) {
	api.HandleFunc("GET /api/install", func(rw http.ResponseWriter, r *http.Request) {
		installed := w.place.version()
		change := "install"
		if installed != "" {
			change = map[int]string{-1: "update", 0: "same", 1: "older"}[compareVersions(installed, version)]
		}
		_, err := os.Stat(configPath(dataDir()))
		send(rw, map[string]any{"version": version, "installed": installed, "change": change, "folder": w.place.dir,
			"shortcuts": w.place.wanted(), "pin": pinState(), "used": err == nil, "error": ""})
	})
	// This answer never ends, so the connection shows that the page is open.
	api.HandleFunc("GET /api/install/open", func(rw http.ResponseWriter, r *http.Request) {
		if w.viewers == nil {
			return // nobody waits for the page to close
		}
		w.viewers <- 1
		defer func() { w.viewers <- -1 }()
		<-r.Context().Done()
	})
	api.HandleFunc("POST /api/install", func(rw http.ResponseWriter, r *http.Request) {
		want := map[string]bool{}
		err := readJSON(rw, r, &want)
		w.working.Lock()
		defer w.working.Unlock()
		if err == nil {
			want["start"] = want["start"] || want["pin"]
			err = w.place.install(w.source, want, w.stop)
		}
		if err != nil {
			log.Printf("install: %v", err)
			send(rw, map[string]any{"error": err.Error()})
			return
		}
		log.Printf("installed %s", version)
		complete, key := false, ""
		if cfg, err := loadConfig(dataDir()); err == nil {
			complete = newInstaller(allParts(func() Config { return cfg })).Complete()
			key = keyLabels(cfg)[cfg.Hotkey]
		}
		if complete {
			w.start(w.place.exe())
		} else {
			w.start(w.place.exe(), "start") // goes on with the setup in its own window
		}
		go func() {
			if !complete {
				w.leave("setup")
			}
			if want["pin"] { // the installed app has to ask, not the installer
				w.start(w.place.exe(), "pin")
			}
		}()
		send(rw, map[string]any{"error": "", "complete": complete, "start_key": key})
	})
	api.HandleFunc("POST /api/install/run", func(rw http.ResponseWriter, r *http.Request) {
		if len(otherCopies()) == 0 {
			w.start(w.place.exe())
			for begin := time.Now(); !appIsRunning() && time.Since(begin) < 10*time.Second; {
				time.Sleep(100 * time.Millisecond)
			}
		}
		w.start(w.place.exe()) // the running copy shows itself
		go w.leave("history", "setup")
		send(rw, map[string]any{"error": ""})
	})
}

// leave closes the install window when the app shows one of its own.
func (w *installWindow) leave(next ...string) {
	for begin := time.Now(); time.Since(begin) < 20*time.Second; time.Sleep(100 * time.Millisecond) {
		if slices.ContainsFunc(next, w.pages.isOpen) {
			break
		}
	}
	w.pages.closePage("install")
}

// platformCommand installs and uninstalls.
func platformCommand(args []string) (bool, error) {
	if args[0] == "pin" && len(args) == 1 {
		err := pinToTaskbar(2 * time.Minute)
		if err != nil && !errors.Is(err, errNoAnswer) {
			showMessage("Windows did not allow the app to ask for its place on the taskbar.\n\nYou can still do it: find voice2text in the Start menu, right-click it and choose \"Pin to taskbar\".")
		}
		return true, err
	}
	if args[0] != "install" && args[0] != "uninstall" {
		return false, nil
	}
	p, err := userPlace()
	if err != nil {
		return true, err
	}
	options := args[1:]
	quiet := slices.Contains(options, "--quiet")
	data := slices.Contains(options, "--data")
	if args[0] == "install" {
		source, err := os.Executable()
		if err == nil {
			err = p.install(source, p.wanted(), stopRunning)
		}
		if err == nil {
			startProgram(p.exe())
		}
		return true, err
	}
	if !quiet {
		if !ask("Remove voice2text from this computer?") {
			return true, nil
		}
		data = data || ask("Delete your settings, your history and the speech model too?\n\nChoose No to keep them for the next time you install voice2text.")
	}
	err = errors.Join(stopRunning(), p.uninstall())
	if data {
		err = errors.Join(err, removeAll(dataDir()))
	}
	err = errors.Join(err, p.removeProgram())
	switch {
	case quiet:
	case err != nil:
		showError("Not everything could be removed:\n" + err.Error())
	default:
		showMessage("voice2text is removed.")
	}
	return true, err
}

// removeAll waits for Edge, which lets go of its files only after its window has closed.
func removeAll(dir string) error {
	for try := 0; ; try++ {
		err := os.RemoveAll(dir)
		if err == nil || try == 50 {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func messageBox(text string, flags uint32) int32 {
	t, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return 0
	}
	title, _ := windows.UTF16PtrFromString(appName)
	button, _ := windows.MessageBox(0, t, title, flags|windows.MB_SETFOREGROUND)
	return button
}

func ask(question string) bool {
	const yes = 6
	return messageBox(question, windows.MB_ICONQUESTION|windows.MB_YESNO|windows.MB_DEFBUTTON2) == yes
}

func showMessage(text string) { messageBox(text, windows.MB_ICONINFORMATION) }

func showError(text string) { messageBox(text, windows.MB_ICONWARNING) }
