//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// onShutdown: fn bei Strg+C, Schließen des Terminals oder Beenden durch das System.
func onShutdown(fn func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-ch
		fn()
		os.Exit(0)
	}()
}
