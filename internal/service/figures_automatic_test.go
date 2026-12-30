// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
	"github.com/varveio/varve/internal/usage"
)

// automaticLake is lake with folders around a threshold of 2,500 objects,
// above the 1,024 keys of a listing's page: big/ of 5,000, with big/x/ of
// 3,000 and smaller folders; mid/ of 2,250; tagged/ of 2,650, registered
// with team=keep, with tagged/in/ of 2,500; and 100 objects at the root.
// big/x/0000, an object's key, is registered too.
func automaticLake(t *testing.T) bucketRecord {
	t.Helper()
	objects := map[string]testobjectstore.Object{}
	add := func(folder string, count int) {
		for index := range count {
			objects[fmt.Sprintf("%s%04d", folder, index)] = testobjectstore.Object{Size: 10}
		}
	}
	add("big/x/", 3000)
	add("big/y/", 1250)
	add("big/z/", 500)
	add("big/", 250)
	add("mid/", 2250)
	add("tagged/in/", 2500)
	add("tagged/", 150)
	add("", 100)
	return largeLake(t, objects, "tagged/", "big/x/0000")
}

// largeLake is newBucketRecord with the store answering a thousand keys a
// page, for a listing of thousands of objects.
func largeLake(t *testing.T, objects map[string]testobjectstore.Object, registered ...string) bucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	store.SetPageSize(1000)
	for _, key := range slices.Sorted(maps.Keys(objects)) {
		store.Put(key, objects[key].Size, objects[key].Class)
	}

	record := bucketRecord{BucketRecord: swathtest.BucketRecord{Lister: swathtest.NewListerRecord(t, openListerBackend), Store: store}}
	body := `{"slug": "lake", "uri": "s3://example-lake", "options": {"region": "us-east-1", "endpoint_url": "` + store.URL + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	status, added := record.Lister.Serve(http.MethodPost, "/api/v1/storage", body)
	if status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	id, err := extid.ParseStorageID(swathtest.At(added, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}
	record.ID = id
	for _, path := range registered {
		record.Register(t, path)
	}
	record.List(t)
	return record
}

// build runs analyzeInventory of lake with body and answers its answer.
func (record bucketRecord) build(t *testing.T, body string) map[string]any {
	t.Helper()
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", body)
	if status != http.StatusOK {
		t.Fatalf("analyzeInventory %s = %d %v", body, status, answer)
	}
	return answer
}

// registrations are lake's registered paths, each with whether it is
// automatic, and the own files of each, read from the record, which must
// hold complete figures.
func (record bucketRecord) registrations(t *testing.T) (map[string]bool, map[string]int64) {
	t.Helper()
	methods, own := record.methods(t)
	automatic := make(map[string]bool, len(methods))
	for path, method := range methods {
		automatic[path] = method != "manual"
	}
	return automatic, own
}

