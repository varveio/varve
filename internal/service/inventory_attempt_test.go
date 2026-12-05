// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathlist"
)

// deafListerVariable makes this test binary, started as an inventory's
// swath child, ignore SIGTERM and wait two minutes: a lister that only a
// kill, or its carrier's end, stops. With readyFileVariable set, it writes that file once SIGTERM is
// ignored.
const deafListerVariable = "VARVE_TEST_DEAF_LISTER"

// listThenHangVariable makes this test binary, started as an inventory's
// swath child, list as swath does, write the file readyFileVariable names,
// and wait for SIGTERM: a listing whose whole result is written before it
// is asked to stop.
const listThenHangVariable = "VARVE_TEST_LIST_THEN_HANG"

// listingHelperBucketVariable makes the listing helper
// (carryListingUntilKilled) list the Bucket of that slug, anonymously,
// in place of the Filesystem work.
const listingHelperBucketVariable = "VARVE_TEST_LISTING_HELPER_BUCKET"

func ignoreTermination() {
	signal.Ignore(syscall.SIGTERM)
	if ready := os.Getenv(readyFileVariable); ready != "" {
		if err := os.WriteFile(ready, nil, 0o600); err != nil {
			os.Exit(1)
		}
	}
	// A live timer, so that the runtime never ends the process as one
	// whose every goroutine is asleep.
	time.Sleep(2 * time.Minute)
	os.Exit(1)
}

func listThenHang(ctx context.Context, listing swathlist.Listing) {
	if code := swathlist.RunListing(ctx, listing, os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
	hangUntilTerminated(ctx)
}

// heldS3 is an S3 endpoint that keeps every request waiting until it is
// released, and then answers each listing with one object of 5 bytes.
// asked is closed once the first request has arrived.
type heldS3 struct {
	url     string
	asked   chan struct{}
	release func()
}

func newHeldS3(t *testing.T) *heldS3 {
	t.Helper()
	asked, released := make(chan struct{}), make(chan struct{})
	var askedOnce, releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		askedOnce.Do(func() { close(asked) })
		select {
		case <-released:
		case <-r.Context().Done():
			return
		}
		if r.Method != http.MethodGet {
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-archive</Name><Prefix></Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated><Contents><Key>a.txt</Key><LastModified>2026-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag><Size>5</Size><StorageClass>STANDARD</StorageClass></Contents></ListBucketResult>`)
	}))
	release := func() { releaseOnce.Do(func() { close(released) }) }
	t.Cleanup(server.Close)
	t.Cleanup(release)
	return &heldS3{url: server.URL, asked: asked, release: release}
}

// addHeldBucket adds the Bucket slow, read at the endpoint of provider.
func (record *listerRecord) addHeldBucket(t *testing.T, provider *heldS3) {
	t.Helper()
	body := `{"slug": "slow", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1", "endpoint_url": "` + provider.url + `", "path_style": true}}`
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add slow: %d %v", status, added)
	}
}

func (record *listerRecord) attempt(t *testing.T, id, change string) (int, map[string]any) {
	t.Helper()
	return record.serve(http.MethodPost, "/api/v1/inventories/"+id+"/"+change, "")
}

// inventoryFromChange checks a successful cancel or resume receipt and
// returns its inventory for the caller's state assertions.
func inventoryFromChange(t *testing.T, status int, answer map[string]any, changed bool) map[string]any {
	t.Helper()
	inventory, ok := answer["inventory"].(map[string]any)
	if status != http.StatusOK || !ok || answer["changed"] != changed {
		t.Fatalf("inventory change response = %d %v, want 200 with inventory and changed=%t", status, answer, changed)
	}
	return inventory
}

// startListing creates a listing of the Filesystem work and returns its
// ID once it runs.
func (record *listerRecord) startListing(t *testing.T) string {
	t.Helper()
	status, answer := record.create(t, "{}")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := answer["inventory"].(map[string]any)["id"].(string)
	record.waitFor(t, id, "running")
	return id
}

func skipWithoutSIGTERM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test listers stop on SIGTERM, which Windows does not send")
	}
}

