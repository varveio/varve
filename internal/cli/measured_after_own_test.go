// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestMeasuredAfterLeavesOutVarvesOwnFolders takes the inventory of a
// Filesystem that holds Varve's home, through the production backend, then
// registers a folder a person made inside the home: the note of du names
// that folder, measured after the inventory, and not the inventory's own
// folder, which Varve registered as the inventory ended.
func TestMeasuredAfterLeavesOutVarvesOwnFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Filesystem on Windows waits for its lister")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	// Each temporary folder is the top of its own mount, so that the
	// Filesystem added is the folder and not the disk that holds it.
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	work := testtemp.ResolvedDir(t)
	home := service.Home(filepath.Join(work, ".varveio"))
	open := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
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
	run := func(args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		status := cli.Run(t.Context(), cli.New(open, open, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{}), args)
		return status, stderr.String()
	}
	for _, args := range [][]string{{"storage", "add", work, "--slug", "work"}, {"inventory", "create", "work"}} {
		if status, stderr := run(args...); status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
	}
	notes := filepath.Join(string(home), "inventories", "notes")
	if err := os.Mkdir(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, stderr := run("register", "work:.varveio/inventories/notes"); status != 0 {
		t.Fatalf("register exited %d: %s", status, stderr)
	}

	status, stderr := run("du", "work:")
	want := "note: 1 registered path here was measured after this inventory (.varveio/inventories/notes); it does not have its newer figure\n"
	if status != 0 || !strings.Contains(stderr, want) {
		t.Errorf("du work: exited %d, stderr:\n%s\nwant the note:\n%s", status, stderr, want)
	}
}
