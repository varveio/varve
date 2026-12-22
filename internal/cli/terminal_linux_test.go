// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// terminalEnd is written on a test's terminal after the command has ended,
// so that reading what the command wrote stops when it is read.
const terminalEnd = "\x00end of the command\x00"

// testTerminal is a pseudo-terminal: the command writes on tty, and the
// test reads what it wrote from its other end.
type testTerminal struct {
	tty    *os.File
	master *os.File
}

// openTerminal opens a pseudo-terminal that is closed when the test ends.
func openTerminal(t *testing.T) testTerminal {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { master.Close() })

	conn, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var number int
	var ioctlErr error
	err = conn.Control(func(fd uintptr) {
		if ioctlErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioctlErr != nil {
			return
		}
		number, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
	})
	if err := errors.Join(err, ioctlErr); err != nil {
		t.Fatal(err)
	}

	tty, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })

	return testTerminal{tty: tty, master: master}
}

// openDrainedTerminal opens a pseudo-terminal of width columns and 40
// lines whose output is read while the command writes, so that a long view
// never fills it. It gives the end the command writes on, and written,
// which closes that end and gives what was written there, each newline as
// "\n".
func openDrainedTerminal(t *testing.T, width uint16) (tty *os.File, written func() string) {
	t.Helper()
	terminal := openTerminal(t)
	if err := unix.IoctlSetWinsize(int(terminal.tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: width, Row: 40}); err != nil {
		t.Fatal(err)
	}

	var shown bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&shown, terminal.master)
	}()

	return terminal.tty, func() string {
		_ = terminal.tty.Close()
		<-done
		return strings.ReplaceAll(shown.String(), "\r\n", "\n")
	}
}

// written is what was written on the terminal, once the command that
// wrote it has ended. A newline is read as the terminal gives it, "\r\n".
func (terminal testTerminal) written(t *testing.T) string {
	t.Helper()
	if _, err := terminal.tty.WriteString(terminalEnd); err != nil {
		t.Fatal(err)
	}
	if err := terminal.master.SetReadDeadline(time.Now().Add(streamDeadline)); err != nil {
		t.Fatal(err)
	}

	var got []byte
	buffer := make([]byte, 4096)
	for !bytes.HasSuffix(got, []byte(terminalEnd)) {
		n, err := terminal.master.Read(buffer)
		got = append(got, buffer[:n]...)
		if err != nil {
			t.Fatalf("the terminal had %q: %v", got, err)
		}
	}

	return string(bytes.TrimSuffix(got, []byte(terminalEnd)))
}
