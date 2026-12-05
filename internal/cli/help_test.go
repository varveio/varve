// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestUnknownCommandHelp(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"root long help", []string{"no-such-command", "add", "--help"}, "error: unknown command \"no-such-command\"\n  see: varve --help\n"},
		{"root short help", []string{"no-such-command", "add", "-h"}, "error: unknown command \"no-such-command\"\n  see: varve --help\n"},
		{"group help", []string{"storage", "rename", "--help"}, "error: unknown command \"rename\"\n  see: varve storage --help\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("VARVE_OUTPUT", "")
			var stdout, stderr bytes.Buffer
			root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})

			if status := Run(t.Context(), root, tt.args); status != 2 {
				t.Errorf("exit = %d, want 2", status)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout has %d bytes, want empty", stdout.Len())
			}
			if stderr.String() != tt.want {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.want)
			}
		})
	}
}

func TestEarlyUsageOutput(t *testing.T) {
	const jsonError = `{"error":{"code":"INVALID_REQUEST","details":{},"message":"unknown flag --colour","request_id":null}}`
	const textError = "error: unknown flag --colour\n  see: varve find --help\n"
	for _, tt := range []struct {
		name string
		env  string
		args []string
		want string
	}{
		{"flag before typo", "", []string{"find", "-o", "json", "--colour"}, jsonError},
		{"flag after typo", "", []string{"find", "--colour", "-o", "json"}, jsonError},
		{"environment", "json", []string{"find", "--colour"}, jsonError},
		{"table before typo", "json", []string{"find", "-o", "table", "--colour"}, textError},
		{"table after typo", "json", []string{"find", "--colour", "-o", "table"}, textError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("VARVE_OUTPUT", tt.env)
			var stdout, stderr bytes.Buffer
			root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})

			if status := Run(t.Context(), root, tt.args); status != 2 {
				t.Errorf("exit = %d, want 2", status)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
			got := stderr.String()
			if tt.want == jsonError {
				var compact bytes.Buffer
				if err := json.Compact(&compact, stderr.Bytes()); err != nil {
					t.Fatalf("stderr = %q, want one JSON error: %v", got, err)
				}
				got = compact.String()
			}
			if got != tt.want {
				t.Errorf("stderr = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestUsageWordRedacted prints a word a usage error names as displayWord
// does: a URI with its user information masked, any other word as typed.
func TestUsageWordRedacted(t *testing.T) {
	const uri = "https://u:DEMO_HELP@example.invalid/path?view=full"
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"help", uri}, "error: \"https://[redacted]@example.invalid/path?view=full\" is not a command or a topic\n  see: varve --help\n"},
		{[]string{"help", "frobnicate"}, "error: \"frobnicate\" is not a command or a topic\n  see: varve --help\n"},
		{[]string{"completion", uri}, "error: \"https://[redacted]@example.invalid/path?view=full\" is not a SHELL\n  see: varve completion --help\n"},
		{[]string{"completion", "frobnicate"}, "error: \"frobnicate\" is not a SHELL\n  see: varve completion --help\n"},
		{[]string{uri}, "error: unknown command \"https://[redacted]@example.invalid/path?view=full\"\n  see: varve --help\n"},
		{[]string{"storage", uri}, "error: unknown command \"https://[redacted]@example.invalid/path?view=full\"\n  see: varve storage --help\n"},
		{[]string{"frobnicate"}, "error: unknown command \"frobnicate\"\n  see: varve --help\n"},
	} {
		t.Setenv("VARVE_OUTPUT", "")
		stdout, stderr, exit := runCommand(t, tt.args)
		if exit != 2 || stdout != "" || stderr != tt.want {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want exit 2, no stdout, stderr %q", tt.args, exit, stdout, stderr, tt.want)
		}
	}
}

// TestUsageWordRedactedJSON reports an operand help or completion refuses
// in the format -o json asks for, with the word redacted, while a valid
// operand or one printed as typed still meets the refusal of -o first.
func TestUsageWordRedactedJSON(t *testing.T) {
	const uri = "s3://u:DEMO_TOKEN@b/x?view=full"
	for _, tt := range []struct {
		args    []string
		message string
	}{
		{[]string{"-o", "json", "help", uri}, `\"s3://[redacted]@b/x?view=full\" is not a command or a topic`},
		{[]string{"-o", "json", "completion", uri}, `\"s3://[redacted]@b/x?view=full\" is not a SHELL`},
		{[]string{"-o", "json", "help", "find"}, "unknown flag --output"},
		{[]string{"-o", "json", "completion", "bash"}, "unknown flag --output"},
		{[]string{"-o", "json", "help", "frobnicate"}, "unknown flag --output"},
		{[]string{"-o", "json", "completion", "frobnicate"}, "unknown flag --output"},
	} {
		t.Setenv("VARVE_OUTPUT", "")
		stdout, stderr, exit := runCommand(t, tt.args)
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(stderr)); err != nil {
			t.Errorf("%q: stderr = %q, want one JSON error: %v", tt.args, stderr, err)
			continue
		}
		want := `{"error":{"code":"INVALID_REQUEST","details":{},"message":"` + tt.message + `","request_id":null}}`
		if exit != 2 || stdout != "" || compact.String() != want {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want exit 2, no stdout, stderr %s", tt.args, exit, stdout, compact.String(), want)
		}
		if strings.Contains(stdout+stderr, "DEMO_TOKEN") {
			t.Errorf("%q: output holds the credential", tt.args)
		}
	}
}

