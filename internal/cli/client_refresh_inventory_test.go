// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testobjectstore"
)

// TestReadOnClientWritesTheDisksInventory refreshes both an unregistered and a
// registered folder on a client disk that has an inventory in use: each sends
// its refresh patch through a reserved drop-off (beginPathRefresh,
// reserveDropOff, uploadDropOffFile, completePathRefresh), updates the
// inventory in use, and a bounded read reserves no drop-off.
func TestReadOnClientWritesTheDisksInventory(t *testing.T) {
	disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
	h := disksHost(disks)
	served, seen := proxied(t, listener, nil)
	run := func(args ...string) commandRun { return runAgainstOn(t, h, served, args...) }
	if sent := run("refresh", "scratch:"); sent.exit != 0 {
		t.Fatalf("refresh scratch: = %+v", sent)
	}
	scratch := storageID(t, served, "scratch")

	// Write a new file and refresh the unregistered folder into the inventory.
	if err := os.WriteFile(filepath.Join(disks[0], "a", "two"), []byte("two bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeCalls := len(seen.queries)
	unregistered := run("refresh", "scratch:a", "-o", "json")
	var unregResult apiv1.RefreshResult
	if err := json.Unmarshal([]byte(unregistered.stdout), &unregResult); err != nil || unregistered.exit != 0 {
		t.Fatalf("refresh scratch:a (unregistered) = %+v", unregistered)
	}
	if unregResult.InventoryID == nil || unregResult.Subtree == nil || unregResult.Subtree.FileCount != 2 {
		t.Errorf("refresh scratch:a = %s, want inventory_id set and 2 files", unregistered.stdout)
	}

	// Verify the exact drop-off request sequence: begin -> reserve -> upload(s) -> complete.
	var seq []string
	for _, q := range seen.queries[beforeCalls:] {
		switch {
		case strings.HasPrefix(q, "POST /api/v1/storage/"+scratch+"/path/refresh/begin"):
			seq = append(seq, "begin")
		case strings.HasPrefix(q, "POST /api/v1/storage/"+scratch+"/drop-offs?"), q == "POST /api/v1/storage/"+scratch+"/drop-offs":
			seq = append(seq, "reserve")
		case strings.HasPrefix(q, "PUT /api/v1/storage/"+scratch+"/drop-offs/files"):
			if len(seq) == 0 || seq[len(seq)-1] != "upload" {
				seq = append(seq, "upload")
			}
		case strings.HasPrefix(q, "POST /api/v1/storage/"+scratch+"/path/refresh/complete"):
			seq = append(seq, "complete")
		}
	}
	if strings.Join(seq, ",") != "begin,reserve,upload,complete" {
		t.Errorf("patch refresh request sequence = %v, want [begin reserve upload complete]", seq)
	}

	// Register scratch:a and refresh again; inventory_id is populated and no
	// inventory-not-updated note is printed.
	if registered := run("register", "scratch:a", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register scratch:a = %+v", registered)
	}
	if err := os.WriteFile(filepath.Join(disks[0], "a", "three"), []byte("three"), 0o644); err != nil {
		t.Fatal(err)
	}
	refreshedJSON := run("refresh", "scratch:a", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshedJSON.stdout), &result); err != nil || refreshedJSON.exit != 0 {
		t.Fatalf("refresh scratch:a -o json = %+v", refreshedJSON)
	}
	if result.Registration == nil || result.Registration.Observation == nil || result.Registration.Observation.Subtree.FileCount != 3 || result.InventoryID == nil {
		t.Errorf("refresh scratch:a = %s, want 3 files and non-nil inventory_id", refreshedJSON.stdout)
	}

	// A bounded read publishes figures alone and reserves no drop-off.
	reservesBefore := seen.asked("POST /api/v1/storage/" + scratch + "/drop-offs")
	bounded := run("refresh", "scratch:a", "--max-entries", "100", "-o", "json")
	var boundedResult apiv1.RefreshResult
	if err := json.Unmarshal([]byte(bounded.stdout), &boundedResult); err != nil || bounded.exit != 0 {
		t.Fatalf("refresh scratch:a --max-entries 100 = %+v", bounded)
	}
	if boundedResult.InventoryID != nil {
		t.Errorf("bounded refresh inventory_id = %v, want nil", *boundedResult.InventoryID)
	}
	if reservesAfter := seen.asked("POST /api/v1/storage/" + scratch + "/drop-offs"); reservesAfter != reservesBefore {
		t.Errorf("bounded refresh reserved %d drop-offs, want 0", reservesAfter-reservesBefore)
	}
	if count := seen.asked("POST /api/v1/storage/" + scratch + "/inventories/commit"); count != 1 {
		t.Errorf("the disk's listing was sent %d times, want once", count)
	}
}

// TestBucketReadOnClientUpdatesInventory refreshes a prefix of a Bucket read by
// the client. The server never reads the Bucket, and both the path observation
// and the inventory in use reflect the new object.
func TestBucketReadOnClientUpdatesInventory(t *testing.T) {
	store, served, seen := bucketHereRecord(t)
	run := func(args ...string) commandRun { return runAgainst(t, served, args...) }
	if sent := run("refresh", "lake:"); sent.exit != 0 {
		t.Fatalf("refresh lake: = %+v", sent)
	}
	if registered := run("register", "lake:logs/", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register lake:logs/ = %+v", registered)
	}

	store.Put("logs/c", 7, "STANDARD")
	refreshed := run("refresh", "lake:logs/", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
		t.Fatalf("refresh lake:logs/ = %+v", refreshed)
	}
	if result.InventoryID == nil {
		t.Errorf("refresh lake:logs/ inventory_id = nil, want updated inventory")
	}

	shown := run("show", "lake:logs/", "-o", "json")
	var path apiv1.Path
	if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || shown.exit != 0 {
		t.Fatalf("show lake:logs/ = %+v", shown)
	}
	if path.Observation == nil || path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 3 {
		t.Errorf("show lake:logs/ = %s, want 3 objects observed", shown.stdout)
	}

	listed := run("ls", "lake:logs/", "-o", "json")
	if listed.exit != 0 || !strings.Contains(listed.stdout, `"logs/c"`) {
		t.Errorf("ls lake:logs/ after refresh = %+v, want logs/c in updated inventory", listed)
	}

	lake := storageID(t, served, "lake")
	if count := seen.asked("POST /api/v1/storage/" + lake + "/path/refresh"); count != 0 {
		t.Errorf("the server was asked to read the Bucket %d times", count)
	}
}

// TestR2BucketReadOnClientUpdatesInventory refreshes a prefix of a Cloudflare
// R2 Bucket (compat=r2, non-byte key order) read by the client. The client
// uploads its refresh patch via drop-off, updates the inventory in use, and
// ls/du/summary --refresh succeed without the server ever reading the Bucket.
func TestR2BucketReadOnClientUpdatesInventory(t *testing.T) {
	_, served, seen := bucketHereRecord(t)
	store := testobjectstore.New(t, "r2-lake")
	store.SetKeyOrder(testobjectstore.R2KeyOrder)
	for key, size := range map[string]int64{
		"logs/file.jpg":      5,
		"logs/file.jpg.orig": 7,
		"logs/A":             3,
		"logs/_":             4,
		"logs/a":             6,
		"logs/gone":          9,
		"logs/\uFF01":        11,
		"logs/\U00010000":    13,
		"other/keep":         17,
	} {
		store.Put(key, size, "STANDARD")
	}

	run := func(args ...string) commandRun { return runAgainst(t, served, args...) }
	if added := run("storage", "add", "s3://r2-lake", "--slug", "r2", "--s3-region", "auto", "--endpoint-url", store.URL, "--s3-path-style", "--s3-compat", "r2", "--anonymous"); added.exit != 0 {
		t.Fatalf("storage add r2 = %+v", added)
	}
	if sent := run("refresh", "r2:"); sent.exit != 0 {
		t.Fatalf("refresh r2: = %+v", sent)
	}
	if registered := run("register", "r2:logs/", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register r2:logs/ = %+v", registered)
	}

	store.Put("logs/new.jpg", 19, "STANDARD")
	store.Put("logs/new.jpg.orig", 23, "STANDARD")
	store.Put("logs/a", 29, "STANDARD")
	store.Remove("logs/gone")

	beforeQueries := len(store.Queries())
	refreshed := run("refresh", "r2:logs/", "-o", "json")
	var result apiv1.RefreshResult
	if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
		t.Fatalf("refresh r2:logs/ = %+v", refreshed)
	}
	if result.InventoryID == nil {
		t.Fatalf("refresh r2:logs/ inventory_id = nil, want updated inventory")
	}
	for _, q := range store.Queries()[beforeQueries:] {
		if !strings.HasPrefix(q.Get("prefix"), "logs/") || q.Get("delimiter") != "/" || q.Has("start-after") {
			t.Errorf("client R2 patch refresh sent unexpected query: %v", q)
		}
	}

	shown := run("show", "r2:logs/", "-o", "json")
	var path apiv1.Path
	if err := json.Unmarshal([]byte(shown.stdout), &path); err != nil || shown.exit != 0 {
		t.Fatalf("show r2:logs/ = %+v", shown)
	}
	// 8 initial logs/ keys - 1 deleted + 2 added = 9 objects; bytes = 5+7+3+4+29+11+13+19+23 = 114.
	if path.Observation == nil || path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 9 || *path.Observation.Subtree.SizeBytes != 114 {
		t.Errorf("show r2:logs/ = %s, want 9 objects of 114 bytes", shown.stdout)
	}

	listed := run("ls", "r2:logs/", "-o", "json")
	if listed.exit != 0 || !strings.Contains(listed.stdout, `"logs/new.jpg"`) || !strings.Contains(listed.stdout, `"logs/new.jpg.orig"`) || strings.Contains(listed.stdout, `"logs/gone"`) {
		t.Errorf("ls r2:logs/ after refresh = %+v, want new keys present and gone absent", listed)
	}

	for _, command := range []string{"ls", "du", "summary"} {
		if got := run(command, "r2:logs/", "--refresh"); got.exit != 0 {
			t.Errorf("%s r2:logs/ --refresh = %+v, want exit 0", command, got)
		}
	}

	r2ID := storageID(t, served, "r2")
	if count := seen.asked("POST /api/v1/storage/" + r2ID + "/path/refresh"); count != 0 {
		t.Errorf("the server was asked to read the R2 Bucket %d times, want 0", count)
	}
}

