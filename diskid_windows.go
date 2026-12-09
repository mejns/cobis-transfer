//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	procGetVolumeInformationW = kernel32.NewProc("GetVolumeInformationW")
	procGetVolumePathNameW    = kernel32.NewProc("GetVolumePathNameW")
	procGetDriveTypeW         = kernel32.NewProc("GetDriveTypeW")
)

// volumeRoot: Stammordner des Volumes, auf dem p liegt (auch bei als Ordner
// eingehängten Platten), z. B. „E:\“.
func volumeRoot(p string) (string, error) {
	in, err := syscall.UTF16PtrFromString(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 1024)
	if r, _, e := procGetVolumePathNameW.Call(uintptr(unsafe.Pointer(in)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		vol := filepath.VolumeName(filepath.Clean(p))
		if vol == "" {
			return "", e
		}
		return vol + `\`, nil
	}
	return syscall.UTF16ToString(buf), nil
}

// volumeSerial: Volume-Seriennummer des Laufwerks, auf dem p liegt (z. B. „1A2B-3C4D“).
func volumeSerial(p string) (string, error) {
	root, err := volumeRoot(p)
	if err != nil {
		return "", err
	}
	rp, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return "", err
	}
	var serial uint32
	r, _, e := procGetVolumeInformationW.Call(uintptr(unsafe.Pointer(rp)), 0, 0,
		uintptr(unsafe.Pointer(&serial)), 0, 0, 0, 0)
	if r == 0 {
		return "", e
	}
	if serial == 0 {
		return "", fmt.Errorf("keine Seriennummer")
	}
	return fmt.Sprintf("%04X-%04X", serial>>16, serial&0xFFFF), nil
}

// archiveRoots: nur Wechsel- und feste Laufwerke (keine Netzlaufwerke, keine leeren
// Kartenleser abfragen).
func archiveRoots() []string {
	var out []string
	for _, r := range roots() {
		p, _ := syscall.UTF16PtrFromString(r)
		t, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(p)))
		if t == 2 || t == 3 { // DRIVE_REMOVABLE, DRIVE_FIXED
			out = append(out, r)
		}
	}
	return out
}