func TestHelpTopics(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	help := runHelp(t, "help")
	for _, tt := range []struct {
		topic, first, has string
	}{
		{"cost", "Monthly storage cost.", "  Monthly storage estimate\n      A monthly storage estimate gives"},
		{"inventories", "Inventories and their dates.", "commands read a local disk or supported Bucket live if live listing is on."},
		{"model", "Registration and measurement.", "A registration tells Varve which path matters"},
		{"limits", "Reading limits.", "For live totals on supported storage, use\nvarve du TARGET --live."},
	} {
		got := runHelp(t, tt.topic)
		if !strings.HasPrefix(got, tt.first+"\n") || !strings.Contains(got, tt.has) {
			t.Errorf("varve help %s = %q, want it to begin %q and hold %q", tt.topic, got, tt.first, tt.has)
		}
		if !strings.Contains(rootHelp, tt.topic) {
			t.Errorf("root help does not name the topic %s", tt.topic)
		}
	}
	if !strings.Contains(rootHelp, "https://github.com/varveio/varve/tree/main/docs/guide") {
		t.Error("root help does not name the guide")
	}

	_, line, _ := strings.Cut(help, "\nTopics: ")
	line, _, _ = strings.Cut(line, ".\n")
	names := strings.Split(line, ", ")
	if !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(maps.Keys(helpTopics))) {
		t.Errorf("varve help help names the topics %q, want the keys of helpTopics", names)
	}
}

// runHelp runs varve help with one operand and returns standard output.
func runHelp(t *testing.T, operand string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
	if status := Run(t.Context(), root, []string{"help", operand}); status != 0 || stderr.Len() != 0 {
		t.Fatalf("varve help %s: exit %d, stderr %q", operand, status, stderr.String())
	}

	return stdout.String()
}

func TestCompletionWithoutDescriptions(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			plain, stderr, exit := runCommand(t, []string{"completion", shell, "--no-descriptions"})
			if exit != 0 || stderr != "" || plain == "" {
				t.Fatalf("completion without descriptions: exit %d, stderr %q, empty script %t", exit, stderr, plain == "")
			}
			described, stderr, exit := runCommand(t, []string{"completion", shell})
			if exit != 0 || stderr != "" || described == "" || described == plain {
				t.Fatalf("default completion: exit %d, stderr %q, empty script %t, same script %t", exit, stderr, described == "", described == plain)
			}
			help, stderr, exit := runCommand(t, []string{"completion", shell, "--help"})
			install := map[string]string{
				"bash":       "source <(varve completion bash)",
				"zsh":        "source <(varve completion zsh)",
				"fish":       "varve completion fish | source",
				"powershell": "varve completion powershell | Out-String | Invoke-Expression",
			}[shell]
			if exit != 0 || stderr != "" || !strings.Contains(help, install) {
				t.Errorf("completion help: exit %d, stderr %q, missing install line %t", exit, stderr, !strings.Contains(help, install))
			}
		})
	}
}
