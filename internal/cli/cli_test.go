// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/ui"
)

// TestServerExitAfterAnInterrupt runs serve and ui through Run with a
// runner that, as an interrupt does, cancels the run's context and then
// shuts down: a shutdown that failed exits 1 with its message, and a
// clean one exits 0 (cli.yaml, *Exit codes*).
func TestServerExitAfterAnInterrupt(t *testing.T) {
	failed := errors.New("settle inventory listings")
	for _, args := range [][]string{{"serve"}, {"ui", "--no-open"}} {
		for _, test := range []struct {
			shutdown error
			want     int
		}{
			{failed, exitFailure},
			{nil, exitDone},
		} {
			t.Setenv("VARVE_ENDPOINT", "")
			ctx, interrupt := context.WithCancel(t.Context())
			runners := Runners{
				Serve: func(context.Context, ServeOptions) error {
					interrupt()
					return test.shutdown
				},
				UI: func(context.Context, io.Writer, ui.Options, bool) error {
					interrupt()
					return test.shutdown
				},
			}
			var stderr bytes.Buffer
			root := New(nil, nil, io.Discard, &stderr, BuildInfo{}, runners)

			exit := Run(ctx, root, args)
			if exit != test.want {
				t.Errorf("%v with shutdown %v exited %d, want %d; stderr %q", args, test.shutdown, exit, test.want, stderr.String())
			}
			if reported := strings.Contains(stderr.String(), failed.Error()); reported != (test.shutdown != nil) {
				t.Errorf("%v with shutdown %v wrote %q", args, test.shutdown, stderr.String())
			}
		}
	}
}

