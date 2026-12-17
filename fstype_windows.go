//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// fsType: Dateisystem des Laufwerks, auf dem path liegt („NTFS“, „exFAT“, „FAT32“ …), "" = unbekannt.
func fsType(path string) string {
	root, err := volumeRoot(path)
	if err != nil {
		return ""
	}
	rp, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return ""
	}
	name := make([]uint16, 64)
	if r, _, _ := procGetVolumeInformationW.Call(uintptr(unsafe.Pointer(rp)), 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(name)
}