// methods are lake's registered paths, each with its registration method,
// and the own files of each, as registrations reads them.
func (record bucketRecord) methods(t *testing.T) (map[string]string, map[string]int64) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.Lister.DatabasePath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var behind int64
	err = db.QueryRow(`SELECT s.registration_generation - h.figures_registration_generation FROM storage_resources AS s JOIN inventory_handles AS h USING (storage_pk) WHERE s.slug = 'lake'`).Scan(&behind)
	if err != nil || behind != 0 {
		t.Fatalf("figures are %d registrations behind, %v", behind, err)
	}
	rows, err := db.Query(`SELECT p.path, p.registration_method, p.own_file_count FROM paths AS p JOIN storage_resources AS s USING (storage_pk) WHERE s.slug = 'lake'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	methods, own := map[string]string{}, map[string]int64{}
	for rows.Next() {
		var path, method string
		var files sql.NullInt64
		if err := rows.Scan(&path, &method, &files); err != nil {
			t.Fatal(err)
		}
		if !files.Valid {
			t.Fatalf("%q has no own totals", path)
		}
		methods[path], own[path] = method, files.Int64
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return methods, own
}

func wantAutomatic(t *testing.T, answer map[string]any, registered, removed, kept, reads int) {
	t.Helper()
	if answer["read_count"] != float64(reads) {
		t.Fatalf("read_count = %v, want %d", answer["read_count"], reads)
	}
	got := swathtest.At(answer, "automatic").(map[string]any)
	want := map[string]any{"registered_count": float64(registered), "removed_count": float64(removed), "kept_count": float64(kept), "invalid_name_count": float64(0), "truncated": false}
	for member, value := range want {
		if got[member] != value {
			t.Fatalf("automatic = %v, want %v", got, want)
		}
	}
}

// Each build re-applies the rule, in one read: it registers every folder
// of at least the threshold, every level of it, keeps an automatic
// registration of at least half of it, a manual one whatever it holds,
// and one promoted
// by a tag, and removes the others; the figures it stores are of the
// paths it leaves, and a build that changes nothing reads once.
func TestAnalyzeInventoryRegistersByObjectCount(t *testing.T) {
	record := automaticLake(t)

	answer := record.build(t, `{"register_min_objects": 2500, "register_parents": false}`)
	wantAutomatic(t, answer, 3, 0, 0, 1)
	automatic, own := record.registrations(t)
	want := map[string]bool{"": false, "big/": true, "big/x/": true, "big/x/0000": false, "tagged/": false, "tagged/in/": true}
	if !maps.Equal(automatic, want) {
		t.Fatalf("registered %v, want %v", automatic, want)
	}
	if own["big/x/"] != 2999 || own["big/x/0000"] != 1 || own["big/"] != 2000 || own["tagged/in/"] != 2500 || own["tagged/"] != 150 || own[""] != 2350 {
		t.Errorf("own files = %v", own)
	}
	// An automatic registration gets what the count writes of every
	// registered path: an observation of the read, class rows and a
	// profile of the current version.
	db, err := sql.Open("sqlite", "file:"+record.Lister.DatabasePath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var observed, classes, profiles int
	err = db.QueryRow(`SELECT
  (SELECT count(*) FROM paths WHERE registration_method <> 'manual' AND observed_at IS NOT NULL AND subtree_file_count IS NOT NULL),
  (SELECT count(DISTINCT p.path) FROM path_own_classes AS c JOIN paths AS p USING (path_pk) WHERE p.registration_method <> 'manual'),
  (SELECT count(*) FROM path_profiles AS f JOIN paths AS p USING (path_pk) WHERE p.registration_method <> 'manual' AND f.profile_version = ?)`, usage.ProfileVersion).Scan(&observed, &classes, &profiles)
	_ = db.Close()
	if err != nil || observed != 3 || classes != 3 || profiles != 3 {
		t.Errorf("automatic registrations observed %d, with class rows %d, with profiles %d; want 3 each (%v)", observed, classes, profiles, err)
	}

	answer = record.build(t, `{"register_min_objects": 2500, "register_parents": false}`)
	wantAutomatic(t, answer, 0, 0, 3, 1)

	// A tag on big/x/ makes it a manual registration.
	if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path=big/x/", `{"tags": {"owner": "ana"}}`); status != http.StatusOK {
		t.Fatalf("tag big/x/ = %d %v", status, patched)
	}
	// big/ holds 5,000, exactly half of 10,000: kept. tagged/in/ holds
	// 2,500, fewer than half: removed.
	answer = record.build(t, `{"register_min_objects": 10000, "register_parents": false}`)
	wantAutomatic(t, answer, 0, 1, 1, 1)
	if automatic, _ = record.registrations(t); !maps.Equal(automatic, map[string]bool{"": false, "big/": true, "big/x/": false, "big/x/0000": false, "tagged/": false}) {
		t.Fatalf("registered %v", automatic)
	}

	answer = record.build(t, `{"register_min_objects": 10001, "register_parents": false}`)
	wantAutomatic(t, answer, 0, 1, 0, 1)
	if automatic, _ = record.registrations(t); !maps.Equal(automatic, map[string]bool{"": false, "big/x/": false, "big/x/0000": false, "tagged/": false}) {
		t.Fatalf("registered %v", automatic)
	}

	// With neither rule a build leaves the registrations as they are.
	answer = record.build(t, `{"register_parents": false, "register_min_objects": null}`)
	if answer["automatic"] != nil {
		t.Errorf("automatic = %v, want null", answer["automatic"])
	}
}

// totals are the files of each value of team in the groups of a query,
// and of its summary, from the responses, -1 for no figure of the
// summary. A value whose paths add no figure is left out: one that holds
// only listed automatic registrations whose objects count above them.
func (record bucketRecord) totals(t *testing.T, filter string) (map[string]float64, float64) {
	t.Helper()
	body := `{"include": ["groups", "summary"], "group_by": ["team"], "filter": {` + filter + `}}`
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", body)
	if status != http.StatusOK {
		t.Fatalf("queryPaths %s = %d %v", body, status, answer)
	}
	groups := map[string]float64{}
	for _, value := range swathtest.At(answer, "groups.team.values").([]any) {
		fields := value.(map[string]any)
		name := "null"
		if fields["value"] != nil {
			name = fields["value"].(string)
		}
		if files, counted := fields["file_count"].(float64); counted {
			groups[name] = files
		}
	}
	// A scope with no member has no figure: -1.
	summary, counted := swathtest.At(answer, "summary.file_count").(float64)
	if !counted {
		summary = -1
	}
	return groups, summary
}

// Registering folders automatically changes no total of a scope that
// holds the registered path above them: grouped by a tag their manual
// ancestors carry and summed, of the whole record, of the storage and of
// a scope above tagged/in/, listed or not, and with a query that leaves
// them out; and it adds none to the record's counts. Nor does it change
// one of a condition an automatic registration meets and the manual path
// above it does not: a negated attribute, a size, the path, text or when
// it was registered. A scope at or under an automatic registration, with
// no registered path above it, counts its objects nowhere, as before it
// was registered, unless the query lists automatic registrations.
func TestAutomaticRegistrationChangesNoTotal(t *testing.T) {
	record := automaticLake(t)
	for _, path := range []string{"", "tagged/"} {
		if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path="+path, `{"attributes": {"kind": "asset"}}`); status != http.StatusOK {
			t.Fatalf("patch %q = %d %v", path, status, patched)
		}
	}
	storage := `"storage_ids": ["` + record.ID.String() + `"]`
	above := storage + `, "under_path": "tagged/"`
	scopes := []string{storage + `, "under_path": "tagged/in/"`, storage + `, "under_path": "tagged/in/", "strictly_under": true`, storage + `, "under_path": "big/"`, storage + `, "under_path": "big/x/"`}
	filters := append([]string{"", storage, storage + `, "query": "automatic:true,false"`, storage + `, "query": "-automatic:true"`, `"query": "team:keep"`, storage + `, "query": "team:keep"`, storage + `, "query": "direct:team:keep"`, above, above + `, "query": "automatic:true,false"`}, scopes...)
	record.build(t, `{"register_parents": false, "register_min_objects": null}`)
	built := time.Now().UTC().Format(time.RFC3339Nano)
	for _, query := range []string{"-@kind:asset", "-@kind:asset automatic:true,false", "size:<50000", "files:<5000", "path:big*", "big", "registered:>" + built, "@kind:asset OR size:<40000"} {
		filters = append(filters, storage+`, "query": "`+query+`"`, storage+`, "query": "`+query+`", "include_automatic": true`)
	}
	type total struct {
		groups  map[string]float64
		summary float64
	}
	before := map[string]total{}
	for _, filter := range filters {
		groups, summary := record.totals(t, filter)
		before[filter] = total{groups, summary}
	}
	if whole := before[""]; whole.summary != 10000 || whole.groups["keep"] != 2651 || whole.groups["null"] != 7349 {
		t.Fatalf("whole record before = %+v", whole)
	}
	counts := func() (float64, float64) {
		status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/record?view=status", "")
		if status != http.StatusOK {
			t.Fatalf("status = %d %v", status, answer)
		}
		return swathtest.At(answer, "status.counts.registered_path_count").(float64), swathtest.At(answer, "status.measurements.never_refreshed_path_count").(float64)
	}
	registered, never := counts()

	record.build(t, `{"register_min_objects": 2500, "register_parents": true}`)
	for _, filter := range filters {
		groups, summary := record.totals(t, filter)
		if want := before[filter]; summary != want.summary || !maps.Equal(groups, want.groups) {
			t.Errorf("filter {%s}: %v, %v after; %v, %v before", filter, groups, summary, want.groups, want.summary)
		}
	}
	if afterRegistered, afterNever := counts(); afterRegistered != registered || afterNever != never {
		t.Errorf("status counts %v, %v after; %v, %v before", afterRegistered, afterNever, registered, never)
	}
	status, values := record.Lister.Serve(http.MethodGet, "/api/v1/tag-keys/team/values?basis=effective", "")
	if status != http.StatusOK || len(values["items"].([]any)) != 1 || swathtest.At(values, "items").([]any)[0].(map[string]any)["path_count"] != float64(2) {
		t.Errorf("effective values of team = %d %v, want keep on the 2 manual paths", status, values)
	}

	if groups, summary := record.totals(t, storage+`, "under_path": "tagged/in/", "query": "automatic:true,false"`); summary != 2500 || groups["keep"] != 2500 {
		t.Errorf("at tagged/in/, listed: %v, %v; want its 2,500 objects under keep", groups, summary)
	}
}

// With the rule of parents a build registers every folder above a manual
// registration, shared ones once, in one read; it removes one when the
// last manual registration under it goes, keeps one promoted, and keeps
// one the rule by object count keeps when both apply.
func TestAnalyzeInventoryRegistersParentFolders(t *testing.T) {
	record := automaticLake(t)
	record.Register(t, "acct/one/x/")
	record.Register(t, "acct/two/")

	answer := record.build(t, `{"register_min_objects": null}`)
	wantAutomatic(t, answer, 4, 0, 0, 1)
	automatic, own := record.registrations(t)
	for _, folder := range []string{"acct/", "acct/one/", "big/", "big/x/"} {
		if !automatic[folder] {
			t.Errorf("%q not registered automatically: %v", folder, automatic)
		}
	}
	if own["big/x/"] != 2999 || own["big/"] != 2000 {
		t.Errorf("own files = %v", own)
	}

	unregister := func(path string) {
		t.Helper()
		if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/storage/lake/path?path="+path+"&force=true", ""); status != http.StatusOK {
			t.Fatalf("unregister %s = %d %v", path, status, answer)
		}
	}
	unregister("acct/one/x/")
	if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path=acct/one/", `{"description": "kept"}`); status != http.StatusOK {
		t.Fatalf("describe acct/one/ = %d %v", status, patched)
	}
	unregister("big/x/0000")
	// acct/one/ was promoted: kept, and so is acct/ above it, now above a
	// manual registration; big/x/ and big/ are above none but hold 3,000
	// and 5,000, at least half of 5,000.
	// The rule by object count keeps them, and they become its own.
	answer = record.build(t, `{"register_parents": true, "register_min_objects": 5000}`)
	wantAutomatic(t, answer, 0, 0, 3, 1)
	want := map[string]string{"": "manual", "acct/": "parent", "acct/one/": "manual", "acct/two/": "manual", "big/": "object_count", "big/x/": "object_count", "tagged/": "manual"}
	if methods, _ := record.methods(t); !maps.Equal(methods, want) {
		t.Errorf("methods = %v, want %v", methods, want)
	}
	// The rule of parents alone leaves them; the rule by object count
	// alone, at a threshold they are far under, removes them and leaves
	// acct/.
	answer = record.build(t, `{"register_min_objects": null}`)
	wantAutomatic(t, answer, 0, 0, 3, 1)
	answer = record.build(t, `{"register_min_objects": 100000, "register_parents": false}`)
	wantAutomatic(t, answer, 0, 2, 1, 1)
	if automatic, _ = record.registrations(t); automatic["big/"] || automatic["big/x/"] || !automatic["acct/"] || automatic["acct/one/"] {
		t.Errorf("registered %v", automatic)
	}
}

// Every query leaves the automatic registrations out unless it reads
// registration_method or automatic, one that names the storage too, and
// counts those it leaves out; a grouping counts them as no path.
func TestPathQueriesLeaveAutomaticRegistrationsOut(t *testing.T) {
	record := automaticLake(t)
	record.build(t, `{"register_min_objects": 2500}`)

	paths := func(body string) ([]string, float64) {
		t.Helper()
		status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", body)
		if status != http.StatusOK {
			t.Fatalf("queryPaths %s = %d %v", body, status, answer)
		}
		var found []string
		for _, item := range answer["items"].([]any) {
			if fields := item.(map[string]any); fields["storage_id"] == record.ID.String() {
				found = append(found, fields["path"].(string))
			}
		}
		return found, answer["omitted_automatic_count"].(float64)
	}
	storage := `"storage_ids": ["` + record.ID.String() + `"]`
	for body, want := range map[string]struct {
		paths   []string
		omitted float64
	}{
		`{}`: {[]string{"", "big/x/0000", "tagged/"}, 3},
		`{"filter": {"query": "automatic:true"}}`:                        {[]string{"big/", "big/x/", "tagged/in/"}, 0},
		`{"filter": {"query": "automatic:true,false"}}`:                  {[]string{"", "big/", "big/x/", "big/x/0000", "tagged/", "tagged/in/"}, 0},
		`{"filter": {"query": "registration_method:object_count"}}`:      {[]string{"big/", "big/x/", "tagged/in/"}, 0},
		`{"filter": {"query": "-registration_method:parent"}}`:           {[]string{"", "big/", "big/x/", "big/x/0000", "tagged/", "tagged/in/"}, 0},
		`{"filter": {` + storage + `}}`:                                  {[]string{"", "big/x/0000", "tagged/"}, 3},
		`{"filter": {` + storage + `, "under_path": "big/"}}`:            {[]string{"big/x/0000"}, 2},
		`{"filter": {` + storage + `, "query": "big"}}`:                  {[]string{"big/x/0000"}, 2},
		`{"filter": {` + storage + `, "query": "automatic:true,false"}}`: {[]string{"", "big/", "big/x/", "big/x/0000", "tagged/", "tagged/in/"}, 0},
		`{"filter": {` + storage + `, "query": "-automatic:true"}}`:      {[]string{"", "big/x/0000", "tagged/"}, 0},
		// tagged/in/ inherits team, but carries no tag of its own.
		`{"filter": {` + storage + `, "query": "team:keep"}}`:        {[]string{"big/x/0000", "tagged/"}, 1},
		`{"filter": {` + storage + `, "query": "direct:team:keep"}}`: {[]string{"big/x/0000", "tagged/"}, 0},
	} {
		if got, omitted := paths(body); !slices.Equal(got, want.paths) || omitted != want.omitted {
			t.Errorf("%s: %v, %v left out; want %v, %v", body, got, omitted, want.paths, want.omitted)
		}
	}

	// tagged/in/ inherits team from tagged/: the group of keep counts the
	// two manual paths that carry it, tagged/ and big/x/0000, and every
	// object under them.
	status, grouped := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", `{"filter": {`+storage+`}, "include": ["groups", "summary"], "group_by": ["team"]}`)
	if status != http.StatusOK {
		t.Fatalf("grouped = %d %v", status, grouped)
	}
	for _, value := range swathtest.At(grouped, "groups.team.values").([]any) {
		if fields := value.(map[string]any); fields["value"] == "keep" && (fields["path_count"] != float64(2) || fields["file_count"] != float64(2651)) {
			t.Errorf("keep = %v, want 2 paths of 2,651 files", fields)
		}
	}
	if swathtest.At(grouped, "summary.path_count") != float64(3) || grouped["omitted_automatic_count"] != float64(3) {
		t.Errorf("summary %v, %v left out", grouped["summary"], grouped["omitted_automatic_count"])
	}

	// getPath answers an automatic registration as a folder that is not
	// registered, as for one before the count, unless the request includes
	// automatic registrations.
	status, path := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path?path=big/", "")
	swathtest.WantError(t, "getPath big/", status, path, http.StatusNotFound, "PATH_NOT_REGISTERED", map[string]any{"path": "big/", "nearest_registered_path": ""})
	status, path = record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path?path=big/&include_automatic=true", "")
	if status != http.StatusOK || path["registration_method"] != "object_count" {
		t.Errorf("getPath big/ with include_automatic = %d %v", status, path)
	}

	// listEntries gives its entry no registration and counts it as left
	// out, unless the request includes automatic registrations.
	for _, include := range []bool{false, true} {
		status, page := record.Lister.Serve(http.MethodGet, fmt.Sprintf("/api/v1/storage/lake/entries?limit=500&path=&include_automatic=%t", include), "")
		if status != http.StatusOK {
			t.Fatalf("entries = %d %v", status, page)
		}
		methods := map[string]any{}
		for _, item := range page["items"].([]any) {
			entry := item.(map[string]any)
			if registration, ok := entry["registration"].(map[string]any); ok {
				methods[entry["path"].(string)] = registration["registration_method"]
			}
		}
		_, big := methods["big/"]
		if big != include || include && methods["big/"] != "object_count" || page["hidden_automatic_count"] != float64(map[bool]int{false: 1, true: 0}[include]) {
			t.Errorf("entries of the root with include_automatic %t: registrations %v, %v left out", include, methods, page["hidden_automatic_count"])
		}
	}
}

// A build that would leave more automatic registrations than its limit
// stores nothing, and registers nothing.
func TestAnalyzeInventoryRefusesPastTheRegistrationLimit(t *testing.T) {
	record := automaticLake(t)
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{"register_min_objects": 2500, "register_limit": 2}`)
	swathtest.WantError(t, "analyzeInventory past the limit", status, answer, http.StatusUnprocessableEntity, "REGISTRATION_LIMIT",
		map[string]any{"storage_id": record.ID.String(), "register_min_objects": float64(2500), "register_limit": float64(2), "automatic_path_count": float64(3)})

	// The count it refuses with is a limit that the same build passes.
	enough := automaticLake(t)
	if status, answer := enough.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{"register_min_objects": 2500, "register_limit": 3}`); status != http.StatusOK {
		t.Errorf("analyzeInventory at the limit = %d %v, want it accepted", status, answer)
	}

	status, answer = record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{"register_parents": false, "register_min_objects": null, "register_limit": 2}`)
	swathtest.WantError(t, "analyzeInventory with a limit and no rule", status, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "register_limit"})

	status, listed := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", `{"filter": {"query": "automatic:true"}}`)
	if status != http.StatusOK || len(listed["items"].([]any)) != 0 {
		t.Errorf("automatic registrations after a refused build = %d %v", status, listed)
	}
}

