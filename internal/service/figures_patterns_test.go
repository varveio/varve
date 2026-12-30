// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
	"github.com/varveio/varve/internal/teststorage"
)

// patternLake is lake with patterns of every size around a sample of 4,096
// names: runs/ holds 6,000 runs files and a README, with runs/r-0001/
// registered below it; logs/ 5,000 logs, registered, with nothing below
// it; auto/ auto files that no one registered; and a few loose files at
// the root.
func patternLake(t *testing.T, auto int) bucketRecord {
	t.Helper()
	store := testobjectstore.New(t, "example-lake")
	store.SetPageSize(1000)
	store.Put("runs/README.md", 900, "")
	for run := range 2000 {
		for part := range 3 {
			store.Put(fmt.Sprintf("runs/r-%04d/part-%d.parquet", run, part), int64(1000+3*run+part), "")
		}
	}
	for i := range 5000 {
		store.Put(fmt.Sprintf("logs/%05d.log", i), int64(100+i%7), "")
	}
	for i := range auto {
		store.Put(fmt.Sprintf("auto/day-%04d/data.csv", i), 50, "")
	}
	for _, name := range []string{"LICENSE", "index.html", "notes.txt"} {
		store.Put(name, 10, "")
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
	for _, path := range []string{"runs/", "runs/r-0001/", "logs/"} {
		record.Register(t, path)
	}
	record.List(t)
	return record
}

// patterns is getPathPatterns of path in lake.
func (record bucketRecord) patterns(t *testing.T, path string) map[string]any {
	t.Helper()
	status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path-patterns?path="+path, "")
	if status != http.StatusOK {
		t.Fatalf("getPathPatterns %q = %d %v", path, status, answer)
	}
	return answer
}

// storedPatterns are the summaries stored beside lake's profiles, by path.
func (record bucketRecord) storedPatterns(t *testing.T) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.Lister.DatabasePath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT p.path, f.patterns FROM path_profiles AS f JOIN paths AS p USING (path_pk) JOIN storage_resources AS s USING (storage_pk) WHERE s.slug = 'lake'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	layouts := map[string]string{}
	for rows.Next() {
		var path string
		var stored []byte
		if err := rows.Scan(&path, &stored); err != nil {
			t.Fatal(err)
		}
		text, err := sqlite.DecodeStoredJSON(stored)
		if err != nil {
			t.Fatal(err)
		}
		layouts[path] = string(text)
	}
	return layouts
}

// withoutSample is an answer less what says how its rows were learned,
// which a count against rules learned from a smaller sample says
// otherwise: the same rows, counted over every file, are what remains.
func withoutSample(answer map[string]any) map[string]any {
	kept := maps.Clone(answer)
	for _, member := range []string{"sampled_file_count", "candidate_count", "caps"} {
		delete(kept, member)
	}
	return kept
}

func wantEstimate(t *testing.T, path string, answer map[string]any) {
	t.Helper()
	estimate, ok := answer["estimate"].(map[string]any)
	if !ok || answer["abstained"] != nil || answer["algorithm_version"] != "sample-estimate-13" {
		t.Fatalf("%q is no estimate: %v", path, answer)
	}
	for _, row := range answer["rows"].([]any) {
		row := row.(map[string]any)
		matched := row["matched"].(map[string]any)
		if matched["file_count"] != nil || matched["size_bytes"] != nil || row["estimated_file_share"] == nil {
			t.Fatalf("%q estimates row %v", path, row)
		}
	}
	if share := estimate["covered_file_share"].(float64); share <= 0 || share > 1 {
		t.Fatalf("%q covers %v", path, share)
	}
}

func wantCounted(t *testing.T, path string, answer map[string]any) {
	t.Helper()
	if answer["estimate"] != nil || answer["abstained"] == nil || answer["algorithm_version"] != "sample-frozen-19" {
		t.Fatalf("%q is not counted: %v", path, answer)
	}
}

