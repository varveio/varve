// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"os"
	"sync"
	"sync/atomic"
)

// screen is what the command line knows of the terminal it prints on
// (api/v1/spec/cli/output-terminal.md#fitting-a-terminal). Its zero value is no terminal, which is
// what a pipe or a file gets: then nothing printed depends on any
// terminal.
type screen struct {
	// width and height are the columns and lines of the terminal standard
	// output is, each 0 when standard output is not one or the terminal
	// does not say.
	width, height int
	// outTerminal reports whether standard output is a terminal.
	outTerminal bool
	// stderr is standard error when it and standard output are both
	// terminals, so a line on it about a table is read beside the table;
	// nil otherwise.
	stderr io.Writer
	// sameTerminal reports whether standard output and standard error are
	// one terminal. On Windows both being consoles is enough: they are the
	// process's attached console.
	sameTerminal bool
	// progress is standard error when it is a terminal, whatever standard
	// output is; nil otherwise.
	progress io.Writer
	listLine progressLine
	// printed says that rows went to standard output, on the terminal
	// standard error is, since the last note or warning (rowsPrinted).
	printed atomic.Bool
}

// readScreen reads the terminals stdout and stderr are (screenOf); a test
// stands in for it.
var readScreen = screenOf

// screenOf reads the terminals stdout and stderr are, if any.
func screenOf(stdout, stderr io.Writer) screen {
	var progress, besideTable io.Writer
	if _, ok := terminalWidth(stderr); ok {
		progress = stderr
	}

	width, height, outTerminal := terminalSize(stdout)
	if outTerminal {
		besideTable = progress
	}

	return screen{
		width:        width,
		height:       height,
		outTerminal:  outTerminal,
		stderr:       besideTable,
		sameTerminal: besideTable != nil && sameTerminal(stdout, stderr),
		progress:     progress,
	}
}

// rowsPrinted records that rows were written on standard output, so that
// writeMessageText writes one empty line before the next note or warning
// when standard error is the same terminal (api/v1/spec/cli/output-terminal.md#fitting-a-terminal). A
// source line alone is no row.
func (s *screen) rowsPrinted() {
	if s.sameTerminal {
		s.printed.Store(true)
	}
}

// terminalWidth is the width of the terminal writer is, 0 when the
// terminal does not say, and false when writer is not a terminal.
func terminalWidth(writer io.Writer) (int, bool) {
	width, _, ok := terminalSize(writer)
	return width, ok
}

// terminalSize is terminalWidth with the terminal's height, 0 when the
// terminal does not say.
func terminalSize(writer io.Writer) (int, int, bool) {
	file, ok := writer.(*os.File)
	if !ok {
		return 0, 0, false
	}

	return fileTerminalSize(file)
}

// colorTerminal is standard error when it is a terminal. writeMessage
// colors the word that begins an error or a warning written on it,
// unless --no-color, NO_COLOR or TERM=dumb stops the color
// (api/v1/spec/cli/output-terminal.md#fitting-a-terminal, and cli.yaml, `environment`). Nothing
// else is colored.
type colorTerminal struct {
	io.Writer
	app *app
}

func (terminal colorTerminal) Write(data []byte) (int, error) {
	line := &terminal.app.screen.listLine
	line.mu.Lock()
	defer line.mu.Unlock()

	line.clear(terminal.Writer)
	return terminal.Writer.Write(data)
}

// progressLine serializes list frames with other writes to terminal stderr.
type progressLine struct {
	mu    sync.Mutex
	shown bool
}

func (line *progressLine) draw(writer io.Writer, fields []string, color bool) {
	line.mu.Lock()
	defer line.mu.Unlock()

	drawFrame(writer, fields, color)
	line.shown = true
}

func (line *progressLine) end(writer io.Writer) {
	line.mu.Lock()
	defer line.mu.Unlock()

	line.clear(writer)
}

// clear requires line.mu to be held.
func (line *progressLine) clear(writer io.Writer) {
	if line.shown {
		eraseFrame(writer)
		line.shown = false
	}
}

// kindColors are the escapes that color each kind of message; a kind
// that is not here is not colored.
var kindColors = map[string]string{
	"error":   "\x1b[31m",
	"warning": "\x1b[33m",
}

// colorKind is kind as writeMessage begins a message on writer with it.
func colorKind(writer io.Writer, kind string) string {
	terminal, ok := writer.(colorTerminal)
	if !ok || terminal.app.flags.noColor {
		return kind
	}
	if terminal.app.env.get("NO_COLOR") != "" || terminal.app.env.get("TERM") == "dumb" {
		return kind
	}
	color, ok := kindColors[kind]
	if !ok {
		return kind
	}

	return color + kind + "\x1b[0m"
}