// A build that finds many more folders than its limit keeps the figures of
// no more of them than the limit, and still refuses with how many there are.
func TestAnalyzeInventoryCountsEveryFolderPastTheLimit(t *testing.T) {
	objects := map[string]testobjectstore.Object{}
	for folder := range 1500 {
		objects[fmt.Sprintf("f%04d/x", folder)] = testobjectstore.Object{Size: 1}
	}
	record := largeLake(t, objects, "f0003/")
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{"register_min_objects": 1, "register_limit": 5}`)
	swathtest.WantError(t, "analyzeInventory past the limit", status, answer, http.StatusUnprocessableEntity, "REGISTRATION_LIMIT",
		map[string]any{"storage_id": record.ID.String(), "register_min_objects": float64(1), "register_limit": float64(5), "automatic_path_count": float64(1499)})
}

// shares are the members of a usage report of path that count the manual
// registrations: the registered paths with their own totals, the
// unregistered objects, the described ones and the tags.
func (record bucketRecord) shares(t *testing.T, path string, include ...string) map[string]any {
	t.Helper()
	extra := ""
	for _, part := range include {
		extra += "&include=" + part
	}
	status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/usage?include=described&include=tags"+extra+"&path="+path, "")
	if status != http.StatusOK {
		t.Fatalf("usage of %q = %d %v", path, status, answer)
	}
	shares := map[string]any{}
	for _, member := range []string{"registered", "unregistered", "described", "tags", "subtree"} {
		shares[member] = answer[member]
	}
	return shares
}

// Registering folders automatically changes none of the shares a usage
// report counts of the manual registrations, at the root and at a manual
// path; a usage report of an automatic registration answers from its stored
// totals, and a page of the root shows the automatic registrations it lists as
// registered, sized from their stored totals.
func TestAutomaticRegistrationChangesNoShare(t *testing.T) {
	// Every path above 100 files is answered from its stored totals.
	record := automaticLake(t).withLimits(t, scanLimits(100))
	if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path=tagged/", `{"description": "kept for good"}`); status != http.StatusOK {
		t.Fatalf("describe tagged/ = %d %v", status, patched)
	}
	record.build(t, "")
	before := map[string]map[string]any{}
	for _, path := range []string{"", "tagged/"} {
		before[path] = record.shares(t, path)
	}

	record.build(t, `{"register_min_objects": 2500, "register_parents": true}`)
	for _, path := range []string{"", "tagged/"} {
		if after := record.shares(t, path); !reflect.DeepEqual(after, before[path]) {
			t.Errorf("shares of %q:\n after %v\nbefore %v", path, after, before[path])
		}
	}

	status, report := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/usage?depth=1&path=big/", "")
	if status != http.StatusOK || swathtest.At(report, "subtree.file_count") != float64(5000) || len(report["children"].([]any)) != 3 {
		t.Errorf("usage of big/ = %d %v", status, report)
	}
	status, page := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/entries?limit=500&path=&include_automatic=true", "")
	if status != http.StatusOK {
		t.Fatalf("entries of the root = %d %v", status, page)
	}
	found := false
	for _, item := range page["items"].([]any) {
		entry := item.(map[string]any)
		if entry["path"] != "big/" {
			continue
		}
		found = true
		registration, _ := entry["registration"].(map[string]any)
		if registration == nil || registration["registration_method"] != "object_count" || swathtest.At(entry, "subtree.file_count") != float64(5000) {
			t.Errorf("big/ on the root's page = %v", entry)
		}
	}
	if !found {
		t.Errorf("no big/ on the root's page: %v", page)
	}
	if before[""]["registered"] == nil || len(before[""]["registered"].([]any)) < 2 || before[""]["described"] == nil {
		t.Errorf("shares of the root hold nothing to compare: %v", before[""])
	}
}

// A usage report gives the same shares of the manual registrations from
// the record and by reading the listing, with automatic registrations
// present: at the root, at a manual path, at an automatic registration and at a
// folder between them.
func TestUsageSharesAgreeFromTheRecordAndTheListing(t *testing.T) {
	record := automaticLake(t)
	if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path=tagged/", `{"description": "kept for good"}`); status != http.StatusOK {
		t.Fatalf("describe tagged/ = %d %v", status, patched)
	}
	record.build(t, `{"register_min_objects": 2500, "register_parents": true}`)
	paths := []string{"", "tagged/", "big/", "big/x/", "tagged/in/"}
	stored := map[string]map[string]any{}
	limited := record.withLimits(t, scanLimits(100))
	for _, path := range paths {
		stored[path] = limited.shares(t, path)
	}
	// The median needs each file: below the limit the report reads the
	// listing.
	for _, path := range paths {
		if scanned := record.shares(t, path, "median_bytes"); !reflect.DeepEqual(scanned, stored[path]) {
			t.Errorf("shares of %q:\n scanned %v\n  stored %v", path, scanned, stored[path])
		}
	}
	// A depth the stored totals do not hold is read from the listing, and
	// gives the same registered paths.
	status, deep := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/usage?depth=2&path=", "")
	if status != http.StatusOK || !reflect.DeepEqual(deep["registered"], stored[""]["registered"]) {
		t.Errorf("registered at depth 2 = %d %v, want %v", status, deep["registered"], stored[""]["registered"])
	}
}

// A group of an unfiltered key holds an automatic registration the summary
// does not; the summary and the group each count it by their own members,
// and neither changes when the build registers it.
func TestUnfilteredGroupsChangeNoTotal(t *testing.T) {
	record := automaticLake(t)
	filter := `"storage_ids": ["` + record.ID.String() + `"], "query": "direct:team:keep"`
	totals := func() (map[string]float64, float64) {
		t.Helper()
		body := `{"include": ["groups", "summary"], "group_by": ["team"], "group_unfiltered_keys": true, "filter": {` + filter + `}}`
		status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", body)
		if status != http.StatusOK {
			t.Fatalf("queryPaths = %d %v", status, answer)
		}
		groups := map[string]float64{}
		for _, value := range swathtest.At(answer, "groups.team.values").([]any) {
			fields := value.(map[string]any)
			name := "null"
			if fields["value"] != nil {
				name = fields["value"].(string)
			}
			groups[name] = fields["file_count"].(float64)
		}
		return groups, swathtest.At(answer, "summary.file_count").(float64)
	}
	record.build(t, `{"register_parents": false, "register_min_objects": null}`)
	groups, summary := totals()
	record.build(t, `{"register_min_objects": 2500, "register_parents": true}`)
	afterGroups, afterSummary := totals()
	if summary != 2651 || afterSummary != summary || !maps.Equal(afterGroups, groups) {
		t.Errorf("before: %v, summary %v; after: %v, summary %v; want the summary 2,651 both times", groups, summary, afterGroups, afterSummary)
	}
}

// A page of a level sized from its stored profile is the page sizing it by
// sums gives, member for member with costs, coverage and warnings: a level
// of more child folders than a profile names, with folders of two storage
// classes and an automatic one.
func TestNamePageFromAProfileOfManyFolders(t *testing.T) {
	objects := map[string]testobjectstore.Object{}
	for index := range 300 {
		class := "STANDARD"
		if index%3 == 0 {
			class = "STANDARD_IA"
		}
		for item := range 1 + index%4 {
			objects[fmt.Sprintf("f%03d/%d", index, item)] = testobjectstore.Object{Size: int64(1000 + index*10 + item), Class: class}
		}
	}
	for index := range 3000 {
		objects[fmt.Sprintf("auto/%04d", index)] = testobjectstore.Object{Size: 7, Class: "STANDARD"}
	}
	record := largeLake(t, objects)
	record.build(t, `{"register_min_objects": 3000, "register_parents": false}`)

	page := func() map[string]any {
		t.Helper()
		status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/entries?limit=1000&path=&include_automatic=true", "")
		if status != http.StatusOK {
			t.Fatalf("entries = %d %v", status, answer)
		}
		for _, item := range answer["items"].([]any) {
			if registration, _ := item.(map[string]any)["registration"].(map[string]any); registration != nil {
				registration["updated_at"] = registration["registered_at"]
			}
		}
		delete(answer, "next_cursor")
		return answer
	}
	stored := page()
	var auto map[string]any
	for _, item := range stored["items"].([]any) {
		if entry := item.(map[string]any); entry["path"] == "auto/" {
			auto = entry
		}
	}
	if auto == nil || swathtest.At(auto, "registration.registration_method") != "object_count" || swathtest.At(auto, "subtree.file_count") != float64(3000) {
		t.Fatalf("auto/ on the page = %v", auto)
	}
	if len(stored["items"].([]any)) != 301 || swathtest.At(stored, "listing.coverage") != "full" {
		t.Fatalf("page = %d items, listing %v", len(stored["items"].([]any)), stored["listing"])
	}

	// A registration and its removal leave the figures not complete for
	// the paths registered: the page is then sized by sums.
	if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/paths", `{"path": "f000/", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register f000/ = %d %v", status, answer)
	}
	if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/storage/lake/path?path=f000/", ""); status != http.StatusOK {
		t.Fatalf("unregister f000/ = %d %v", status, answer)
	}
	if summed := page(); !reflect.DeepEqual(summed, stored) {
		t.Errorf("the page by sums differs from the one from the profile:\n  sums %v\nstored %v", summed, stored)
	}
}

