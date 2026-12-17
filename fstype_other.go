//go:build !windows && !darwin && !linux

package main

func fsType(path string) string { return "" }
