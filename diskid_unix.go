//go:build !windows

package main

import "errors"

// Unter macOS/Linux läuft der Empfänger nicht produktiv – keine Prüfung.
func volumeSerial(p string) (string, error) { return "", errors.New("nicht unterstützt") }

func archiveRoots() []string { return roots() }