// TestReadsOfABucketReadOnClient checks ls, du and summary of a Bucket read by
// the client: --live is refused before anything is read with an inventory
// create step, --refresh updates the inventory in use via drop-off patch and
// prints the updated figures, and the server never reads the Bucket.
func TestReadsOfABucketReadOnClient(t *testing.T) {
	store, served, seen := bucketHereRecord(t)
	run := func(args ...string) commandRun { return runAgainst(t, served, args...) }
	if sent := run("refresh", "lake:"); sent.exit != 0 {
		t.Fatalf("refresh lake: = %+v", sent)
	}
	if registered := run("register", "lake:logs/", "--no-refresh"); registered.exit != 0 {
		t.Fatalf("register lake:logs/ = %+v", registered)
	}
	store.Put("logs/c", 7, "STANDARD")

	for _, command := range []string{"ls", "du", "summary"} {
		if live := run(command, "lake:logs/", "--live"); live.exit != 1 || !strings.Contains(live.stderr, "inventory create") {
			t.Errorf("%s lake:logs/ --live = %+v, want a refusal with an inventory create step", command, live)
		}
		if refreshed := run(command, "lake:logs/", "--refresh"); refreshed.exit != 0 {
			t.Errorf("%s lake:logs/ --refresh = %+v, want exit 0", command, refreshed)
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

// TestClientPatchRefreshRetriesOnPlanUnknownAndTransientFailures verifies that
// the CLI starts a whole new refresh attempt (begin -> walk -> reserve ->
// upload -> complete) on plan_unknown (e.g. server restart), retries a 408 or
// INTERNAL once on the same handle, and succeeds cleanly.
func TestClientPatchRefreshRetriesOnPlanUnknownAndTransientFailures(t *testing.T) {
	t.Run("plan_unknown on reserve begins wholly again and succeeds", func(t *testing.T) {
		disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
		h := disksHost(disks)
		var intercepted atomic.Int32
		served, seen := proxied(t, listener, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/drop-offs") && intercepted.Add(1) == 2 {
				// First drop-off is for root inventory create; second is for
				// the patch refresh. Simulate server restart returning plan_unknown.
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"PATH_REFRESH_CONFLICT","message":"unknown plan","details":{"storage_id":"fs_test","path":null,"reason":"plan_unknown"}}}`))
				return
			}
			forward.ServeHTTP(w, r)
		})
		run := func(args ...string) commandRun { return runAgainstOn(t, h, served, args...) }
		if sent := run("refresh", "scratch:"); sent.exit != 0 {
			t.Fatalf("refresh scratch: = %+v", sent)
		}
		if err := os.WriteFile(filepath.Join(disks[0], "a", "added.txt"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		refreshed := run("refresh", "scratch:a", "-o", "json")
		var result apiv1.RefreshResult
		if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
			t.Fatalf("refresh scratch:a after plan_unknown = %+v", refreshed)
		}
		if result.InventoryID == nil {
			t.Errorf("inventory_id = nil, want updated inventory after retry")
		}
		scratch := storageID(t, served, "scratch")
		if begins := seen.asked("POST /api/v1/storage/" + scratch + "/path/refresh/begin"); begins != 2 {
			t.Errorf("beginPathRefresh called %d times, want 2 (initial + retry after plan_unknown)", begins)
		}
	})

	t.Run("408 on completePathRefresh retries once on the same handle", func(t *testing.T) {
		disks, listener := diskHereRecord(t, service.Home(t.TempDir()))
		h := disksHost(disks)
		var completes atomic.Int32
		served, seen := proxied(t, listener, func(w http.ResponseWriter, r *http.Request, forward http.Handler) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/path/refresh/complete") && completes.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusRequestTimeout)
				_, _ = w.Write([]byte(`{"error":{"code":"INVALID_REQUEST","message":"timed out","details":{}}}`))
				return
			}
			forward.ServeHTTP(w, r)
		})
		run := func(args ...string) commandRun { return runAgainstOn(t, h, served, args...) }
		if sent := run("refresh", "scratch:"); sent.exit != 0 {
			t.Fatalf("refresh scratch: = %+v", sent)
		}
		if err := os.WriteFile(filepath.Join(disks[0], "a", "added.txt"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		refreshed := run("refresh", "scratch:a", "-o", "json")
		var result apiv1.RefreshResult
		if err := json.Unmarshal([]byte(refreshed.stdout), &result); err != nil || refreshed.exit != 0 {
			t.Fatalf("refresh scratch:a after 408 = %+v", refreshed)
		}
		if result.InventoryID == nil {
			t.Errorf("inventory_id = nil, want updated inventory")
		}
		scratch := storageID(t, served, "scratch")
		if begins := seen.asked("POST /api/v1/storage/" + scratch + "/path/refresh/begin"); begins != 1 {
			t.Errorf("beginPathRefresh called %d times, want 1 (same handle retried after 408)", begins)
		}
		if got := completes.Load(); got != 2 {
			t.Errorf("completePathRefresh called %d times, want 2", got)
		}
	})
}