// Each rule keeps and removes only the registrations it made: a build by
// object count alone leaves the folders above manual registrations
// alone, and a build of parents alone leaves the folders it registered
// by object count alone. Each keeps its method. A build applies the rule
// of parents by default.
func TestEachRuleKeepsItsOwnRegistrations(t *testing.T) {
	record := automaticLake(t)
	record.Register(t, "acct/one/x/")

	record.build(t, `{"register_min_objects": 2500, "register_parents": false}`)
	record.build(t, `{"register_min_objects": null}`)
	registered, _ := record.registrations(t)
	for _, path := range []string{"big/", "big/x/", "tagged/in/", "acct/", "acct/one/"} {
		if _, ok := registered[path]; !ok {
			t.Errorf("after a build of parents alone, %q is not registered: %v", path, registered)
		}
	}

	answer := record.build(t, `{"register_min_objects": 2500, "register_parents": false}`)
	if answer["path_count"] != float64(9) || answer["automatic_path_count"] != float64(5) {
		t.Errorf("path_count %v, automatic_path_count %v; want 9, 5", answer["path_count"], answer["automatic_path_count"])
	}
	registered, _ = record.registrations(t)
	for _, path := range []string{"big/", "big/x/", "tagged/in/", "acct/", "acct/one/"} {
		if _, ok := registered[path]; !ok {
			t.Errorf("after a build by object count alone, %q is not registered: %v", path, registered)
		}
	}
	want := map[string]string{"": "manual", "acct/": "parent", "acct/one/": "parent", "acct/one/x/": "manual", "big/": "object_count", "big/x/": "object_count", "big/x/0000": "manual", "tagged/": "manual", "tagged/in/": "object_count"}
	if methods, _ := record.methods(t); !maps.Equal(methods, want) {
		t.Errorf("methods = %v, want %v", methods, want)
	}
}

