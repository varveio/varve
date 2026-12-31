// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/server"
)

// TestAReceivedInventoryIsShownAtNoFolder serves a record kept on no
// machine's disk, as a host does. A listing sent for a Filesystem of another
// machine is received and put in use, taken out of use and put in use again.
// Alone, in the list and in the storage's inventory_use, alone and in the list
// of storage, it is shown at /inventories/<storage>/<inventory>. No answer
// names ListingHome.
func TestAReceivedInventoryIsShownAtNoFolder(t *testing.T) {
	record := openSendRecord(t, nil, func(backend *server.Backend) { backend.NoHome, backend.Home = true, "" })
	answers := []map[string]any{}
	call := func(method, route, media, body string) (int, map[string]any) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, record.url+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if media != "" {
			request.Header.Set("Content-Type", media)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		text, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		var answer map[string]any
		if err := json.Unmarshal(text, &answer); err != nil {
			t.Fatalf("%s %s: %d %s: %v", method, route, response.StatusCode, text, err)
		}
		answers = append(answers, answer)
		return response.StatusCode, answer
	}
	shownAt := func(id string) string {
		return "/inventories/" + record.id + "/" + id
	}

	handle, digest := record.dropListing(t, "client")
	status, sent := call(http.MethodPost, commitScratch, "application/json", commitBody(t, map[string]any{"handle": handle, "manifest_digest": digest}))
	received, _ := sent["inventory"].(map[string]any)
	if status != http.StatusCreated || received["origin"] != "client" || received["files_kept"] != "in_record" {
		t.Fatalf("commitInventory = %d %v", status, sent)
	}
	id := received["id"].(string)
	if ended := record.ended(t, received); ended["status"] != "completed" {
		t.Fatalf("the inventory ended as %v, want it completed", ended)
	}
	if info, err := os.Stat(filepath.Join(record.backend.ListingHome, "inventories", record.id, id)); err != nil || !info.IsDir() {
		t.Fatalf("the received listing's folder: %v", err)
	}
	if received["location"] != shownAt(id) {
		t.Fatalf("commitInventory shows %v, want it at %s", received, shownAt(id))
	}

	status, scratch := call(http.MethodPatch, "/storage/scratch", "application/merge-patch+json", `{"inventory_id": null}`)
	detachedID, hasID := scratch["inventory_id"]
	detachedUse, hasUse := scratch["inventory_use"]
	if status != http.StatusOK || !hasID || detachedID != nil || !hasUse || detachedUse != nil {
		t.Fatalf("updateStorage null = %d %v, want inventory_id and inventory_use null", status, scratch)
	}
	status, scratch = call(http.MethodPatch, "/storage/scratch", "application/merge-patch+json", `{"inventory_id": "`+id+`"}`)
	if use, _ := scratch["inventory_use"].(map[string]any); status != http.StatusOK || scratch["inventory_id"] != id || use["location"] != shownAt(id) {
		t.Fatalf("updateStorage %s = %d %v, want it in use, shown at %s", id, status, scratch, shownAt(id))
	}

	status, scratch = call(http.MethodGet, "/storage/scratch", "", "")
	if use, _ := scratch["inventory_use"].(map[string]any); status != http.StatusOK || scratch["inventory_id"] != id || use["location"] != shownAt(id) {
		t.Fatalf("getStorage = %d %v, want %s in use at %s", status, scratch, id, shownAt(id))
	}
	status, inventory := call(http.MethodGet, "/inventories/"+id, "", "")
	if status != http.StatusOK || inventory["location"] != shownAt(id) {
		t.Fatalf("getInventory %s = %d %v, want it at %s", id, status, inventory, shownAt(id))
	}
	// Refusals of the received inventory name it by its ID.
	if status, refused := call(http.MethodDelete, "/inventories/"+id, "", ""); status != http.StatusConflict {
		t.Fatalf("deleteInventory of %s in use = %d %v, want 409", id, status, refused)
	}
	status, answer := call(http.MethodPost, "/storage/scratch/path/refresh?path=elsewhere", "application/json", `{"inventory_id": "`+id+`"}`)
	if code, details := refused(answer); status != http.StatusBadRequest || code != "INVALID_REQUEST" || details["field"] != "inventory_id" {
		t.Fatalf("refreshPath of an unregistered path from %s = %d %v, want 400 INVALID_REQUEST of inventory_id", id, status, answer)
	}

	status, page := call(http.MethodGet, "/storage", "", "")
	items, _ := page["items"].([]any)
	if status != http.StatusOK || len(items) != 1 {
		t.Fatalf("listStorage = %d %v", status, page)
	}
	expectOnce(t, "listStorage", items, "slug", map[string]string{"scratch": shownAt(id)}, func(item map[string]any) any {
		use, _ := item["inventory_use"].(map[string]any)
		return use["location"]
	})

	status, page = call(http.MethodGet, "/inventories", "", "")
	items, _ = page["items"].([]any)
	if status != http.StatusOK || len(items) != 1 {
		t.Fatalf("listInventories = %d %v", status, page)
	}
	expectOnce(t, "listInventories", items, "id", map[string]string{id: shownAt(id)}, func(item map[string]any) any {
		return item["location"]
	})

	listingHome := strings.Trim(jsonQuoted(t, record.backend.ListingHome), `"`)
	for _, answer := range answers {
		if text, err := json.Marshal(answer); err != nil || strings.Contains(string(text), listingHome) {
			t.Fatalf("an answer names ListingHome %s: %s (%v)", record.backend.ListingHome, text, err)
		}
	}
}

// expectOnce checks that items, a page of list, hold each identity of
// want, by their member key, exactly once and nothing else, each with
// shown giving its location as want gives it.
func expectOnce(t *testing.T, list string, items []any, key string, want map[string]string, shown func(map[string]any) any) {
	t.Helper()
	seen := map[string]bool{}
	for _, item := range items {
		listed := item.(map[string]any)
		identity, _ := listed[key].(string)
		location, expected := want[identity]
		if !expected || seen[identity] || shown(listed) != location {
			t.Fatalf("%s shows %v, want each of %v once at its location", list, listed, want)
		}
		seen[identity] = true
	}
	if len(seen) != len(want) {
		t.Fatalf("%s shows %d of %v", list, len(seen), want)
	}
}

// jsonQuoted is value as a JSON string, with its quotes.
func jsonQuoted(t *testing.T, value string) string {
	t.Helper()
	quoted, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(quoted)
}
