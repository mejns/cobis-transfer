package main

import (
	"log"
	"os"
	"time"
)

func initLoggerForTest() { logger = log.New(os.Stderr, "", 0) }

func init() { syncRetryWait = 10 * time.Millisecond } // Tests: nicht 3 s je Übernahme warten
