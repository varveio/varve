// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
)

// Client path refreshes record observations only and do not update the
// inventory in use.

// TestReadOnClientPublishesObservationsAndNotesInventoryNotUpdated refreshes a
// registered folder on a client disk that has an inventory in use. The path's
// observation updates, inventory_id is nil, and human output notes on stderr
// that the inventory in use was not updated. An unregistered folder is
// PATH_NOT_REGISTERED.
func TestReadOnClientPublishesObservationsAndNotesInventoryNotUpdated(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	served, seen := proxied(t, listener, nil)
	run := func(args ...string) commandRun { return runAgainstOn(t, h, served, args...) }
	if sent := run("refresh", "scratch:"); sent.exit != 0 {
		t.Fatalf("refresh scratch: = %+v", sent)
	}
	scratch := storageID(t, served, "scratch")

	// Unregistered folder is refused even when an inventory is in use.
	unregistered := run("refresh", "scratch:a", "-o", "json")
	if code, _ := errorCode(t, unregistered); unregistered.exit != 1 || code != "PATH_NOT_REGISTERED" {
		t.Fatalf("refresh scratch:a (not registered) = %+v, want PATH_NOT_REGISTERED", unregistered)
	}

	if registered := run("register", "scratch:a", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register scratch:a = %+v", registered)
	}
	if err := os.WriteFile(filepath.Join(disks[0], "a", "two"), []byte("two bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	// JSON output reports updated observation with inventory_id nil.
	refreshedJSON := run("refresh", "scratch:a", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshedJSON.stdout), &result); err != nil || refreshedJSON.exit != 0 {
		t.Fatalf("refresh scratch:a -o json = %+v", refreshedJSON)
	}
	if result.Registration == nil || result.Registration.Observation == nil || result.Registration.Observation.Subtree.FileCount != 2 || result.InventoryID != nil {
		t.Errorf("refresh scratch:a = %s, want 2 files and nil inventory_id", refreshedJSON.stdout)
	}

	// Human output notes on stderr that the inventory in use was not updated.
	refreshed := run("refresh", "scratch:a")
	if refreshed.exit != 0 || !strings.Contains(refreshed.stderr, "the inventory in use was not updated") {
		t.Errorf("refresh scratch:a = %+v, want stderr note that the inventory in use was not updated", refreshed)
	}
	if count := seen.asked("POST /api/v1/storage/" + scratch + "/inventories/commit"); count != 1 {
		t.Errorf("the disk's listing was sent %d times, want once", count)
	}
}

// TestBucketReadOnClientPublishesObservationsOnly refreshes a registered prefix
// of a Bucket read by the client. The server never reads the Bucket, and human
// output notes when an inventory in use was not updated.
func TestBucketReadOnClientPublishesObservationsOnly(t *testing.T) {
	store, served, seen := bucketHereRecord(t)
	run := func(args ...string) commandRun { return runAgainst(t, served, args...) }
	if sent := run("refresh", "lake:"); sent.exit != 0 {
		t.Fatalf("refresh lake: = %+v", sent)
	}
	if registered := run("register", "lake:logs/", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register lake:logs/ = %+v", registered)
	}

	store.Put("logs/c", 7, "STANDARD")
	refreshed := run("refresh", "lake:logs/")
	if refreshed.exit != 0 || !strings.Contains(refreshed.stderr, "the inventory in use was not updated") {
		t.Fatalf("refresh lake:logs/ = %+v, want success with inventory-not-updated note", refreshed)
	}

	shown := run("show", "lake:logs/", "-o", "json")
	var path apiv1.Path
	if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || shown.exit != 0 {
		t.Fatalf("show lake:logs/ = %+v", shown)
	}
	if path.Observation == nil || path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 3 {
		t.Errorf("show lake:logs/ = %s, want 3 objects observed", shown.stdout)
	}

	lake := storageID(t, served, "lake")
	if count := seen.asked("POST /api/v1/storage/" + lake + "/path/refresh"); count != 0 {
		t.Errorf("the server was asked to read the Bucket %d times", count)
	}
}

// TestReadsOfABucketReadOnClient checks ls, du and summary of a Bucket read by
// the client: --live is refused before anything is read with an inventory
// create step, --refresh on a registered prefix exits 1 noting the inventory in
// use was not updated, and the server never reads the Bucket.
func TestReadsOfABucketReadOnClient(t *testing.T) {
	_, served, seen := bucketHereRecord(t)
	run := func(args ...string) commandRun { return runAgainst(t, served, args...) }
	if sent := run("refresh", "lake:"); sent.exit != 0 {
		t.Fatalf("refresh lake: = %+v", sent)
	}
	if registered := run("register", "lake:logs/", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register lake:logs/ = %+v", registered)
	}

	for _, command := range []string{"ls", "du", "summary"} {
		if live := run(command, "lake:logs/", "--live"); live.exit != 1 || !strings.Contains(live.stderr, "inventory create") {
			t.Errorf("%s lake:logs/ --live = %+v, want a refusal with an inventory create step", command, live)
		}
		if refreshed := run(command, "lake:logs/", "--refresh"); refreshed.exit != 1 || !strings.Contains(refreshed.stderr, "inventory in use was not updated") {
			t.Errorf("%s lake:logs/ --refresh = %+v, want exit 1 noting inventory in use was not updated", command, refreshed)
		}
	}

	lake := storageID(t, served, "lake")
	for _, query := range seen.queries {
		if strings.Contains(query, "/storage/"+lake+"/") && strings.Contains(query, "source=live") || strings.HasPrefix(query, "POST /api/v1/storage/"+lake+"/path/refresh?") {
			t.Errorf("the server was asked to read the Bucket: %s", query)
		}
	}
}

// TestReadRefreshOnTheMachineOfADisk checks that ls --refresh with no
// inventory gives the step that makes one, and on a registered file is refused
// before anything is read.
func TestReadRefreshOnTheMachineOfADisk(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	runAgainstOn(t, h, listener, "ls", "scratch:a", "--refresh").check(t, commandRun{
		stderr: "error: scratch has no inventory in use\n  to take an inventory: varve inventory create scratch\n", exit: 1})

	if sent := runAgainstOn(t, h, listener, "refresh", "scratch:"); sent.exit != 0 {
		t.Fatalf("refresh scratch: = %+v", sent)
	}
	if registered := runAgainstOn(t, h, listener, "register", "scratch:b", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register scratch:b = %+v", registered)
	}
	before := runAgainstOn(t, h, listener, "show", "scratch:b", "-o", "json")

	listed := runAgainstOn(t, h, listener, "ls", "scratch:b", "--refresh")
	if listed.exit == 0 || !strings.Contains(listed.stderr, "folder") {
		t.Errorf("ls scratch:b --refresh = %+v, want a refusal for a path that is not a folder", listed)
	}
	if after := runAgainstOn(t, h, listener, "show", "scratch:b", "-o", "json"); after.stdout != before.stdout {
		t.Errorf("scratch:b after a refused --refresh = %s, want %s", after.stdout, before.stdout)
	}
}