// A count stores, beside each profile, the patterns of the path's whole
// subtree, and getPathPatterns answers from them without a read: where
// the sample held every file, nested or not, they are what the read of
// the inventory answers; otherwise an estimate, which answers only a
// path too large to read (TestEstimateOnlyAboveTheReadLimit). A count
// against the rules stored then counts the root and the path with
// nothing registered below it, as the read counts them, and leaves the
// parent above a registered path an estimate, which is read. Changing
// the registered paths leaves the patterns stored and the answer read
// from the inventory again.
func TestStoredPatternsAnswerPathPatterns(t *testing.T) {
	lake := patternLake(t, 3000)
	paths := []string{"", "runs/", "runs/r-0001/", "logs/"}
	read := map[string]map[string]any{}
	for _, path := range paths {
		read[path] = lake.patterns(t, path)
		wantCounted(t, path, read[path])
	}

	first := lake.build(t, "")
	if got := swathtest.At(first, "patterns").(map[string]any); got["whole_sample_path_count"] != float64(1) || got["estimated_path_count"] != float64(3) || got["full_read_path_count"] != float64(0) || first["read_count"] != float64(1) {
		t.Fatalf("patterns = %v", got)
	}
	if stored := lake.patterns(t, "runs/r-0001/"); !reflect.DeepEqual(stored, read["runs/r-0001/"]) {
		t.Fatalf("stored runs/r-0001/ answers\n%v\nread\n%v", stored, read["runs/r-0001/"])
	}
	for _, path := range []string{"", "runs/", "logs/"} {
		if stored := lake.patterns(t, path); !reflect.DeepEqual(stored, read[path]) {
			t.Fatalf("%q estimated answers\n%v\nread\n%v", path, stored, read[path])
		}
	}

	second := lake.build(t, `{"pattern_counts": "known"}`)
	if got := swathtest.At(second, "patterns").(map[string]any); got["whole_sample_path_count"] != float64(1) || got["full_read_path_count"] != float64(2) || got["estimated_path_count"] != float64(1) {
		t.Fatalf("patterns = %v", got)
	}
	counted := lake.patterns(t, "logs/")
	wantCounted(t, "logs/", counted)
	if !reflect.DeepEqual(withoutSample(counted), withoutSample(read["logs/"])) {
		t.Fatalf("counted logs/ answers\n%v\nread\n%v", counted, read["logs/"])
	}
	wantCounted(t, "", lake.patterns(t, ""))
	if answer := lake.patterns(t, "runs/"); !reflect.DeepEqual(answer, read["runs/"]) {
		t.Fatalf("estimated runs/ answers\n%v\nread\n%v", answer, read["runs/"])
	}

	// A registration leaves the patterns stored, and the figures of the
	// storage complete, and stores those of the path it registers.
	before := lake.storedPatterns(t)
	lake.Register(t, "auto/")
	if after := lake.storedPatterns(t); !reflect.DeepEqual(after["runs/"], before["runs/"]) || after["auto/"] == "" {
		t.Fatalf("a registration changed the stored patterns, or stored none of its path")
	}
	if answer := lake.patterns(t, "runs/"); !reflect.DeepEqual(answer, read["runs/"]) {
		t.Fatalf("runs/ after a registration answers\n%v\nread\n%v", answer, read["runs/"])
	}
}

