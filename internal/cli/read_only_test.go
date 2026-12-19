// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestTagThroughAReadOnlyServer tags a path through an endpoint that
// serves its record read-only: the command prints the server's message
// and fails, and the path is still unregistered.
func TestTagThroughAReadOnlyServer(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	write := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		backend, closeRecord, err := service.OpenBackend(ctx, home, "test")
		if err != nil {
			return nil, nil, err
		}
		client, err := apiclient.Local(service.NewAPIHandler(backend))
		if err != nil {
			return nil, nil, errors.Join(err, closeRecord())
		}
		return client, closeRecord, nil
	}
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		root := cli.New(write, write, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		status := cli.Run(t.Context(), root, args)
		return status, stdout.String(), stderr.String()
	}
	if status, _, stderr := run("storage", "add", testtemp.ResolvedDir(t), "--slug", "work"); status != 0 {
		t.Fatalf("storage add exited %d: %s", status, stderr)
	}

	selected, err := service.OpenReadOnlyServer(t.Context(), home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })
	endpoint := httptest.NewServer(selected.Handler())
	t.Cleanup(endpoint.Close)

	status, stdout, stderr := run("tag", "--endpoint", endpoint.URL, "work:atlas", "team=atlas")
	if status != 1 || stdout != "" || stderr != "error: This Varve server is read-only.\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	status, stdout, stderr = run("show", "--endpoint", endpoint.URL, "work:atlas")
	if status != 1 || !strings.Contains(stderr, "not registered") {
		t.Fatalf("show after the refused tag: exit %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// TestReadAStorageWithNoInventoryThroughAReadOnlyServer runs ls, du and
// summary, with no flag, on a storage with no inventory in use, through an
// endpoint that serves the record read-only. Each names no source, so the
// server answers INVENTORY_REQUIRED and the command says the storage has
// no inventory in use, with no step to read it live or take an inventory,
// which the server refuses; with --live, ls is refused as read-only.
func TestReadAStorageWithNoInventoryThroughAReadOnlyServer(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_TOKEN", "")
	t.Setenv("VARVE_TOKEN_FILE", "")
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	write := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		backend, closeRecord, err := service.OpenBackend(ctx, home, "test")
		if err != nil {
			return nil, nil, err
		}
		client, err := apiclient.Local(service.NewAPIHandler(backend))
		if err != nil {
			return nil, nil, errors.Join(err, closeRecord())
		}
		return client, closeRecord, nil
	}
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		root := cli.New(write, write, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		status := cli.Run(t.Context(), root, args)
		return status, stdout.String(), stderr.String()
	}
	if status, _, stderr := run("storage", "add", testtemp.ResolvedDir(t), "--slug", "work"); status != 0 {
		t.Fatalf("storage add exited %d: %s", status, stderr)
	}

	selected, err := service.OpenReadOnlyServer(t.Context(), home, server.BuildStamp{Version: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })
	endpoint := httptest.NewServer(selected.Handler())
	t.Cleanup(endpoint.Close)

	for _, command := range []string{"ls", "du", "summary"} {
		status, stdout, stderr := run(command, "--endpoint", endpoint.URL, "work:")
		if status != 1 || stdout != "" || !strings.Contains(stderr, "work has no inventory in use") || strings.Contains(stderr, "read-only") || strings.Contains(stderr, "--live") || strings.Contains(stderr, "inventory create") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want work has no inventory in use, with no step the server refuses", command, status, stdout, stderr)
		}
	}
	status, stdout, stderr := run("ls", "--endpoint", endpoint.URL, "work:", "--live")
	if status != 1 || stdout != "" || !strings.Contains(stderr, "read-only") {
		t.Errorf("ls --live: exit %d, stdout %q, stderr %q; want a read-only refusal", status, stdout, stderr)
	}
}
