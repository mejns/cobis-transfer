package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	noLockHeartbeat = true
	os.Exit(m.Run())
}
