// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestLsContentsAbsentFromInventory is ls through the production
// backend: a path the inventory in use does not have is said to be absent
// from it, and a file, which the listing refuses as no container, keeps
// the server's words.
func TestLsContentsAbsentFromInventory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Filesystem on Windows waits for its lister")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	// The temporary folder is the top of its own mount, so that it is
	// added as a Filesystem of its own and its listing is of it alone.
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	client, connect := openLocalTestClient(t)

	run := func(args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		status := cli.Run(t.Context(), cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{}), args)
		return status, stderr.String()
	}

	work := testtemp.ResolvedDir(t)
	if err := os.WriteFile(filepath.Join(work, "top.txt"), []byte("top\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"storage", "add", work, "--slug", "work"}, {"inventory", "create", "work"}} {
		if status, stderr := run(args...); status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
	}

	for _, test := range []struct {
		path, reason, message string
	}{
		{"nothing", "not_in_inventory", "selected path does not exist"},
		{"top.txt", "not_a_folder", "selected path is not a container"},
	} {
		t.Run(test.reason, func(t *testing.T) {
			_, err := client.ListEntriesWithResponse(t.Context(), "work", &apiv1.ListEntriesParams{Path: &test.path})
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath ||
				failure.HTTPStatus() != http.StatusBadRequest || failure.Message() != test.message {
				t.Fatalf("listEntries %s = %v, want INVALID_PATH (400): %s", test.path, err, test.message)
			}
			want := map[string]any{"path": test.path, "reason": test.reason}
			if !reflect.DeepEqual(failure.Details(), want) {
				t.Errorf("details = %v, want %v", failure.Details(), want)
			}
		})
	}

	for target, want := range map[string]string{
		"work:nothing": "error: no such path in the inventory in use: work:nothing\n" +
			"  to read it live: varve ls work:nothing --live\n",
		"work:top.txt": "error: selected path is not a container\n",
	} {
		if status, stderr := run("ls", target); status != 1 || stderr != want {
			t.Errorf("ls %s: exit %d, stderr %q; want exit 1, %q", target, status, stderr, want)
		}
	}

	t.Run("flag-shaped target", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(work, "-h"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(work)

		want := "error: no such path in the inventory in use: -h\n" +
			"  to read it live: varve ls --live -- -h\n"
		if status, stderr := run("ls", "--", "-h"); status != 1 || stderr != want {
			t.Errorf("ls -- -h: exit %d, stderr %q; want exit 1, %q", status, stderr, want)
		}
	})
}

// openLocalTestClient opens a record with an in-process client and connector.
func openLocalTestClient(t *testing.T) (*apiv1.ClientWithResponses, cli.Connect) {
	t.Helper()
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}

	return client, connect
}
