package main

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Positions in the function tables of IMMDeviceEnumerator, IMMDevice and IAudioEndpointVolume.
const (
	soundDefault, soundByID = 4, 5
	deviceActivate          = 3
	deviceID                = 5
	volumeSetMute           = 14
	volumeGetMute           = 15
)

// withOutput calls f with the volume control of a device, or of the one in use if the id is "".
func withOutput(id string, f func(id string, volume *comObject) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil {
		defer windows.CoUninitialize()
	}
	class := windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	idDevices := windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	idVolume := windows.GUID{Data1: 0x5CDF2C82, Data2: 0x841E, Data3: 0x4546, Data4: [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
	const inProcess, playback, multimedia = 1, 0, 1
	var devices, device, volume *comObject
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&class)), 0, inProcess, uintptr(unsafe.Pointer(&idDevices)), uintptr(unsafe.Pointer(&devices)))
	if int32(r) < 0 {
		return windows.Errno(r)
	}
	defer devices.call(comRelease)
	var err error
	if id == "" {
		err = devices.call(soundDefault, playback, multimedia, uintptr(unsafe.Pointer(&device)))
	} else {
		err = devices.callText(soundByID, id, uintptr(unsafe.Pointer(&device)))
	}
	if err != nil {
		return err
	}
	defer device.call(comRelease)
	var name *uint16
	if err := device.call(deviceID, uintptr(unsafe.Pointer(&name))); err != nil {
		return err
	}
	id = windows.UTF16PtrToString(name)
	windows.CoTaskMemFree(unsafe.Pointer(name))
	if err := device.call(deviceActivate, uintptr(unsafe.Pointer(&idVolume)), inProcess, 0, uintptr(unsafe.Pointer(&volume))); err != nil {
		return err
	}
	defer volume.call(comRelease)
	return f(id, volume)
}

// defaultOutput tells which speakers are in use, and whether they are muted.
func defaultOutput() (id string, muted bool, err error) {
	err = withOutput("", func(name string, volume *comObject) error {
		var yes int32
		id = name
		err := volume.call(volumeGetMute, uintptr(unsafe.Pointer(&yes)))
		muted = yes != 0
		return err
	})
	return id, muted, err
}

func setMuted(id string, muted bool) error {
	return withOutput(id, func(_ string, volume *comObject) error {
		on := uintptr(0)
		if muted {
			on = 1
		}
		return volume.call(volumeSetMute, on, 0)
	})
}