// A second read counts against the rules the first learned: the root and
// the path with nothing registered below it are counted, the parent of a
// registered path is an estimate, which is read, and the stored patterns
// are the same on one lane and on several.
func TestSecondReadCountsPatterns(t *testing.T) {
	lake := patternLake(t, 3000)
	read := lake.patterns(t, "logs/")
	runs := lake.patterns(t, "runs/")

	answer := lake.build(t, `{"pattern_counts": "fresh"}`)
	if got := swathtest.At(answer, "patterns").(map[string]any); got["full_read_path_count"] != float64(2) || answer["read_count"] != float64(2) || got["estimated_path_count"] != float64(1) {
		t.Fatalf("patterns = %v", got)
	}
	if counted := lake.patterns(t, "logs/"); !reflect.DeepEqual(withoutSample(counted), withoutSample(read)) {
		t.Fatalf("counted logs/ answers\n%v\nread\n%v", counted, read)
	}
	if answer := lake.patterns(t, "runs/"); !reflect.DeepEqual(answer, runs) {
		t.Fatalf("estimated runs/ answers\n%v\nread\n%v", answer, runs)
	}

	lanes := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(lanes)
	lake.build(t, `{"pattern_counts": "fresh"}`)
	one := lake.storedPatterns(t)
	runtime.GOMAXPROCS(max(lanes, 4))
	lake.build(t, `{"pattern_counts": "fresh"}`)
	if several := lake.storedPatterns(t); !reflect.DeepEqual(several, one) {
		t.Fatal("the stored patterns depend on the lanes")
	}
}

// A folder registered by its count of objects, in the build's one read,
// has its patterns stored as the read of the inventory answers them.
func TestAutomaticRegistrationHasStoredPatterns(t *testing.T) {
	lake := patternLake(t, 3000)
	read := lake.patterns(t, "auto/")
	answer := lake.build(t, `{"register_min_objects": 2500}`)
	if answer["read_count"] != float64(1) {
		t.Fatalf("build = %v", answer)
	}
	if stored := lake.patterns(t, "auto/"); !reflect.DeepEqual(stored, read) {
		t.Fatalf("stored auto/ answers\n%v\nread\n%v", stored, read)
	}
	if lake.storedPatterns(t)["auto/"] == "" {
		t.Fatal("auto/ has no stored patterns")
	}
}

// A second read counts every path the first read kept, the folder that
// the build registers by its count of objects included, which the first
// read sampled as it found it; a later build with stored rules counts it
// too.
func TestSecondReadWithAutomaticRegistration(t *testing.T) {
	lake := patternLake(t, 6000)
	answer := lake.build(t, `{"register_min_objects": 5500, "pattern_counts": "fresh"}`)
	layouts := swathtest.At(answer, "patterns").(map[string]any)
	if answer["read_count"] != float64(2) || layouts["no_known_patterns_path_count"] != float64(0) {
		t.Fatalf("build = %v", answer)
	}
	wantCounted(t, "logs/", lake.patterns(t, "logs/"))
	wantCounted(t, "auto/", lake.patterns(t, "auto/"))

	later := lake.build(t, `{"register_min_objects": 5500, "pattern_counts": "known"}`)
	if got := swathtest.At(later, "patterns").(map[string]any); got["no_known_patterns_path_count"] != float64(0) {
		t.Fatalf("patterns = %v", got)
	}
	wantCounted(t, "auto/", lake.patterns(t, "auto/"))
}

// A stored answer reads no listing: with the listing's files gone, the
// root and registered paths still answer, a stored estimate of a path
// small enough to read among them, which answers where its listing cannot
// be read, and a folder that is not registered, which only a read answers,
// does not.
func TestStoredPatternsReadNoListing(t *testing.T) {
	lake := patternLake(t, 3000)
	lake.build(t, "")
	location := lake.Handle(t).Location
	if !filepath.IsAbs(location) {
		location = filepath.Join(string(lake.Lister.Home), location)
	}
	if err := os.Rename(location, location+".gone"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "logs/"} {
		wantEstimate(t, path, lake.patterns(t, path))
	}
	wantCounted(t, "runs/r-0001/", lake.patterns(t, "runs/r-0001/"))
	if status, answer := lake.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path-patterns?path=auto/", ""); status == http.StatusOK {
		t.Fatalf("auto/ answered without its listing: %v", answer)
	}
}

