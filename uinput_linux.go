package main

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// uinputSetup is struct uinput_setup from linux/uinput.h.
type uinputSetup struct {
	bus, vendor, product, version uint16
	name                          [80]byte
	maxEffects                    uint32
}

func ioctlSetup(fd int, s *uinputSetup) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uiDevSetup, uintptr(unsafe.Pointer(s))); errno != 0 {
		return errno
	}
	return nil
}
