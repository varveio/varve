//go:build !windows

package main

import (
	"os"
	"os/signal"
)

func ignoreInterrupt() {
	signal.Ignore(os.Interrupt)
}
