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
	classShellLink  = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	idShellLink     = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	idPropertyStore = windows.GUID{Data1: 0x886D8EEB, Data2: 0x8CF2, Data3: 0x4446, Data4: [8]byte{0x8D, 0x02, 0xCD, 0xBA, 0x1D, 0xBD, 0xCF, 0x99}}
	idPersistFile   = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// comObject is a Windows COM object: a pointer to its table of functions.
type comObject struct{ functions *[32]uintptr }

// Positions in the function tables of IUnknown, IShellLinkW, IPersistFile and IPropertyStore.
const (
	comQuery, comRelease                        = 0, 2
	linkGetPath, linkSetDescription, linkSetDir = 3, 7, 9
	linkSetPath                                 = 20
	fileLoad, fileSave                          = 5, 6
	storeSetValue, storeCommit                  = 6, 7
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
		if err := link.setAppID(); err != nil {
			return err
		}
		return file.callText(fileSave, path, 1)
	})
	if err != nil {
		return fmt.Errorf("shortcut %s: %w", path, err)
	}
	return nil
}

// appID ties the program and its shortcuts together for Windows, which needs that for pinning.
func appID() string {
	if trialDir != "" {
		return "homeend.voice2text.trial"
	}
	return "homeend.voice2text"
}

// setAppID sets the property System.AppUserModel.ID of a shortcut.
func (o *comObject) setAppID() error {
	key := struct {
		group windows.GUID
		id    uint32
	}{windows.GUID{Data1: 0x9F4C2855, Data2: 0x9F79, Data3: 0x4B39, Data4: [8]byte{0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3}}, 5}
	text, err := windows.UTF16PtrFromString(appID())
	if err != nil {
		return err
	}
	const isText = 31
	value := struct {
		kind uint16
		_    [3]uint16
		text *uint16
		_    uintptr
	}{kind: isText, text: text}
	var store *comObject
	if err := o.call(comQuery, uintptr(unsafe.Pointer(&idPropertyStore)), uintptr(unsafe.Pointer(&store))); err != nil {
		return err
	}
	defer store.call(comRelease)
	if err := store.call(storeSetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value))); err != nil {
		return err
	}
	return store.call(storeCommit)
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