func TestCancelAnswersCancellingAndTheListingEndsCancelled(t *testing.T) {
	skipWithoutSIGTERM(t)
	t.Setenv(hangingListerVariable, "1")
	record := newListerRecord(t)
	id := record.startListing(t)

	status, answer := record.attempt(t, id, "cancel")
	cancelling := inventoryFromChange(t, status, answer, true)
	if cancelling["status"] != "cancelling" || cancelling["cancel_requested_at"] == nil || cancelling["finished_at"] != nil {
		t.Fatalf("cancelInventory = %d %v", status, cancelling)
	}
	cancelled := record.waitFor(t, id, "cancelled", "completed", "interrupted", "failed")
	if cancelled["status"] != "cancelled" || cancelled["result"] != nil || cancelled["resumable"] != false || cancelled["cancel_requested_at"] != cancelling["cancel_requested_at"] {
		t.Fatalf("after the cancel, the inventory reads %v", cancelled)
	}

	status, answer = record.attempt(t, id, "cancel")
	again := inventoryFromChange(t, status, answer, false)
	if again["status"] != "cancelled" || again["finished_at"] != cancelled["finished_at"] || again["cancel_requested_at"] != cancelled["cancel_requested_at"] {
		t.Fatalf("a second cancelInventory = %d %v", status, again)
	}
	status, refused := record.attempt(t, id, "resume")
	wantError(t, "resumeInventory of a cancelled inventory", status, refused, http.StatusConflict, "INVENTORY_NOT_RESUMABLE", map[string]any{"inventory_id": id, "status": "cancelled", "reason": "status"})
}

// TestACancelIsBoundedWhenTheListerIgnoresIt cancels a listing whose
// lister ignores SIGTERM: it is killed once the stop allowance has passed,
// and the inventory ends cancelled instead of staying cancelling.
func TestACancelIsBoundedWhenTheListerIgnoresIt(t *testing.T) {
	skipWithoutSIGTERM(t)
	allowance := listingStopAllowance
	listingStopAllowance = 300 * time.Millisecond
	t.Cleanup(func() { listingStopAllowance = allowance })
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv(deafListerVariable, "1")
	t.Setenv(readyFileVariable, ready)
	record := newListerRecord(t)
	id := record.startListing(t)
	waitForFile(t, ready)

	asked := time.Now()
	status, answer := record.attempt(t, id, "cancel")
	cancelling := inventoryFromChange(t, status, answer, true)
	if cancelling["status"] != "cancelling" {
		t.Fatalf("cancelInventory = %d %v", status, cancelling)
	}
	ended := record.waitFor(t, id, "cancelled", "completed", "interrupted", "failed")
	if ended["status"] != "cancelled" {
		t.Fatalf("a deaf lister's cancelled listing reads %v", ended)
	}
	if waited := time.Since(asked); waited < listingStopAllowance {
		t.Fatalf("the listing ended %v after the cancel, before the allowance: the lister was not deaf", waited)
	}
}

// TestCompletionWinsOverACancel asks a listing to stop once its lister has
// written its whole result: the inventory ends completed, with the time
// the cancel was asked for.
func TestCompletionWinsOverACancel(t *testing.T) {
	skipWithoutSIGTERM(t)
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv(listThenHangVariable, "1")
	t.Setenv(readyFileVariable, ready)
	record := newListerRecord(t)
	id := record.startListing(t)
	waitForFile(t, ready)

	status, answer := record.attempt(t, id, "cancel")
	cancelling := inventoryFromChange(t, status, answer, true)
	if cancelling["status"] != "cancelling" {
		t.Fatalf("cancelInventory = %d %v", status, cancelling)
	}
	ended := record.waitFor(t, id, "cancelled", "completed", "interrupted", "failed")
	if ended["status"] != "completed" || ended["result"] == nil || ended["cancel_requested_at"] == nil {
		t.Fatalf("a listing whose result was whole reads %v", ended)
	}
}

