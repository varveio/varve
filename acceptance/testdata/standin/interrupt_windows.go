package main

import (
	"os"
	"os/signal"
)

func ignoreInterrupt() {
	// Consume Ctrl-Break through Go's handler so Windows does not terminate
	// the stand-in through the default console handler.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
}
