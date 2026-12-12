// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// TestReceiptNamesItsInventory checks that a size read from an inventory
// says which listing it came from and when that listing ended, and that a
// live read adds nothing (cli.yaml, register's and refresh's `prints`).
func TestReceiptNamesItsInventory(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	connect := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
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
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, args); exit != 0 {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, exit, &stdout, &stderr)
		}
		return stdout.String()
	}

	t.Run("from an inventory", func(t *testing.T) {
		run(t, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--no-live-listing")
		fixture, err := filepath.Abs("../service/testdata/s3-classes")
		if err != nil {
			t.Fatal(err)
		}

		var bucket apiv1.Storage
		if err := json.Unmarshal([]byte(run(t, "storage", "show", "archive", "-o", "json")), &bucket); err != nil {
			t.Fatal(err)
		}

		bucketID, err := extid.Parse(bucket.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := useFixture(t.Context(), home, extid.StorageID{ID: bucketID}, fixture); err != nil {
			t.Fatal(err)
		}

		var using apiv1.Storage
		if err := json.Unmarshal([]byte(run(t, "storage", "show", "archive", "-o", "json")), &using); err != nil {
			t.Fatal(err)
		}
		if using.InventoryID == nil {
			t.Fatal("archive has no inventory in use after the fixture")
		}

		// The fixture's listing ended at 2026-11-25T12:23:40Z; there is no
		// bucket behind it, so these figures can only be the listing's.
		from := ", from inventory " + *using.InventoryID + " of 2026-11-25 12:23 UTC)\n"

		measured := "Registered:     TIME\n" +
			"Path measured:  2026-11-25 12:23 UTC, inventory " + *using.InventoryID + "\n"
		top := "Path:           archive:top.txt\n" + measured +
			"Kind:           object\nCoverage:       full\nSize:           2.0 KiB\nModified:       2026-01-01 00:00 UTC\n"
		mixed := "Path:           archive:mixed/\n" + measured +
			"Kind:           prefix\nCoverage:       full\nFiles:          3\nSize:           1.0 KiB\nModified:       2026-01-01 00:00 UTC\n"
		for _, c := range []struct {
			command, target, want string
		}{
			{"register", "archive:top.txt", "Registered archive:top.txt (2.0 KiB" + from + top},
			{"refresh", "archive:top.txt", "Refreshed archive:top.txt (2.0 KiB" + from + top},
			{"register", "archive:mixed/", "Registered archive:mixed/ (3 files, 1.0 KiB" + from + mixed},
		} {
			got := run(t, c.command, c.target)
			if receiptRegistrationTime.ReplaceAllString(got, "Registered:     TIME") != c.want {
				t.Errorf("%s printed %q, want %q", c.command, got, c.want)
			}
		}
	})

	t.Run("live", func(t *testing.T) {
		root := testtemp.ResolvedDir(t)
		if err := os.WriteFile(filepath.Join(root, "msg"), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, "storage", "add", root, "--slug", "disk", "--no-refresh")

		// The Filesystem added is the mount that holds root, so the path's
		// spelling under it depends on the machine; its brackets do not.
		target := filepath.Join(root, "msg")

		// The brackets give the file's space on disk, the platform's, as
		// the line On disk: under them does; the line Size: gives its size.
		receipt := func(command, verb, size string) {
			t.Helper()
			got := run(t, command, target)
			line, fields, _ := strings.Cut(got, "\n")
			_, onDisk, _ := strings.Cut(fields, "\nOn disk:")
			onDisk, _, _ = strings.Cut(onDisk, "\n")
			onDisk = strings.TrimSpace(onDisk)
			if onDisk == "" || !strings.HasPrefix(line, verb+" disk:") || !strings.HasSuffix(line, "/msg ("+onDisk+" on disk)") || !strings.Contains(fields, "\nSize:           "+size+"\n") || fields != run(t, "show", target) {
				t.Errorf("%s printed %q, want %s disk:…/msg (ON DISK on disk) followed by show fields with that On disk: and Size: %s", command, got, verb, size)
			}
		}

		receipt("register", "Registered", "3 B")
		if err := os.WriteFile(filepath.Join(root, "msg"), []byte("much-longer"), 0o600); err != nil {
			t.Fatal(err)
		}
		receipt("refresh", "Refreshed", "11 B")
	})
}