// TestACancelThroughAnotherRecordStopsTheListing cancels, through a second
// backend of the same home, a listing the first carries: the first reads
// the request from the record and stops its lister.
func TestACancelThroughAnotherRecordStopsTheListing(t *testing.T) {
	skipWithoutSIGTERM(t)
	t.Setenv(hangingListerVariable, "1")
	carrier := newListerRecord(t)
	id := carrier.startListing(t)
	other := openListerRecord(t, carrier.home, carrier.work)

	status, answer := other.attempt(t, id, "cancel")
	cancelling := inventoryFromChange(t, status, answer, true)
	if cancelling["status"] != "cancelling" {
		t.Fatalf("cancelInventory through the other record = %d %v", status, cancelling)
	}
	if ended := other.waitFor(t, id, "cancelled", "completed", "interrupted", "failed"); ended["status"] != "cancelled" {
		t.Fatalf("the listing cancelled through the other record reads %v", ended)
	}
}

// TestABucketListingResumesUnderItsIDFromItsCheckpoint lists a Bucket
// through the production constructor while its provider holds the first
// request, stops the process's listings, and resumes the inventory from a
// new record once the provider answers: the same ID completes at its
// second attempt, and its listing counts from the first attempt's
// beginning, the earliest the checkpoint keeps.
func TestABucketListingResumesUnderItsIDFromItsCheckpoint(t *testing.T) {
	skipWithoutSIGTERM(t)
	provider := newHeldS3(t)
	record := newListerRecord(t)
	record.addHeldBucket(t, provider)

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/slow/inventories", `{"anonymous": true}`)
	created, _ := answer["inventory"].(map[string]any)
	if status != http.StatusCreated || created["status"] != "pending" || created["anonymous"] != true {
		t.Fatalf("createInventory of the Bucket = %d %v", status, answer)
	}
	id := created["id"].(string)
	waitClosed(t, provider.asked)
	first := record.waitFor(t, id, "running")["attempt_started_at"].(string)

	_ = record.backend.Lister.Close(context.Background())
	if stopped := record.inventory(t, id); stopped["status"] != "interrupted" || stopped["resumable"] != true {
		t.Fatalf("the stopped listing reads %v", stopped)
	}

	next := openListerRecord(t, record.home, record.work)
	provider.release()
	status, answer = next.attempt(t, id, "resume")
	resumed := inventoryFromChange(t, status, answer, true)
	if resumed["id"] != id || resumed["status"] != "pending" || resumed["attempt"] != 2.0 || resumed["finished_at"] != nil || resumed["anonymous"] != true {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}
	status, refused := next.attempt(t, id, "resume")
	if status != http.StatusConflict {
		t.Fatalf("a second resumeInventory = %d %v", status, refused)
	}

	completed := next.waitFor(t, id, "completed", "failed", "interrupted")
	result, _ := completed["result"].(map[string]any)
	if completed["status"] != "completed" || completed["attempt"] != 2.0 || result == nil || result["file_count"] != 1.0 || result["size_bytes"] != 5.0 {
		t.Fatalf("the resumed listing reads %v", completed)
	}
	started, _ := result["listing_started_at"].(string)
	if started == "" || !earlierOrSame(t, started, first) {
		t.Fatalf("listing_started_at %q is not the first attempt's beginning %s, or earlier", started, first)
	}
}

func earlierOrSame(t *testing.T, a, b string) bool {
	t.Helper()
	at, errA := time.Parse(time.RFC3339Nano, a)
	bt, errB := time.Parse(time.RFC3339Nano, b)
	if errA != nil || errB != nil {
		t.Fatalf("parse %q, %q: %v %v", a, b, errA, errB)
	}
	return !at.After(bt)
}