// A count never makes the summary of a path within the limit of a read on
// request less exact: after a count whose samples hold fewer names than
// the paths, logs/ (5,000 objects, nothing below it), runs/ (6,001, a
// registered path below it) and the root have stored estimates, and each
// answers what the read answered before the count, rows, counts, sizes
// and fields alike.
func TestCountLeavesSmallPathsExact(t *testing.T) {
	lake := patternLake(t, 3000)
	paths := []string{"", "runs/", "logs/"}
	read := map[string]map[string]any{}
	for _, path := range paths {
		read[path] = lake.patterns(t, path)
		wantCounted(t, path, read[path])
	}

	lake.build(t, "")
	stored := lake.storedPatterns(t)
	for _, path := range paths {
		if !strings.Contains(stored[path], `"estimate"`) {
			t.Fatalf("%q has no stored estimate: %s", path, stored[path])
		}
		if answer := lake.patterns(t, path); !reflect.DeepEqual(answer, read[path]) {
			t.Fatalf("%q after a count answers\n%v\nbefore\n%v", path, answer, read[path])
		}
	}
}

// A path too large to read on request answers its stored estimate, and
// the count the estimate's note gives (pattern_counts fresh) counts it,
// whether or not a registered path lies below it: the root, logs/ with
// nothing below it and runs/ above runs/r-0001/.
func TestEstimateOnlyAboveTheReadLimit(t *testing.T) {
	lake := patternLake(t, 3000).withLimits(t, scanLimits(4000))
	lake.build(t, "")
	for _, path := range []string{"", "runs/", "logs/"} {
		wantEstimate(t, path, lake.patterns(t, path))
	}

	answer := lake.build(t, `{"pattern_counts": "fresh"}`)
	if got := swathtest.At(answer, "patterns").(map[string]any); got["full_read_path_count"] != float64(3) || got["estimated_path_count"] != float64(0) {
		t.Fatalf("patterns = %v", got)
	}
	for _, path := range []string{"", "runs/", "logs/"} {
		wantCounted(t, path, lake.patterns(t, path))
	}
}

// refusedAsLarge asks getPathPatterns of path in lake and wants it refused
// before any object is read as PATH_PATTERNS_READ_LIMIT with reason,
// files (the count, -1 for none), and expected limit_entries.
func (record bucketRecord) refusedAsLarge(t *testing.T, path, reason string, files, limit int64) {
	t.Helper()
	status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path-patterns?path="+path, "")
	details, _ := swathtest.At(answer, "error.details").(map[string]any)
	count, counted := details["file_count"]
	if status != http.StatusUnprocessableEntity || swathtest.At(answer, "error.code") != "PATH_PATTERNS_READ_LIMIT" ||
		details["reason"] != reason || details["entries_read"] != float64(0) || details["limit_entries"] != float64(limit) ||
		files >= 0 && count != float64(files) || files < 0 && counted {
		t.Fatalf("getPathPatterns %q = %d %v, want PATH_PATTERNS_READ_LIMIT with %s, %d files and limit %d", path, status, answer, reason, files, limit)
	}
}

