// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package swathtest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// NamedAllocated is the space on disk the seeded listing's result
// records, which no read of the disk gives.
const NamedAllocated = 123456

// NamedRecord is a record whose Filesystem work holds data/a.txt (6 bytes) and
// data/sub/b.bin (5000 bytes), with data, data/sub, data/old, other and data2
// registered before its listings began. Scoped is a completed listing of the
// prefix data seeded as the lister leaves one; it is not in use, and when
// built with whole, Whole is a whole-storage listing in use.
type NamedRecord struct {
	Lister   *ListerRecord
	ID       extid.StorageID
	Listed   map[string]any
	Scoped   string
	Whole    string
	Location string
}

// NewNamedRecord builds a NamedRecord opened via open, optionally with a
// whole-storage listing in use.
func NewNamedRecord(t *testing.T, whole bool, open OpenBackend) NamedRecord {
	t.Helper()
	work := t.TempDir()
	record := NamedRecord{Lister: OpenListerRecord(t, t.TempDir(), work, open)}
	_, described := record.Serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record.ID = id
	for name, size := range map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000} {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"data", "data/sub", "data/old", "other", "data2"} {
		if status, answer := record.Serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "`+path+`", "refresh": false}`); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", path, status, answer)
		}
	}

	if whole {
		record.Whole = record.List(t)
	}
	record.Scoped = record.List(t)
	selection := `{"inventory_id": null}`
	if whole {
		selection = `{"inventory_id": "` + record.Whole + `"}`
	}
	if status, body := record.Serve(http.MethodPatch, "/api/v1/storage/work", selection); status != http.StatusOK {
		t.Fatalf("selection = %d %v", status, body)
	}
	record.Listed = record.Lister.Inventory(t, record.Scoped)
	record.Location = record.Scope(t, "data")
	return record
}

// Serve sends one request through the record's wired handler.
func (record NamedRecord) Serve(method, target, body string) (int, map[string]any) {
	return record.Lister.Serve(method, target, body)
}

// List creates a whole-storage listing of work and waits for it to complete.
func (record NamedRecord) List(t *testing.T) string {
	t.Helper()
	status, answer := record.Lister.Create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := At(answer, "inventory.id").(string)
	if ended := record.Lister.WaitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

// Scope rewrites the newest listing's manifest and row so that it scopes
// prefix with NamedAllocated allocated bytes and full coverage.
func (record NamedRecord) Scope(t *testing.T, prefix string) string {
	t.Helper()
	location := At(record.Listed, "location").(string)
	EditManifest(t, location, func(manifest map[string]any) {
		Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": prefix + "/"}
	})
	content, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	record.Exec(t, `UPDATE inventories SET scope_prefix = ?, manifest_sha256 = ?, allocated_bytes = ?, coverage = 'full' WHERE inventory_id = ?`, prefix, sum[:], NamedAllocated, record.Scoped)
	return location
}

// Exec runs one SQL statement on the record's database, encoding the last
// argument from an inventory external ID string into its raw payload bytes.
func (record NamedRecord) Exec(t *testing.T, statement string, arguments ...any) {
	t.Helper()
	inventory, err := extid.ParseInventoryID(arguments[len(arguments)-1].(string))
	if err != nil {
		t.Fatal(err)
	}
	arguments[len(arguments)-1] = inventory.Payload[:]
	db, err := sql.Open("sqlite", record.Lister.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

// Unfinish makes the completed inventory id one that is not: it takes the
// result away and makes the assignments. No process does this, so the record
// refuses it, and the trigger that does is away meanwhile.
func (record NamedRecord) Unfinish(t *testing.T, id, assignments string) {
	t.Helper()
	inventory, err := extid.ParseInventoryID(id)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.Lister.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var trigger string
	if err := db.QueryRow("SELECT sql FROM sqlite_schema WHERE name = 'inventories_identity_fixed'").Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("DROP TRIGGER inventories_identity_fixed"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE inventories SET "+noInventoryResult+", "+assignments+" WHERE inventory_id = ?", inventory.Payload[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// Path returns getPath's decoded JSON body for path on work.
func (record NamedRecord) Path(t *testing.T, path string) map[string]any {
	t.Helper()
	status, answer := record.Serve(http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(path), "")
	if status != http.StatusOK {
		t.Fatalf("getPath %s = %d %v", path, status, answer)
	}
	return answer
}

// Selection returns the inventory ID work has in use, or nil for none.
func (record NamedRecord) Selection(t *testing.T) any {
	t.Helper()
	status, work := record.Serve(http.MethodGet, "/api/v1/storage/work", "")
	if status != http.StatusOK {
		t.Fatalf("getStorage = %d %v", status, work)
	}
	return work["inventory_id"]
}

// Snapshot returns path's JSON-encoded representation for equality checks.
func (record NamedRecord) Snapshot(t *testing.T, path string) string {
	t.Helper()
	encoded, err := json.Marshal(record.Path(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// noInventoryResult is the assignments that take a completed inventory's
// result away: the record refuses one on an inventory that is not completed.
const noInventoryResult = `
	coverage = NULL,
	unread_entries_only = NULL,
	file_count = NULL,
	size_bytes = NULL,
	allocated_bytes = NULL,
	unsized_files = 0,
	unmeasured_entries = 0,
	observed_at = NULL,
	manifest_sha256 = NULL,
	hierarchical_namespace = NULL,
	volume_id_kind = NULL,
	volume_id_value = NULL,
	published_at = NULL,
	filesystem_total_bytes = NULL,
	filesystem_free_bytes = NULL,
	filesystem_available_bytes = NULL,
	filesystem_measured_at = NULL,
	use_error = NULL,
	use_error_details = NULL`