// pathCounters are the counts of paths of a group's value and of a
// summary, none of which can be more than its paths.
var pathCounters = []string{"allocation_unknown_count", "size_unknown_count", "cost_unknown_count", "unobserved_count", "without_stored_totals_count", "totals_in_ancestor_count", "truncated_count"}

// Registering a folder automatically changes no figure of a query that
// leaves automatic registrations out: it counts as before the folder was
// registered, and so does every counter and mark of its answer, also for
// the parents registered above e/empty/none/, which holds nothing. a/ and a/auto/manual/ are manual and a/auto/ a parent
// registration, whose objects count where a/ counts them: in a scope that
// holds a/ whether a query lists automatic registrations or not, by
// include_automatic or by reading automatic, its summary and groups count
// the same objects, bytes and cost, also under a condition that a/auto/
// meets and a/ does not, on either rule; only the paths counted differ,
// by those left out. A scope at a/auto/ holds no path above it to count
// its objects under: they count nowhere, as before, unless the query
// lists automatic registrations, which counts each by itself.
func TestHidingChangesNoFigure(t *testing.T) {
	record := largeLake(t, map[string]testobjectstore.Object{"a/top.bin": {Size: 10}, "a/auto/loose.bin": {Size: 20}, "a/auto/manual/item.bin": {Size: 30}}, "a/", "a/auto/manual/", "e/empty/none/")
	for path, body := range map[string]string{"": `{"attributes": {"run": 7}}`, "a/": `{"tags": {"team": "ml"}, "attributes": {"run": 7}}`, "a/auto/manual/": `{"tags": {"owner": "bo"}}`} {
		if status, patched := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/lake/path?path="+path, body); status != http.StatusOK {
			t.Fatalf("patch %s = %d %v", path, status, patched)
		}
	}

	// fromRecord reads the figures from the record alone, by the
	// subtree rule.
	fromRecord := false
	// whole is each answer's summary and groups whole, every counter
	// and mark included, by body.
	whole := map[string]string{}
	figures := func(filter, query string) (map[string]any, float64, float64) {
		t.Helper()
		if query != "" {
			filter += `, "query": "` + query + `"`
		}
		body := `{"include": ["groups", "summary"], "group_by": ["team"], "filter": {` + filter + `}}`
		if fromRecord {
			body = `{"include": ["groups", "summary"], "group_by": ["team"], "group_figures": "record", "filter": {` + filter + `}}`
		}
		status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", body)
		if status != http.StatusOK {
			t.Fatalf("queryPaths %s = %d %v", body, status, answer)
		}
		encoded, err := json.Marshal([]any{answer["summary"], answer["groups"]})
		if err != nil {
			t.Fatal(err)
		}
		whole[body] = string(encoded)
		summary := answer["summary"].(map[string]any)
		paths := summary["path_count"].(float64)
		for _, count := range pathCounters {
			if summary[count].(float64) > paths {
				t.Errorf("queryPaths %s: the summary's %s = %v, more than its %v paths", body, count, summary[count], paths)
			}
		}
		delete(summary, "path_count")
		// Paths that add no figure, as listed automatic registrations whose
		// objects count above them, still name their storage and value.
		if summary["file_count"] == nil {
			delete(summary, "basis")
			delete(summary, "storages")
		}
		groups := map[string]any{}
		for _, value := range swathtest.At(answer, "groups.team.values").([]any) {
			fields := value.(map[string]any)
			// A value's counts of paths count the paths it lists: those
			// the list leaves out add whole figures, and none is missing.
			for _, count := range pathCounters {
				if fields[count].(float64) > fields["path_count"].(float64) {
					t.Errorf("queryPaths %s: %s of %v = %v, more than its %v paths", body, count, fields["value"], fields[count], fields["path_count"])
				}
			}
			if fields["file_count"] != nil {
				groups[fmt.Sprint(fields["value"])] = [3]any{fields["file_count"], fields["size_bytes"], fields["estimated_storage_cost"]}
			}
		}
		summary["groups"] = groups
		return summary, paths, answer["omitted_automatic_count"].(float64)
	}
	// totals are what registering a folder automatically leaves as it is.
	totals := func(summary map[string]any) string {
		return fmt.Sprint(summary["file_count"], summary["size_bytes"], summary["estimated_storage_cost"], summary["groups"])
	}
	storage := `"storage_ids": ["` + record.ID.String() + `"]`
	record.build(t, `{"register_parents": false, "register_min_objects": null}`)
	built := time.Now().UTC().Format(time.RFC3339Nano)
	cases := []struct {
		name, filter, query string
		// holdsA is a scope that holds a/, or not a/auto/.
		holdsA bool
	}{
		{"the whole record", `"include_varve": false`, "", true},
		{"above a/auto/", storage + `, "under_path": "a/"`, "", true},
		{"at a/auto/", storage + `, "under_path": "a/auto/"`, "", false},
		{"inside a/auto/", storage + `, "under_path": "a/auto/", "strictly_under": true`, "", true},
		{"under a/auto/manual/", storage + `, "under_path": "a/auto/manual/"`, "", true},
		{"a tag a/auto/ inherits", storage, "team:ml", true},
		{"a tag set below a/auto/ alone", storage, "owner:bo", true},
		{"an attribute of a/", storage, "@run:7", true},
		{"no attribute of a/", storage, "-@run:7", true},
		{"no attribute of a/, at a/auto/", storage + `, "under_path": "a/auto/"`, "-@run:7", false},
		{"a size below a/'s", storage, "size:<55", true},
		{"a count of files below a/'s", storage, "files:<3", true},
		{"registered after a/", storage, "registered:>" + built, true},
		{"the path", storage, "path:a/auto*", true},
		{"text", storage, "auto", true},
		{"an attribute of a/ or a size", storage, "(@run:7 OR size:<55)", true},
	}
	before, beforeWhole := map[string]string{}, map[string]string{}
	request := func(filter, query string) string {
		if query != "" {
			filter += `, "query": "` + query + `"`
		}
		return `{"include": ["groups", "summary"], "group_by": ["team"], "filter": {` + filter + `}}`
	}
	for _, tc := range cases {
		summary, _, _ := figures(tc.filter, tc.query)
		before[tc.name] = totals(summary)
		beforeWhole[tc.name] = whole[request(tc.filter, tc.query)]
	}
	fromRecord = true
	recorded, _, _ := figures(storage, "-@run:7")
	fromRecord = false

	record.build(t, `{}`)
	if methods, _ := record.methods(t); methods["a/auto/"] != "parent" {
		t.Fatalf("methods = %v, want a/auto/ a parent", methods)
	}
	for _, tc := range cases {
		hidden, listed, omitted := figures(tc.filter, tc.query)
		included, all, none := figures(tc.filter+`, "include_automatic": true`, tc.query)
		shown, read, unread := figures(tc.filter, strings.TrimSpace(tc.query+" automatic:true,false"))
		if tc.holdsA && fmt.Sprint(hidden) != fmt.Sprint(included) || fmt.Sprint(included) != fmt.Sprint(shown) || listed != all-omitted || read != all || none != 0 || unread != 0 {
			t.Errorf("%s: hidden %v, %v paths, %v left out; included %v, %v paths; read %v, %v paths", tc.name, hidden, listed, omitted, included, all, shown, read)
		}
		if totals(hidden) != before[tc.name] {
			t.Errorf("%s: %s registered, %s before", tc.name, totals(hidden), before[tc.name])
		}
		// Every counter and mark of the answer is as before.
		if got := whole[request(tc.filter, tc.query)]; got != beforeWhole[tc.name] {
			t.Errorf("%s: the answer with automatic registrations %s\nbefore them %s", tc.name, got, beforeWhole[tc.name])
		}
	}

	fromRecord = true
	if after, _, _ := figures(storage, "-@run:7"); totals(after) != totals(recorded) {
		t.Errorf("no attribute of a/, from the record: %s registered, %s before", totals(after), totals(recorded))
	}
	fromRecord = false

	// Under a/auto/ a query that leaves it out counts a/auto/manual/'s 30
	// bytes alone, as before it was registered, and one that lists it
	// a/auto/'s 20 too.
	hidden, listed, omitted := figures(storage+`, "under_path": "a/auto/"`, "")
	if hidden["file_count"] != float64(1) || hidden["size_bytes"] != float64(30) || listed != 1 || omitted != 1 {
		t.Errorf("under a/auto/: %v, %v paths, %v left out; want 1 object, 30 bytes, 1 path, 1 left out", hidden, listed, omitted)
	}
	included, listed, omitted := figures(storage+`, "under_path": "a/auto/", "include_automatic": true`, "")
	if included["file_count"] != float64(2) || included["size_bytes"] != float64(50) || listed != 2 || omitted != 0 {
		t.Errorf("under a/auto/, listed: %v, %v paths, %v left out; want 2 objects, 50 bytes, 2 paths", included, listed, omitted)
	}
	// automatic:true selects a/auto/, which counts its 20 bytes and those
	// of a/auto/manual/ inside it, and e/ and e/empty/, which hold nothing.
	selected, listed, omitted := figures(storage, "automatic:true")
	if selected["file_count"] != float64(2) || selected["size_bytes"] != float64(50) || listed != 3 || omitted != 0 || selected["unobserved_count"] != float64(0) {
		t.Errorf("automatic:true: %v, %v paths, %v left out; want 2 objects, 50 bytes, 3 paths, none left out, none unobserved", selected, listed, omitted)
	}
}

