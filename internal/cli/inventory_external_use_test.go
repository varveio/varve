// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

func TestExternalFilesystemInventoryUse(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	disk := testtemp.ResolvedDir(t)
	t.Cleanup(localfs.UseMountLocator(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{Point: disk}, nil
	}))
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	run := func(args ...string) (string, string, int) { return noteSession(t, home)(args...) }
	if _, stderr, status := run("storage", "add", disk, "--slug", "lab"); status != 0 {
		t.Fatal(stderr)
	}
	const step = "  to use it: list lab again kept to one filesystem (swath list --one-file-system)\n"
	for _, tc := range []struct {
		tier   string
		marked bool
		reason string
	}{
		{"stat", true, ""},
		{"stat", false, "not_one_filesystem"},
		{"names", false, "unreadable"},
	} {
		t.Run(tc.tier+"/"+tc.reason, func(t *testing.T) {
			location := filepath.Join(testtemp.ResolvedDir(t), "listing")
			if _, err := swath.List(t.Context(), swath.ListOptions{Source: disk, Output: location, Metadata: tc.tier, OneFileSystem: tc.marked}); err != nil {
				t.Fatal(err)
			}
			args := []string{"inventory", "import", "lab", location}
			stdout, stderr, status := run(append(args, "-o", "json")...)
			var receipt apiv1.CreateInventoryResult
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("import: %v, %s", err, stderr)
			}
			item := receipt.Inventory
			wantExit := 0
			if tc.reason != "" {
				wantExit = 1
			}
			if status != wantExit || item.InUse != (tc.reason == "") || (item.UseError == nil) != (tc.reason == "") {
				t.Fatalf("import: exit %d, in use %t, use_error %+v", status, item.InUse, item.UseError)
			}
			if tc.reason != "" && (item.UseError.Code != "INVENTORY_NOT_USABLE" || item.UseError.Details["reason"] != tc.reason) {
				t.Errorf("import use_error = %+v, want INVENTORY_NOT_USABLE/%s", item.UseError, tc.reason)
			}
			if tc.marked {
				if _, stderr, status := run("storage", "edit", "lab", "--no-inventory"); status != 0 {
					t.Fatal(stderr)
				}
			}
			for _, command := range [][]string{{"inventory", "use", item.ID}, args} {
				_, stderr, status := run(command...)
				if status != wantExit || strings.Contains(stderr, step) != (tc.reason == "not_one_filesystem") {
					t.Errorf("%v: exit %d, stderr %q", command, status, stderr)
				}
				if command[1] == "use" && tc.marked {
					stdout, stderr, status := run("inventory", "show", item.ID, "-o", "json")
					var shown apiv1.Inventory
					if err := json.Unmarshal([]byte(stdout), &shown); err != nil || status != 0 || !shown.InUse {
						t.Errorf("after inventory use: want in_use true, got %s %s", stdout, stderr)
					}
				}
				if command[1] == "import" || tc.reason == "" {
					continue
				}
				_, stderr, status = run(append(command, "-o", "json")...)
				var failure apiv1.Error
				if err := json.Unmarshal([]byte(stderr), &failure); err != nil || status != 1 || failure.Error.Code != "INVENTORY_NOT_USABLE" || failure.Error.Details["reason"] != tc.reason {
					t.Errorf("%v: want INVENTORY_NOT_USABLE/%s, got %s", command, tc.reason, stderr)
				}
			}
		})
	}
}
