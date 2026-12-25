package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

var (
	classShellLink = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	idShellLink    = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	idPersistFile  = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// comObject is a Windows COM object: a pointer to its table of functions.
type comObject struct{ functions *[32]uintptr }

// Positions in the function tables of IUnknown, IShellLinkW and IPersistFile.
const (
	comQuery, comRelease                        = 0, 2
	linkGetPath, linkSetDescription, linkSetDir = 3, 7, 9
	linkSetPath                                 = 20
	fileLoad, fileSave                          = 5, 6
)

func (o *comObject) call(function int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.functions[function], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return windows.Errno(r)
	}
	return nil
}

// withShortcut calls f with a new shell link and the interface that loads and saves it.
func withShortcut(f func(link, file *comObject) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// An error only means that this thread is set up in another way, which works too.
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil {
		defer windows.CoUninitialize()
	}
	const inProcess = 1
	var link, file *comObject
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&classShellLink)), 0, inProcess,
		uintptr(unsafe.Pointer(&idShellLink)), uintptr(unsafe.Pointer(&link)))
	if int32(r) < 0 {
		return windows.Errno(r)
	}
	defer link.call(comRelease)
	if err := link.call(comQuery, uintptr(unsafe.Pointer(&idPersistFile)), uintptr(unsafe.Pointer(&file))); err != nil {
		return err
	}
	defer file.call(comRelease)
	return f(link, file)
}

func writeShortcut(path, target, description string) error {
	err := withShortcut(func(link, file *comObject) error {
		if err := link.callText(linkSetPath, target); err != nil {
			return err
		}
		if err := link.callText(linkSetDescription, description); err != nil {
			return err
		}
		if err := link.callText(linkSetDir, filepath.Dir(target)); err != nil {
			return err
		}
		return file.callText(fileSave, path, 1)
	})
	if err != nil {
		return fmt.Errorf("shortcut %s: %w", path, err)
	}
	return nil
}

// callText calls a function whose first argument is a text.
func (o *comObject) callText(function int, text string, more ...uintptr) error {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	err = o.call(function, append([]uintptr{uintptr(unsafe.Pointer(p))}, more...)...)
	runtime.KeepAlive(p)
	return err
}

// shortcutTarget returns the program that a shortcut starts, or "".
func shortcutTarget(path string) string {
	target := make([]uint16, windows.MAX_LONG_PATH)
	err := withShortcut(func(link, file *comObject) error {
		if err := file.callText(fileLoad, path, 0); err != nil {
			return err
		}
		return link.call(linkGetPath, uintptr(unsafe.Pointer(&target[0])), uintptr(len(target)), 0, 0)
	})
	if err != nil {
		return ""
	}
	return windows.UTF16ToString(target)
}
