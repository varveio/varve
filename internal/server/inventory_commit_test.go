// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
)

// commitBody is a request of commitInventory with the members given.
func commitBody(t testing.TB, members map[string]any) string {
	t.Helper()
	body, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// dropListing puts a listing of the record's disk at a new drop-off of
// scratch, and returns its handle and the digest of the manifest.
func (record sendRecord) dropListing(t testing.TB, origin string) (handle, digest string) {
	t.Helper()
	listing := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: record.disk, Output: listing, OneFileSystem: true, Metadata: swathtest.FilesystemListingTier(), Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	handle = record.reserve(t, "scratch", "upload", origin)["handle"].(string)
	for _, name := range []string{"data/part-00000.parquet", "manifest.json"} {
		content, err := os.ReadFile(filepath.Join(listing, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if status, answer := record.putFile(t, "scratch", fileAt(handle, name), octets, strings.NewReader(string(content))); status != http.StatusOK {
			t.Fatalf("uploadDropOffFile %s = %d %v", name, status, answer)
		}
		sum := sha256.Sum256(content)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	}
	return handle, digest
}

const commitScratch = "/storage/scratch/inventories/commit"

func TestCommitInventoryAnswers(t *testing.T) {
	record := newSendRecord(t)
	handle, digest := record.dropListing(t, "imported")
	body := commitBody(t, map[string]any{"handle": handle, "manifest_digest": digest, "imported_from": "/old", "use": false})
	status, first := record.post(t, commitScratch, "application/json", body)
	inventory, _ := first["inventory"].(map[string]any)
	if status != http.StatusCreated || first["created"] != true || inventory["status"] != "running" || inventory["origin"] != "imported" || inventory["imported_from"] != "/old" {
		t.Fatalf("commitInventory = %d %v", status, first)
	}
	ended := record.ended(t, inventory)
	if ended["status"] != "completed" || ended["in_use"] != false {
		t.Fatalf("the inventory ended as %v, want it completed and not in use", ended)
	}
	status, again := record.post(t, commitScratch, "application/json", body)
	if status != http.StatusOK || again["created"] != false || !reflect.DeepEqual(again["inventory"], any(ended)) {
		t.Fatalf("commitInventory again = %d %v, want 200 with %v", status, again, ended)
	}
}

// TestCommitInventoryRefusals is in the order of the operation's checks: each
// request also breaks a later one, but the one whose listing is all sent. A
// location is not built. No refusal commits a drop-off, nor does a commit whose
// listing is not there, which fails.
func TestCommitInventoryRefusals(t *testing.T) {
	record := newSendRecord(t)
	client, digest := record.dropListing(t, "client")
	imported, importedDigest := record.dropListing(t, "imported")
	unsent := record.reserve(t, "scratch", "upload", "imported")["handle"].(string)
	zeros := "sha256:" + strings.Repeat("0", 64)
	field := func(name string) map[string]any { return map[string]any{"field": name} }
	notValid := map[string]any{"field": "handle", "reason": "handle_not_valid"}
	for _, test := range []struct {
		name, storage string
		body          map[string]any
		status        int
		code          string
		details       map[string]any
	}{
		{"an unknown member", "absent", map[string]any{"digest": "x"}, 400, "INVALID_REQUEST", field("digest")},
		{"a null handle", "absent", map[string]any{"handle": nil}, 400, "INVALID_REQUEST", field("handle")},
		{"a null use", "absent", map[string]any{"use": nil}, 400, "INVALID_REQUEST", field("use")},
		{"a handle too long", "absent", map[string]any{"handle": strings.Repeat("h", 513)}, 400, "INVALID_REQUEST", field("handle")},
		{"an empty location", "absent", map[string]any{"location": "", "handle": "x"}, 400, "INVALID_REQUEST", field("location")},
		{"a digest in capitals", "absent", map[string]any{"manifest_digest": strings.ToUpper(zeros)}, 400, "INVALID_REQUEST", field("manifest_digest")},
		{"an empty imported_from", "absent", map[string]any{"imported_from": ""}, 400, "INVALID_REQUEST", field("imported_from")},
		{"an imported_from too long", "absent", map[string]any{"imported_from": strings.Repeat("é", 4097)}, 400, "INVALID_REQUEST", field("imported_from")},
		{"an imported_from with U+0000", "absent", map[string]any{"handle": client, "location": "s3://a/b", "imported_from": "/old\x00"}, 400, "INVALID_REQUEST", field("imported_from")},
		{"U+0000 with a listing sent", "scratch", map[string]any{"handle": imported, "manifest_digest": importedDigest, "imported_from": "\x00/old"}, 400, "INVALID_REQUEST", field("imported_from")},
		{"neither handle nor location", "absent", map[string]any{"imported_from": "/old"}, 400, "INVALID_REQUEST", field("location")},
		{"handle and location", "absent", map[string]any{"handle": "x", "location": "s3://a/b"}, 400, "INVALID_REQUEST", field("location")},
		{"no digest", "absent", map[string]any{"handle": "x"}, 400, "INVALID_REQUEST", field("manifest_digest")},
		{"imported_from beside location", "absent", map[string]any{"location": "s3://a/b", "imported_from": "/old"}, 400, "INVALID_REQUEST", field("imported_from")},
		{"a location of no storage", "absent", map[string]any{"location": "s3://a/b"}, 404, "STORAGE_NOT_FOUND", map[string]any{"storage": "absent"}},
		{"no storage", "absent", map[string]any{"handle": "x", "manifest_digest": zeros}, 404, "STORAGE_NOT_FOUND", map[string]any{"storage": "absent"}},
		{"a handle not issued", "scratch", map[string]any{"handle": "x", "manifest_digest": zeros, "imported_from": "/old"}, 400, "INVALID_REQUEST", notValid},
		{"imported_from of a client's", "scratch", map[string]any{"handle": client, "manifest_digest": zeros, "imported_from": "/old"}, 400, "INVALID_REQUEST", field("imported_from")},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, answer := record.post(t, "/storage/"+test.storage+"/inventories/commit", "application/json", commitBody(t, test.body))
			wantFailure(t, status, answer, test.status, test.code, test.details)
		})
	}
	status, answer := record.post(t, commitScratch, "application/json", commitBody(t, map[string]any{"handle": unsent, "manifest_digest": zeros, "imported_from": strings.Repeat("é", 4096)}))
	if status != http.StatusCreated {
		t.Fatalf("the commit of nothing sent = %d %v, want 201", status, answer)
	}
	ended := record.ended(t, answer["inventory"].(map[string]any))
	failure, _ := ended["error"].(map[string]any)
	if ended["status"] != "failed" || failure["code"] != "INVALID_INVENTORY" || !reflect.DeepEqual(failure["details"], map[string]any{"storage_id": record.id, "location": nil, "reason": "not_a_listing"}) {
		t.Fatalf("the commit of nothing sent ended as %v, want it failed as not_a_listing", ended)
	}
	for handle, digest := range map[string]string{client: digest, imported: importedDigest} {
		status, answer := record.post(t, commitScratch, "application/json", commitBody(t, map[string]any{"handle": handle, "manifest_digest": digest}))
		if status != http.StatusCreated {
			t.Fatalf("the handle after its refusals = %d %v, want 201", status, answer)
		}
		if ended := record.ended(t, answer["inventory"].(map[string]any)); ended["status"] != "completed" {
			t.Fatalf("the inventory of the handle after its refusals ended as %v, want it completed", ended)
		}
	}
}

// ended reads inventory until its commit has ended.
func (record sendRecord) ended(t *testing.T, inventory map[string]any) map[string]any {
	t.Helper()
	return swathtest.WaitEnded(t, func(_, target, _ string) (int, map[string]any) {
		return httpGet(t, record.url+strings.TrimPrefix(target, "/api/v1"))
	}, inventory["id"].(string))
}

func TestCommitInventoryNeedsDropOffs(t *testing.T) {
	record := openSendRecord(t, nil, func(backend *server.Backend) { backend.DropOffs = nil })
	status, answer := record.post(t, commitScratch, "application/json", commitBody(t, map[string]any{"handle": "x", "manifest_digest": "sha256:" + strings.Repeat("0", 64)}))
	wantFailure(t, status, answer, 501, "NOT_IMPLEMENTED", nil)
}