// Any register_min_objects of at least 1 is taken, one below the listing's pages
// of keys too: the build counts every folder as it reads, once.
func TestAnalyzeInventoryTakesASmallRegisterMinObjects(t *testing.T) {
	record := automaticLake(t)
	answer := record.build(t, `{"register_min_objects": 1000}`)
	if answer["read_count"] != float64(1) || swathtest.At(answer, "automatic.registered_count").(float64) < 3 {
		t.Fatalf("build = %v", answer)
	}
	record.registrations(t)
}

// A Bucket's automatic registrations do not count as paths that hold its
// removal back: they are not paths a person registered.
func TestAutomaticRegistrationsDoNotBlockRemoval(t *testing.T) {
	record := automaticLake(t)
	for _, path := range []string{"tagged/", "big/x/0000"} {
		if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/storage/lake/path?path="+path+"&force=true", ""); status != http.StatusOK {
			t.Fatalf("unregister %s = %d %v", path, status, answer)
		}
	}
	record.build(t, `{"register_min_objects": 2500, "register_parents": false}`)
	if automatic, _ := record.registrations(t); !automatic["big/"] || !automatic["tagged/in/"] {
		t.Fatalf("registered %v, want automatic registrations", automatic)
	}
	// Its inventory still holds it back: the refusal counts no path.
	status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/storage/lake", "")
	if status != http.StatusConflict || swathtest.At(answer, "error.details.path_count") != float64(0) || swathtest.At(answer, "error.details.inventory_count") != float64(1) {
		t.Fatalf("removeStorage = %d %v, want no path counted", status, answer)
	}
}

