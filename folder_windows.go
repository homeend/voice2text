package main

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// chooseFolder lets the user pick a folder. It returns "" if they cancel.
func chooseFolder(start string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil {
		defer windows.CoUninitialize()
	}
	class := windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	idDialog := windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	// Positions in the function tables of IFileOpenDialog and IShellItem.
	const (
		show, setOptions, getOptions, setFolder, setTitle, getResult = 3, 9, 10, 12, 17, 20
		getDisplayName                                               = 5
	)
	const inProcess, pickFolders, onlyFiles, asPath = 1, 0x20, 0x40, 0x80058000
	var dialog *comObject
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&class)), 0, inProcess, uintptr(unsafe.Pointer(&idDialog)), uintptr(unsafe.Pointer(&dialog)))
	if int32(r) < 0 {
		return "", windows.Errno(r)
	}
	defer dialog.call(comRelease)
	var options uint32
	if err := dialog.call(getOptions, uintptr(unsafe.Pointer(&options))); err != nil {
		return "", err
	}
	if err := dialog.call(setOptions, uintptr(options|pickFolders|onlyFiles)); err != nil {
		return "", err
	}
	_ = dialog.callText(setTitle, "Folder for the history")
	if item, err := shellItem(start); err == nil { // it may not exist yet
		_ = dialog.call(setFolder, uintptr(unsafe.Pointer(item)))
		item.call(comRelease)
	}
	owner := pageWindow("settings") // keeps the dialog in front of it
	if err := dialog.call(show, uintptr(owner)); err != nil {
		if errors.Is(err, windows.Errno(0x800704C7)) { // cancelled
			return "", nil
		}
		return "", err
	}
	var item *comObject
	if err := dialog.call(getResult, uintptr(unsafe.Pointer(&item))); err != nil {
		return "", err
	}
	defer item.call(comRelease)
	var path *uint16
	if err := item.call(getDisplayName, asPath, uintptr(unsafe.Pointer(&path))); err != nil {
		return "", err
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	return windows.UTF16PtrToString(path), nil
}

func shellItem(path string) (*comObject, error) {
	idItem := windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var item *comObject
	r, _, _ := procItemFromPath.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&idItem)), uintptr(unsafe.Pointer(&item)))
	if int32(r) < 0 {
		return nil, windows.Errno(r)
	}
	return item, nil
}
