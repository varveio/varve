// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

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
	if !strings.HasSuffix(rootHelp, "The docs are at\nhttps://varve.io/docs\n") {
		t.Error("root help does not end with the docs address")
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

var errNoSpace = errors.New("no space left on device")

type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) {
	return 0, errNoSpace
}

func TestHelpFlagFailsWhenTheWriteFails(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	var stderr bytes.Buffer
	root := New(nil, nil, fullWriter{}, &stderr, BuildInfo{}, Runners{})

	if status := Run(t.Context(), root, []string{"--help"}); status != exitFailure {
		t.Errorf("exit = %d, want %d", status, exitFailure)
	}
	if !strings.Contains(stderr.String(), errNoSpace.Error()) {
		t.Errorf("stderr = %q, want it to name %q", stderr.String(), errNoSpace)
	}
}

// TestHelpFlagPrintsTheHelpPage prints a command's help page for --help,
// whatever its other flags, values that would be refused included, and the
// page lists the flags of the command.
func TestHelpFlagPrintsTheHelpPage(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")
	for _, tc := range []struct {
		args []string
		has  string
	}{
		{[]string{"status", "--help", "--endpoint", "", "--token-file", ""}, "\nUsage:\n  varve status\n"},
		{[]string{"ui", "--read-only", "--help"}, "--read-only"},
		{[]string{"serve", "--read-only", "--help"}, "--read-only"},
	} {
		stdout, stderr, exit := runCommand(t, tc.args)
		if exit != 0 || stderr != "" || !strings.Contains(stdout, tc.has) {
			t.Errorf("varve %q: exit %d, stderr %q, stdout %q; want exit 0 and a help page that holds %q", tc.args, exit, stderr, stdout, tc.has)
		}
	}
}
