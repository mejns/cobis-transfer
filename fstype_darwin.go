//go:build darwin

package main

import "syscall"

// fsType: Dateisystem des Laufwerks („msdos“ = FAT, „exfat“, „apfs“ …), "" = unbekannt.
func fsType(path string) string {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return ""
	}
	b := make([]byte, 0, len(s.Fstypename))
	for _, c := range s.Fstypename {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}
