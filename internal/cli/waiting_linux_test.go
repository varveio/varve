// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestListingProgressOnTerminal checks the waiting line on a terminal:
// drawn over itself and erased at the end when standard output is not the
// terminal, and with --verbose, standard output the terminal too, erased
// before each line of a request, so that the line begins a line.
func TestListingProgressOnTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	terminal := openTerminal(t)
	const frame = "\r\x1b[2K  listing work · 31,200 entries · 786 GiB on disk · "

	var stdout bytes.Buffer
	got := waitOnTerminal(t, terminal, &stdout, frame, "refresh", "work:")
	if !strings.HasPrefix(got, frame) || !strings.HasSuffix(got, "\r\x1b[2K") || strings.Contains(got, "\n") {
		t.Errorf("standard output not a terminal: the terminal had %q; want frames drawn over each other, then erased", got)
	}

	got = waitOnTerminal(t, terminal, terminal.tty, frame, "refresh", "work:", "-v")
	lines := strings.Split(got, "verbose: ")
	for _, before := range lines[1 : len(lines)-1] {
		if !strings.HasSuffix(before, "\n") && !strings.HasSuffix(before, "\r\x1b[2K") {
			t.Errorf("--verbose: a line of a request does not begin a line: %q", got)
			break
		}
	}
}

// waitOnTerminal runs a refresh of work with args against heldRefresh,
// standard error the terminal, holds the listing until the terminal shows
// frame, and returns all the command wrote on the terminal.
func waitOnTerminal(t *testing.T, terminal testTerminal, stdout io.Writer, frame string, args ...string) string {
	t.Helper()
	release := make(chan struct{})
	_, held := heldRefresh(t)
	server := httptest.NewServer(held(release))
	t.Cleanup(server.Close)
	ended := make(chan int)
	go func() {
		root := New(nil, nil, stdout, terminal.tty, BuildInfo{}, Runners{})
		ended <- Run(context.Background(), root, append(args, "--endpoint", server.URL))
	}()

	if err := terminal.master.SetReadDeadline(time.Now().Add(streamDeadline)); err != nil {
		t.Fatal(err)
	}
	var shown []byte
	buffer := make([]byte, 4096)
	for !bytes.Contains(shown, []byte(frame)) {
		n, err := terminal.master.Read(buffer)
		shown = append(shown, buffer[:n]...)
		if err != nil {
			close(release)
			t.Fatalf("the terminal had %q, and no frame: %v", shown, err)
		}
	}
	close(release)

	if exit := <-ended; exit != 0 {
		t.Errorf("%v: exit %d", args, exit)
	}
	return string(shown) + terminal.written(t)
}
