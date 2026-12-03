package main

import (
	"log"
	"os"
)

func initLoggerForTest() { logger = log.New(os.Stderr, "", 0) }
