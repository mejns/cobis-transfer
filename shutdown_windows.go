//go:build windows

package main

import "syscall"

var procSetConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")

// shutdownCB muss am Leben bleiben (Windows ruft ihn aus einem eigenen Thread auf).
var shutdownCB uintptr

// onShutdown: fn beim Schließen des Konsolenfensters, Abmelden oder Herunterfahren
// ausführen (Windows lässt dafür einige Sekunden Zeit), danach beendet Windows das Programm.
func onShutdown(fn func()) {
	shutdownCB = syscall.NewCallback(func(ctrlType uint32) uintptr {
		fn()
		return 0 // weiter zum Standard-Handler (beendet das Programm)
	})
	procSetConsoleCtrlHandler.Call(shutdownCB, 1)
}
