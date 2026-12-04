// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// runJQ delegates to the installed jq. Native Windows jq writes CRLF even
// when stdout is a pipe. Scenarios compare its text against LF fixtures.
func runJQ() {
	err := runTextTool(context.Background(), os.Getenv(jqPathVariable), append([]string{"--binary"}, os.Args[1:]...), os.Stdin, os.Stdout, os.Stderr)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		os.Exit(exit.ExitCode())
	case err != nil:
		failTool(err)
	}
}

// runTextTool normalizes the two captured text streams after the process ends.
func runTextTool(ctx context.Context, path string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = stdin
	var out, diagnostics strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	runErr := cmd.Run()

	_, outErr := io.WriteString(stdout, lf(out.String()))
	_, errErr := io.WriteString(stderr, lf(diagnostics.String()))
	if err := errors.Join(outErr, errErr); err != nil {
		return err
	}
	return runErr
}

// lf reads Windows line endings as LF while preserving standalone CR bytes.
func lf(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func failTool(err error) {
	_, _ = io.WriteString(os.Stderr, err.Error()+"\n")
	os.Exit(1)
}

// TestTextToolLineEndings exercises the same capture path as the jq shim
// using the suite's Go relay to emit exactly the requested bytes on any OS.
func TestTextToolLineEndings(t *testing.T) {
	relay, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	input := strings.NewReader("one\r\ntwo\nthree\r")
	if err := runTextTool(t.Context(), relay, []string{relayArgument}, input, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "one\ntwo\nthree\r"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}
