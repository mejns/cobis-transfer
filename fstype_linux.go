//go:build linux

package main

import "syscall"

// fsType: nur FAT wird erkannt (Linux dient nur zum Testen).
func fsType(path string) string {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) == nil && s.Type == 0x4d44 {
		return "vfat"
	}
	return ""
}