// A build applies the rule by object count by default, at the most files
// a request reads one by one, and null turns it off; null and a number
// below 1 are told apart.
func TestAnalyzeInventoryRegistersByObjectCountByDefault(t *testing.T) {
	record := automaticLake(t)
	answer := record.build(t, `{}`)
	if swathtest.At(answer, "automatic.register_min_objects") != float64(storage.DefaultRegisterMinObjects) || swathtest.At(answer, "automatic.register_parents") != true {
		t.Errorf("a plain build = %v", answer["automatic"])
	}
	answer = record.build(t, `{"register_min_objects": null}`)
	if swathtest.At(answer, "automatic.register_min_objects") != nil {
		t.Errorf("a build with the rule off = %v", answer["automatic"])
	}
	if answer = record.build(t, `{"register_min_objects": null, "register_parents": false}`); answer["automatic"] != nil {
		t.Errorf("a build with neither rule = %v", answer["automatic"])
	}
	status, refused := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{"register_min_objects": 0}`)
	if status != http.StatusBadRequest || swathtest.At(refused, "error.details.field") != "register_min_objects" {
		t.Errorf("register_min_objects 0 = %d %v", status, refused)
	}
}

// An automatic registration is a folder that is not registered unless a
// request asks for automatic registrations: listPaths leaves it out, and
// nearest_descendants goes on below it to the manual registration under
// it, unless include_automatic; a path under it that is not registered
// names the manual registration above it as its nearest.
func TestListingsTakeAnAutomaticRegistrationAsNoRegistration(t *testing.T) {
	record := largeLake(t, map[string]testobjectstore.Object{"a/top.bin": {Size: 10}, "a/auto/loose.bin": {Size: 20}, "a/auto/manual/item.bin": {Size: 30}}, "a/", "a/auto/manual/", "e/empty/none/")
	record.build(t, `{}`)
	if methods, _ := record.methods(t); methods["a/auto/"] != "parent" {
		t.Fatalf("methods = %v, want a/auto/ a parent", methods)
	}

	listed := func(query string) []string {
		t.Helper()
		status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/paths?under_path=a%2F"+query, "")
		if status != http.StatusOK {
			t.Fatalf("listPaths %s = %d %v", query, status, answer)
		}
		var paths []string
		for _, item := range answer["items"].([]any) {
			paths = append(paths, item.(map[string]any)["path"].(string))
		}
		return paths
	}
	for query, want := range map[string][]string{
		"":                          {"a/", "a/auto/manual/"},
		"&include_automatic=true":   {"a/", "a/auto/", "a/auto/manual/"},
		"&nearest_descendants=true": {"a/auto/manual/"},
		"&nearest_descendants=true&include_automatic=true": {"a/auto/"},
		"&sort=registered": {"a/", "a/auto/manual/"},
	} {
		if got := listed(query); !slices.Equal(got, want) {
			t.Errorf("listPaths under a/%s = %q, want %q", query, got, want)
		}
	}

	status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path?path=a%2Fauto%2Floose.bin", "")
	if status != http.StatusNotFound || swathtest.At(answer, "error.details.nearest_registered_path") != "a/" {
		t.Errorf("getPath of a/auto/loose.bin = %d %v, want PATH_NOT_REGISTERED naming a/", status, answer)
	}
}
