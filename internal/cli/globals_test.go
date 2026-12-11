// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestGlobalNotTakenIsRefused checks that commands reject global flags
// outside their taken_by sets. It checks placement, help and --version,
// and missing or invalid values, with exact exit status and output.
func TestGlobalNotTakenIsRefused(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{
			[]string{"version", "--endpoint", "http://127.0.0.1:7410"},
			"error: unknown flag --endpoint\n  see: varve version --help\n",
		},
		{
			[]string{"status", "--no-header"},
			"error: unknown flag --no-header\n  see: varve status --help\n",
		},
		{
			[]string{"--no-truncate", "version"},
			"error: unknown flag --no-truncate\n  see: varve version --help\n",
		},
		{
			[]string{"--no-header", "status", "-h"},
			"error: unknown flag --no-header\n  see: varve status --help\n",
		},
		{
			[]string{"status", "--no-header", "--help"},
			"error: unknown flag --no-header\n  see: varve status --help\n",
		},
		{
			[]string{"--version", "--no-header"},
			"error: unknown flag --no-header\n  see: varve --help\n",
		},
		{
			[]string{"version", "--endpoint"},
			"error: unknown flag --endpoint\n  see: varve version --help\n",
		},
		{
			[]string{"status", "--no-header=maybe"},
			"error: unknown flag --no-header\n  see: varve status --help\n",
		},
	} {
		var stdout, stderr bytes.Buffer
		root := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
		exit := Run(t.Context(), root, tc.args)
		if exit != exitUsage || stdout.String() != "" || stderr.String() != tc.want {
			t.Errorf("varve %q: exit = %d, stdout = %q, stderr = %q, want exit %d and stderr %q", tc.args, exit, stdout.String(), stderr.String(), exitUsage, tc.want)
		}
	}
}

// TestCompletionOffersTakenGlobals completes a flag of status, which
// takes neither TSV nor wide, so neither --no-header nor --no-truncate, and of
// ls, which takes both.
func TestCompletionOffersTakenGlobals(t *testing.T) {
	if got, want := completions(t, "status", "--no"), []string{"--no-color"}; !slices.Equal(got, want) {
		t.Errorf("varve status --no completes %q, want %q", got, want)
	}

	want := []string{"--no-color", "--no-header", "--no-truncate"}
	if got := completions(t, "ls", "--no"); !slices.Equal(got, want) {
		t.Errorf("varve ls --no completes %q, want %q", got, want)
	}
}

// TestEmptyServerFlagIsRefused gives status an --endpoint or a
// --token-file whose value is empty and requires a mistake of the command
// line: exit 2, nothing on standard output, the sentence of a value of the
// wrong form, and no record opened in place of the server meant. With
// --help the same flags still print the help page.
func TestEmptyServerFlagIsRefused(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{
			[]string{"status", "--endpoint", ""},
			"error: --endpoint needs URL, got \"\"\n  see: varve status --help\n",
		},
		{
			[]string{"--token-file=", "status"},
			"error: --token-file needs FILE, got \"\"\n  see: varve status --help\n",
		},
		{
			[]string{"--endpoint=", "--endpoint=https://example.test", "status"},
			"error: --endpoint needs URL, got \"\"\n  see: varve status --help\n",
		},
		{
			[]string{"status", "--token-file=", "--token-file=token"},
			"error: --token-file needs FILE, got \"\"\n  see: varve status --help\n",
		},
		{
			[]string{"status", "--endpoint", "", "--token-file", ""},
			"error: --endpoint needs URL, got \"\"\n  see: varve status --help\n",
		},
	} {
		opened := false
		connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			opened = true
			return nil, nil, errors.New("no record in this test")
		}

		var stdout, stderr bytes.Buffer
		root := New(connect, connect, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
		exit := Run(t.Context(), root, tc.args)
		if exit != exitUsage || stdout.String() != "" || stderr.String() != tc.want || opened {
			t.Errorf("varve %q: exit = %d, stdout = %q, stderr = %q, record opened = %t, want exit %d and stderr %q", tc.args, exit, stdout.String(), stderr.String(), opened, exitUsage, tc.want)
		}
	}

	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	exit := Run(t.Context(), root, []string{"status", "--help", "--endpoint", "", "--token-file", ""})
	if exit != 0 || !strings.Contains(stdout.String(), "\nUsage:\n  varve status\n") || stderr.String() != "" {
		t.Errorf("varve status --help with empty flags: exit = %d, stdout = %q, stderr = %q, want exit 0 and the help page", exit, stdout.String(), stderr.String())
	}
}

func TestVerboseJSONTracesToStderr(t *testing.T) {
	const route = "GET /api/v1/inventories"
	const trace = "verbose: " + route + "\n"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		route: {ok(`{"items":[],"next_cursor":null,"total":0}`), refusal(404, "NOT_FOUND", "{}")},
	})

	got := runAgainst(t, server, "-v", "inventory", "list", "-o", "json")
	if got.exit != 0 || !json.Valid([]byte(got.stdout)) || got.stderr != trace {
		t.Errorf("successful JSON call: exit %d, valid JSON on stdout %t, trace on stderr %t", got.exit, json.Valid([]byte(got.stdout)), got.stderr == trace)
	}

	got = runAgainst(t, server, "-v", "inventory", "list", "-o", "json")
	body, traced := strings.CutPrefix(got.stderr, trace)
	var failure struct {
		Error struct{ Code string }
	}
	if got.exit == 0 || got.stdout != "" || !traced || json.Unmarshal([]byte(body), &failure) != nil || failure.Error.Code != "NOT_FOUND" {
		t.Errorf("failed JSON call: exit %d, empty stdout %t, trace before the error %t, error code %q", got.exit, got.stdout == "", traced, failure.Error.Code)
	}
}
