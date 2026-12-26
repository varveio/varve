// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// gatedS3 is an S3 endpoint whose Bucket holds a.txt, of 5 bytes, for
// any reader, and secret.txt, of 7 bytes, only for a credentialed one.
// Every request waits until the endpoint is released; asked is closed
// once the first request has arrived.
type gatedS3 struct {
	url     string
	asked   chan struct{}
	release func()
}

func newGatedS3(t *testing.T) *gatedS3 {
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

		objects := []s3Object{{"a.txt", 5}}
		if r.Header.Get("Authorization") != "" {
			objects = append(objects, s3Object{"secret.txt", 7})
		}
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, s3Page(objects, r.URL.Query().Get("start-after")))
	}))
	release := func() { releaseOnce.Do(func() { close(released) }) }
	t.Cleanup(server.Close)
	t.Cleanup(release)
	return &gatedS3{url: server.URL, asked: asked, release: release}
}

type s3Object struct {
	key  string
	size int
}

// s3Page is the one ListObjectsV2 page of the objects whose keys sort
// after startAfter.
func s3Page(objects []s3Object, startAfter string) string {
	var contents strings.Builder
	for _, object := range objects {
		if object.key > startAfter {
			fmt.Fprintf(&contents, `<Contents><Key>%s</Key><LastModified>2026-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, object.key, object.size)
		}
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-archive</Name><Prefix></Prefix><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>` + contents.String() + `</ListBucketResult>`
}

// stoppedBucketListing adds the Bucket paged of provider, recorded
// anonymous when anonymous, starts its listing, and stops the process's
// listings once the provider has been asked, so that the inventory is
// interrupted with a checkpoint. It returns the record and the inventory's
// ID.
func stoppedBucketListing(t *testing.T, provider *gatedS3, anonymous bool) (*listerRecord, string) {
	t.Helper()
	skipWithoutSIGTERM(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "nobody")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "nothing")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	record := newListerRecord(t)
	body := `{"slug": "paged", "uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "` + provider.url + `", "path_style": true}}`
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", body); status != http.StatusCreated {
		t.Fatalf("add paged: %d %v", status, added)
	}
	if anonymous {
		record.setAnonymous(t, true)
	}

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/paged/inventories", "{}")
	created, _ := answer["inventory"].(map[string]any)
	if status != http.StatusCreated || created["anonymous"] != anonymous {
		t.Fatalf("createInventory of the Bucket = %d %v", status, answer)
	}
	id := created["id"].(string)
	waitClosed(t, provider.asked)
	record.WaitFor(t, id, "running")

	_ = record.backend.Lister.Close(context.Background())
	if stopped := record.Inventory(t, id); stopped["status"] != "interrupted" || stopped["resumable"] != true {
		t.Fatalf("the stopped listing reads %v", stopped)
	}
	if !record.checkpointed(t, "paged", id) {
		t.Fatal("the stopped listing left no checkpoint")
	}
	return record, id
}

// setAnonymous records the Bucket paged anonymous or not.
func (record *listerRecord) setAnonymous(t *testing.T, anonymous bool) {
	t.Helper()
	body := fmt.Sprintf(`{"anonymous": %t}`, anonymous)
	if status, edited := record.serve(http.MethodPatch, "/api/v1/storage/paged", body); status != http.StatusOK || edited["anonymous"] != anonymous {
		t.Fatalf("updateStorage = %d %v", status, edited)
	}
}

// TestAResumeAfterTheBucketIsMadeAnonymousListsWithCredentials lists a
// Bucket with credentials until its checkpoint is written, stops the
// process's listings, makes the Bucket anonymous and resumes once the
// provider answers: the attempt lists in the mode the inventory records,
// so its result holds what only a credentialed reader sees and the
// inventory says it is not anonymous.
func TestAResumeAfterTheBucketIsMadeAnonymousListsWithCredentials(t *testing.T) {
	provider := newGatedS3(t)
	record, id := stoppedBucketListing(t, provider, false)

	next := openListerRecord(t, record.home, record.work)
	next.setAnonymous(t, true)
	provider.release()
	status, answer := next.attempt(t, id, "resume")
	resumed := inventoryFromChange(t, status, answer, true)
	if resumed["attempt"] != 2.0 || resumed["anonymous"] != false {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}

	completed := next.WaitFor(t, id, "completed", "failed", "interrupted")
	result, _ := completed["result"].(map[string]any)
	if completed["status"] != "completed" || completed["anonymous"] != false || result == nil || result["file_count"] != 2.0 || result["size_bytes"] != 12.0 {
		t.Fatalf("the resumed listing reads %v", completed)
	}
}

// TestAResumeAfterTheBucketIsMadeCredentialedListsAnonymously lists a
// Bucket recorded anonymous until its checkpoint is written, stops the
// process's listings, records the Bucket credentialed and resumes: the
// attempt lists in the mode the inventory records, so its result holds
// nothing that only a credentialed reader sees and the inventory says
// anonymous.
func TestAResumeAfterTheBucketIsMadeCredentialedListsAnonymously(t *testing.T) {
	provider := newGatedS3(t)
	record, id := stoppedBucketListing(t, provider, true)

	next := openListerRecord(t, record.home, record.work)
	next.setAnonymous(t, false)
	provider.release()
	status, answer := next.attempt(t, id, "resume")
	resumed := inventoryFromChange(t, status, answer, true)
	if resumed["attempt"] != 2.0 || resumed["anonymous"] != true {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}

	completed := next.WaitFor(t, id, "completed", "failed", "interrupted")
	result, _ := completed["result"].(map[string]any)
	if completed["status"] != "completed" || completed["anonymous"] != true || result == nil || result["file_count"] != 1.0 || result["size_bytes"] != 5.0 {
		t.Fatalf("the resumed listing reads %v", completed)
	}
}

// TestAResumeWhoseCredentialsAreGoneFails lists a Bucket with credentials
// until its checkpoint is written, stops the process's listings, takes the
// credentials from the server's environment, makes the Bucket anonymous
// and resumes: the attempt still asks for credentials, so the inventory
// fails with access_denied and says it is not anonymous, and nothing is
// listed without them.
func TestAResumeWhoseCredentialsAreGoneFails(t *testing.T) {
	provider := newGatedS3(t)
	record, id := stoppedBucketListing(t, provider, false)
	missing := t.TempDir() + "/missing"
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", missing)
	t.Setenv("AWS_CONFIG_FILE", missing)

	next := openListerRecord(t, record.home, record.work)
	next.setAnonymous(t, true)
	provider.release()
	status, answer := next.attempt(t, id, "resume")
	resumed := inventoryFromChange(t, status, answer, true)
	if resumed["anonymous"] != false {
		t.Fatalf("resumeInventory = %d %v", status, resumed)
	}

	failed := next.WaitFor(t, id, "completed", "failed", "interrupted")
	cause, _ := failed["error"].(map[string]any)
	details, _ := cause["details"].(map[string]any)
	if failed["status"] != "failed" || failed["anonymous"] != false || cause["code"] != "LISTING_FAILED" || details["reason"] != "access_denied" {
		t.Fatalf("the resumed listing reads %v", failed)
	}
}

// checkpointed reports whether the folder of the inventory id, of the
// storage slug names, holds a checkpoint that a resume carries on from.
func (record *listerRecord) checkpointed(t *testing.T, slug, id string) bool {
	t.Helper()
	_, answer := record.serve(http.MethodGet, "/api/v1/storage/"+slug, "")
	storageID, err := extid.ParseStorageID(answer["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	inventoryID, err := extid.ParseInventoryID(id)
	if err != nil {
		t.Fatal(err)
	}

	process, err := listingRunner(record.home, nil).Reopen(storageID, inventoryID.Payload)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	return process.Checkpointed()
}

// TestResumeAnswersAnActiveListingBeforeAnotherMachine resumes an
// interrupted inventory of a Filesystem that both has another listing
// running and is now of another machine: resumeInventory's check 3 comes
// before its check 4, so the answer is INVENTORY_ACTIVE, not
// ON_OTHER_MACHINE.
func TestResumeAnswersAnActiveListingBeforeAnotherMachine(t *testing.T) {
	skipWithoutSIGTERM(t)
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	t.Setenv(hangingListerVariable, "1")
	record.startListing(t)

	storageID, err := extid.ParseStorageID(record.Inventory(t, id)["storage_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, storageID.Payload, "elsewhere")

	status, answer := record.attempt(t, id, "resume")
	swathtest.WantError(t, "resumeInventory of a listed Filesystem of another machine", status, answer, http.StatusConflict, "INVENTORY_ACTIVE", nil)
}