// A path of a Bucket with no stored answer is read on request only where
// it holds at most storage.ScanFileLimit objects. Above it, the answer
// says why, with the count, and reads nothing: a folder that is not
// registered, a registered one or the root whose patterns are not stored,
// before the build. A stored answer is given at any size, a registration
// stores that of its path, and a smaller folder is read as before.
// read_large reads a large path as a read with no limit would, and is no
// live read.
func TestLargePathsAreNotReadOnRequest(t *testing.T) {
	const limit = int64(2500)
	lake := patternLake(t, 3000)
	read := lake.patterns(t, "auto/")
	logs := lake.patterns(t, "logs/")
	limited := lake.withLimits(t, scanLimits(limit))

	limited.refusedAsLarge(t, "auto/", "not_registered", 3000, limit)
	limited.refusedAsLarge(t, "logs/", "not_analyzed", 5000, limit)
	limited.refusedAsLarge(t, "", "not_analyzed", 14004, limit)
	wantCounted(t, "auto/day-0001/", limited.patterns(t, "auto/day-0001/"))

	status, large := limited.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path-patterns?path=auto/&read_large=true", "")
	if status != http.StatusOK || large["read_stopped"] != nil || !reflect.DeepEqual(large, read) {
		t.Fatalf("read_large of auto/ = %d\n%v\nread with no limit\n%v", status, large, read)
	}
	if status, answer := limited.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path-patterns?path=auto/&read_large=true&source=live", ""); status != http.StatusBadRequest || swathtest.At(answer, "error.details.field") != "read_large" {
		t.Fatalf("read_large of a live read = %d %v", status, answer)
	}

	limited.build(t, `{"pattern_counts": "fresh"}`)
	if stored := limited.patterns(t, "logs/"); !reflect.DeepEqual(withoutSample(stored), withoutSample(logs)) {
		t.Fatalf("stored logs/ answers\n%v\nread\n%v", stored, logs)
	}
	wantCounted(t, "runs/", limited.patterns(t, "runs/"))
	limited.refusedAsLarge(t, "auto/", "not_registered", 3000, limit)

	limited.Register(t, "auto/")
	if stored := limited.patterns(t, "logs/"); !reflect.DeepEqual(withoutSample(stored), withoutSample(logs)) {
		t.Fatalf("stored logs/ after a registration answers\n%v\nread\n%v", stored, logs)
	}
	if stored := limited.patterns(t, "auto/"); !reflect.DeepEqual(withoutSample(stored), withoutSample(read)) {
		t.Fatalf("stored auto/ answers\n%v\nread\n%v", stored, read)
	}
}

// Publish between the lookup of the selected handle and that of its coverage.
type summaryVersionStore struct {
	*sqlite.Store
	beforeRecord func()
}

func (s *summaryVersionStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	if publish := s.beforeRecord; publish != nil {
		s.beforeRecord = nil
		publish()
	}
	return s.Store.GetInventoryRecord(ctx, id)
}

func TestPathPatternsRetriesPublication(t *testing.T) {
	for _, point := range []string{"before record", "before listing"} {
		t.Run(point, func(t *testing.T) {
			record := newVersionedRecord(t)
			store := &summaryVersionStore{Store: record.Lister.Store}
			h := record.Handle(t)
			// The first version has only b.bin in data/ and a gap.
			if err := os.Remove(filepath.Join(record.Work, "data", "a.txt")); err != nil {
				t.Fatal(err)
			}
			partial := swathtest.WriteInventoryVersion(t, h.Location, h.ManifestSHA256, record.Work, "data/")
			totals := storage.InventoryTotals{ObjectCount: new(int64(3)), TotalBytes: new(int64(5017))}
			swathtest.PublishInventoryVersion(t, store.Store, record.ID, *h.InventoryID, h.ManifestSHA256,
				partial.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", *h.ListingFinishedAt, partial.PublishedAt)
			record.Write(t, "data/new.txt", 100)

			// Repair the gap under the same inventory ID while the request is in progress.
			var current string
			publish := func() { current = record.Version(t) }
			var request explore.PatternsRequest
			if point == "before record" {
				store.beforeRecord = publish
			} else {
				request.Begin = func(ctx context.Context) (context.Context, func(), error) {
					publish()
					// The browser can reopen the newer listing when the old one is gone.
					if err := os.Remove(swathtest.VersionFile(t, h.Location, partial.ManifestSHA256)); err != nil {
						t.Fatal(err)
					}
					return ctx, func() {}, nil
				}
			}
			source := listingread.New(store.Store, listingread.Options{})
			t.Cleanup(func() { _ = source.Close() })
			service := teststorage.NewExplore(store, explore.Readers{Usages: source}, nil)
			answer, err := service.PathPatterns(t.Context(), record.ID, "data", request)
			if err != nil {
				t.Fatal(err)
			}
			facts := answer.Inventory.Result
			if answer.Summary.Total.Count != 2 || facts.Coverage != storage.InventoryCoverageFull || facts.ManifestSHA256 != current {
				t.Fatalf("got %d files with %s coverage at %s, want 2 with full coverage at %s",
					answer.Summary.Total.Count, facts.Coverage, facts.ManifestSHA256, current)
			}
		})
	}
}