// TestUsageMistakes runs command lines that are mistakes of the command
// line (cli.yaml, *Exit codes*; api/v1/spec/cli/errors.md): each exits 2,
// prints nothing on standard output and connects to no server, and its
// standard error is the exact text, or the error object where -o json or
// VARVE_OUTPUT=json asks for one and the mistake comes before -o is read.
// A word the mistake names is shown with any user information redacted.
func TestUsageMistakes(t *testing.T) {
	const uri = "https://u:DEMO_HELP@example.invalid/path?view=full"
	const redacted = "https://[redacted]@example.invalid/path?view=full"
	const s3URI = "s3://u:DEMO_TOKEN@b/x?view=full"
	invalid := func(message string) string {
		return `{"error": {"code": "INVALID_REQUEST", "message": ` + strconv.Quote(message) + `, "details": {}, "request_id": null}}`
	}

	for _, tc := range []struct {
		name string
		env  string // VARVE_OUTPUT
		args []string
		want string // an error object where it begins with {
	}{
		{"unknown command", "", []string{"frobnicate"}, "error: unknown command \"frobnicate\"\n  see: varve --help\n"},
		{"unknown command with --help", "", []string{"no-such-command", "add", "--help"}, "error: unknown command \"no-such-command\"\n  see: varve --help\n"},
		{"unknown command with -h", "", []string{"no-such-command", "add", "-h"}, "error: unknown command \"no-such-command\"\n  see: varve --help\n"},
		{"unknown command of a group with --help", "", []string{"storage", "rename", "--help"}, "error: unknown command \"rename\"\n  see: varve storage --help\n"},
		{"unknown command that is a URI", "", []string{uri}, "error: unknown command \"" + redacted + "\"\n  see: varve --help\n"},
		{"unknown command of a group that is a URI", "", []string{"storage", uri}, "error: unknown command \"" + redacted + "\"\n  see: varve storage --help\n"},
		{"unknown command under VARVE_OUTPUT=json", "json", []string{"bogus"}, invalid(`unknown command "bogus"`)},
		{"unknown command of a group under VARVE_OUTPUT=json", "json", []string{"storage", "bogus"}, invalid(`unknown command "bogus"`)},
		{"a word for deleting data under VARVE_OUTPUT=json", "json", []string{"rm", "x"}, `{"error": {"code": "NOT_A_DATA_TOOL", "message": "varve has no command that deletes data: it keeps a record of where data is", "details": {"word": "rm"}, "request_id": null}}`},
		{"-o table over VARVE_OUTPUT=json", "json", []string{"-o", "table", "bogus"}, "error: unknown command \"bogus\"\n  see: varve --help\n"},

		{"unknown flag after -o json", "", []string{"find", "-o", "json", "--colour"}, invalid("unknown flag --colour")},
		{"unknown flag before -o json", "", []string{"find", "--colour", "-o", "json"}, invalid("unknown flag --colour")},
		{"unknown flag under VARVE_OUTPUT=json", "json", []string{"find", "--colour"}, invalid("unknown flag --colour")},
		{"unknown flag after -o table under VARVE_OUTPUT=json", "json", []string{"find", "-o", "table", "--colour"}, "error: unknown flag --colour\n  see: varve find --help\n"},
		{"unknown flag before -o table under VARVE_OUTPUT=json", "json", []string{"find", "--colour", "-o", "table"}, "error: unknown flag --colour\n  see: varve find --help\n"},

		{"help of no command or topic", "", []string{"help", "frobnicate"}, "error: \"frobnicate\" is not a command or a topic\n  see: varve --help\n"},
		{"help of a URI", "", []string{"help", uri}, "error: \"" + redacted + "\" is not a command or a topic\n  see: varve --help\n"},
		{"completion of no shell", "", []string{"completion", "frobnicate"}, "error: \"frobnicate\" is not a SHELL\n  see: varve completion --help\n"},
		{"completion of a URI", "", []string{"completion", uri}, "error: \"" + redacted + "\" is not a SHELL\n  see: varve completion --help\n"},
		{"help of a URI with -o json", "", []string{"-o", "json", "help", s3URI}, invalid(`"s3://[redacted]@b/x?view=full" is not a command or a topic`)},
		{"completion of a URI with -o json", "", []string{"-o", "json", "completion", s3URI}, invalid(`"s3://[redacted]@b/x?view=full" is not a SHELL`)},
		{"help of a command with -o json", "", []string{"-o", "json", "help", "find"}, invalid("unknown flag --output")},
		{"completion of a shell with -o json", "", []string{"-o", "json", "completion", "bash"}, invalid("unknown flag --output")},
		{"help of no command with -o json", "", []string{"-o", "json", "help", "frobnicate"}, invalid("unknown flag --output")},
		{"completion of no shell with -o json", "", []string{"-o", "json", "completion", "frobnicate"}, invalid("unknown flag --output")},

		// A global flag outside a command's taken_by sets is an unknown
		// flag of that command, wherever it is typed and with help.
		{"--endpoint on version", "", []string{"version", "--endpoint", "http://127.0.0.1:7410"}, "error: unknown flag --endpoint\n  see: varve version --help\n"},
		{"--endpoint without its value on version", "", []string{"version", "--endpoint"}, "error: unknown flag --endpoint\n  see: varve version --help\n"},
		{"--no-header on status", "", []string{"status", "--no-header"}, "error: unknown flag --no-header\n  see: varve status --help\n"},
		{"--no-header with a value on status", "", []string{"status", "--no-header=maybe"}, "error: unknown flag --no-header\n  see: varve status --help\n"},
		{"--no-truncate before version", "", []string{"--no-truncate", "version"}, "error: unknown flag --no-truncate\n  see: varve version --help\n"},
		{"--no-header before status -h", "", []string{"--no-header", "status", "-h"}, "error: unknown flag --no-header\n  see: varve status --help\n"},
		{"--no-header on status --help", "", []string{"status", "--no-header", "--help"}, "error: unknown flag --no-header\n  see: varve status --help\n"},
		{"--no-header with --version", "", []string{"--version", "--no-header"}, "error: unknown flag --no-header\n  see: varve --help\n"},

		// An empty --endpoint or --token-file is a value of the wrong
		// form, never a record opened in place of the server meant.
		{"empty --endpoint", "", []string{"status", "--endpoint", ""}, "error: --endpoint needs URL, got \"\"\n  see: varve status --help\n"},
		{"empty --token-file", "", []string{"--token-file=", "status"}, "error: --token-file needs FILE, got \"\"\n  see: varve status --help\n"},
		{"empty --endpoint before another", "", []string{"--endpoint=", "--endpoint=https://example.test", "status"}, "error: --endpoint needs URL, got \"\"\n  see: varve status --help\n"},
		{"empty --token-file before another", "", []string{"status", "--token-file=", "--token-file=token"}, "error: --token-file needs FILE, got \"\"\n  see: varve status --help\n"},
		{"empty --endpoint and --token-file", "", []string{"status", "--endpoint", "", "--token-file", ""}, "error: --endpoint needs URL, got \"\"\n  see: varve status --help\n"},

		{"empty --expected-digest", "", []string{"inventory", "import", "work", "listing", "--expected-digest", ""}, "error: --expected-digest needs DIGEST, got \"\"\n  see: varve inventory import --help\n"},

		{"ui --read-only through a server", "", []string{"ui", "--read-only", "--no-open", "--endpoint", "http://127.0.0.1:9", "--listen", "127.0.0.1:0"}, "error: --read-only serves the local record and cannot be used with a server endpoint\n  see: varve ui --help\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VARVE_OUTPUT", tc.env)
			t.Setenv("VARVE_ENDPOINT", "")
			connected := false
			connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				connected = true
				return nil, nil, errors.New("no record in this test")
			}
			var stdout, stderr bytes.Buffer
			root := New(connect, connect, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})

			exit := Run(t.Context(), root, tc.args)
			if exit != exitUsage || stdout.Len() != 0 || connected {
				t.Errorf("varve %q: exit %d, stdout %q, connected %t; want exit %d, no output and no connection", tc.args, exit, stdout.String(), connected, exitUsage)
			}
			if strings.HasPrefix(tc.want, "{") {
				if !sameJSON(t, stderr.String(), tc.want) {
					t.Errorf("varve %q: stderr %q, want %s", tc.args, stderr.String(), tc.want)
				}
			} else if stderr.String() != tc.want {
				t.Errorf("varve %q: stderr %q, want %q", tc.args, stderr.String(), tc.want)
			}
		})
	}
}
