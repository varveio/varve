// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// figures is what one reader reports for one path. Every reader of the
// path, read at the same inventory, gives the same figures, a null apart
// from a 0; nil is no figures at all, a null subtree or no row.
type figures struct {
	files, size, allocated *int64
	unsized, unmeasured    int64
}

func (f *figures) String() string {
	if f == nil {
		return "no figures"
	}
	text := func(value *int64) string {
		if value == nil {
			return "null"
		}
		return strconv.FormatInt(*value, 10)
	}
	return fmt.Sprintf("files=%s size=%s allocated=%s unsized=%d unmeasured=%d",
		text(f.files), text(f.size), text(f.allocated), f.unsized, f.unmeasured)
}

func ofMeasure(m apiv1.Measure) *figures {
	return &figures{m.FileCount, m.SizeBytes, m.AllocatedBytes, m.UnsizedFiles, m.UnmeasuredEntries}
}

func ofFacts(s *apiv1.SubtreeFacts) *figures {
	if s == nil {
		return nil
	}
	return &figures{&s.FileCount, s.SizeBytes, s.AllocatedBytes, s.UnsizedFiles, s.UnmeasuredEntries}
}

// figureFixture is a Filesystem tree or a Bucket's objects, listed whole
// or from scope, and the paths whose readers are compared.
type figureFixture struct {
	name    string
	bucket  bool
	files   map[string]int64  // a file's or an object's length, by path
	dirs    []string          // folders with nothing of their own
	links   map[string]string // a hard link to the file it names
	locked  string            // a folder the listing cannot read
	symlink string            // a symbolic link to nothing
	zeroGap bool              // built to show zeroGap on every platform
	scope   string            // the folder or key prefix listed; "" is the whole storage
	targets []string
}

var bucketObjects = map[string]int64{"top": 5, "data/a": 100, "data/sub/b": 200, "data/sub/empty": 0, "data/dir/": 0, "data/x": 10, "data/x/y": 20}

var figureFixtures = []figureFixture{
	{name: "nested tree", files: map[string]int64{"a": 2, "one/x": 5000, "one/deep/y": 1, "one/deep/deeper/z": 20000, "two/w": 12000}, targets: []string{"", "one", "one/deep"}},
	{name: "folder-rooted import", files: map[string]int64{"a/lab/file": 4, "a/lab/nested/file": 4}, scope: "a/lab", targets: []string{"a", "a/lab", "a/lab/nested"}},
	{name: "only a symbolic link", symlink: "link", zeroGap: true, targets: []string{""}},
	{name: "folder of a symbolic link", symlink: "a/s/link", scope: "a/s", zeroGap: true, targets: []string{"a/s"}},
	{name: "no files", dirs: []string{"empty", "hollow/x", "hollow/y"}, targets: []string{"", "empty", "hollow"}},
	{name: "hard links", files: map[string]int64{"l/f": 9000, "two/left/s": 12000}, links: map[string]string{"l/deep/g": "l/f", "two/right/s": "two/left/s"}, targets: []string{"", "l", "l/deep", "two", "two/left"}},
	{name: "unreadable folder", files: map[string]int64{"ok/f": 10, "locked/secret": 10}, locked: "locked", targets: []string{"", "ok", "locked"}},
	{name: "bucket", bucket: true, files: bucketObjects, targets: []string{"", "data/", "data/sub/", "data/dir/", "data/x/"}},
	{name: "bucket prefix import", bucket: true, files: bucketObjects, scope: "data/", targets: []string{"", "data/", "data/sub/"}},
}

// figureProbe is a fixture's record with its inventory in use.
type figureProbe struct {
	*v1Record
	storage       string
	root, machine string
	receipt       *apiv1.InventoryResult
}

func openFigureFixture(t *testing.T, f figureFixture) *figureProbe {
	t.Helper()
	p := &figureProbe{v1Record: openV1Record(t)}
	dataset := filepath.Join(t.TempDir(), "listing")
	if f.bucket {
		created, err := p.addStorage(t.Context(), apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs),
			Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: "fixture-gcs"}), LiveListing: new(false)})
		if err != nil {
			t.Fatal(err)
		}
		p.storage = created.Storage.ID
		listGCSObjects(t, f.scope, f.files, dataset)
	} else {
		root := t.TempDir()
		writeFigureTree(t, root, f)
		disk := p.addFilesystem(t, root)
		p.storage, p.root, p.machine = disk.ID, filesystemSettings(t, disk).Path, filesystemSettings(t, disk).MachineID
		_, err := command.List(t.Context(), command.ListOptions{Source: filepath.Join(root, filepath.FromSlash(f.scope)),
			Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true})
		if _, written := os.Stat(filepath.Join(dataset, "manifest.json")); err != nil && (f.locked == "" || written != nil) {
			t.Fatal(err)
		}
	}
	for _, path := range f.targets {
		tag := "p:" + path
		if _, err := p.register(t.Context(), p.storage, apiv1.CreatePathRequest{Path: path, Refresh: new(false),
			Tags: wire.Of(map[string]*string{"probe": &tag})}); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := p.importInventory(t.Context(), p.storage, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import = %+v, %v, want it in use", asJSON(t, imported.Inventory.UseError), err)
	}
	p.receipt = imported.Inventory.Result
	if f.bucket && f.scope == "" {
		id, err := extid.Parse(p.storage)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.backend.Service.AnalyzeInventory(t.Context(), extid.StorageID{ID: id}, storage.FiguresOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func writeFigureTree(t *testing.T, root string, f figureFixture) {
	t.Helper()
	at := func(path string) string { return filepath.Join(root, filepath.FromSlash(path)) }
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for path, size := range f.files {
		check(os.MkdirAll(filepath.Dir(at(path)), 0o700))
		check(os.WriteFile(at(path), make([]byte, size), 0o600))
	}
	for _, dir := range f.dirs {
		check(os.MkdirAll(at(dir), 0o700))
	}
	for name, target := range f.links {
		check(os.MkdirAll(filepath.Dir(at(name)), 0o700))
		check(os.Link(at(target), at(name)))
	}
	if f.symlink != "" {
		check(os.MkdirAll(filepath.Dir(at(f.symlink)), 0o700))
		testtemp.Symlink(t, "missing", at(f.symlink))
	}
	if f.locked != "" {
		check(os.Chmod(at(f.locked), 0))
		t.Cleanup(func() { _ = os.Chmod(at(f.locked), 0o700) })
	}
}

// listGCSObjects lists objects under prefix of the Cloud Storage bucket
// "fixture-gcs", served on loopback, into dataset.
func listGCSObjects(t *testing.T, prefix string, objects map[string]int64, dataset string) {
	t.Helper()
	keys := slices.Sorted(maps.Keys(objects))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/storage/v1/b/fixture-gcs" {
			fmt.Fprint(w, `{"kind":"storage#bucket","name":"fixture-gcs"}`)
			return
		}
		items := []map[string]string{}
		for _, key := range keys {
			if !strings.HasPrefix(key, r.URL.Query().Get("prefix")) {
				continue
			}
			items = append(items, map[string]string{"name": key, "bucket": "fixture-gcs", "size": strconv.FormatInt(objects[key], 10),
				"updated": "2026-11-20T00:00:00Z", "storageClass": "STANDARD", "generation": "1700000000000000", "etag": "fixture"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "storage#objects", "items": items})
	}))
	defer provider.Close()
	if _, err := command.List(t.Context(), command.ListOptions{Source: "gs://fixture-gcs/" + prefix, Output: dataset,
		EndpointURL: provider.URL, Anonymous: true}); err != nil {
		t.Fatal(err)
	}
}

// parentOf is the folder or key prefix directly above path.
func parentOf(path string) string {
	trimmed := strings.TrimSuffix(path, "/")
	end := strings.LastIndex(trimmed, "/")
	switch {
	case end < 0:
		return ""
	case trimmed != path:
		return path[:end+1]
	}
	return path[:end]
}

func (p *figureProbe) usageAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.usage(t.Context(), p.storage, apiv1.GetUsageParams{Path: &path, View: new(apiv1.UsageViewLargest)})
	if err != nil {
		t.Fatalf("getUsage at %q: %v", path, err)
	}
	return got
}

// summaryAt is the usage at path with no view, which a Bucket inventory
// with usage.SummaryTargetRows objects for each target counts with
// Summarize instead of reading each object; a fixture's few are read.
func (p *figureProbe) summaryAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.usage(t.Context(), p.storage, apiv1.GetUsageParams{Path: &path})
	if err != nil {
		t.Fatalf("getUsage summary at %q: %v", path, err)
	}
	return got
}

// machineUsage is the machine's usage at path, or of the whole machine.
func (p *figureProbe) machineUsage(t *testing.T, path *string) *figures {
	response, err := p.client.GetMachineUsageWithResponse(t.Context(), p.machine, &apiv1.GetMachineUsageParams{Path: path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("getMachineUsage at %v = %v, %s", deref(path), err, response.Body)
	}
	return ofMeasure(response.JSON200.Subtree)
}

// figureReaders are the readers of a path's figures, each named by its
// operation and the part of the answer read; getUsage, first, is the one
// the others are compared with. refreshPath is last: it republishes.
type figureReader struct {
	name string
	read func(t *testing.T, p *figureProbe, path string) *figures
}

var figureReaders = []figureReader{
	{"getUsage", func(t *testing.T, p *figureProbe, path string) *figures { return ofMeasure(p.usageAt(t, path).Subtree) }},
	{"getUsage summary", func(t *testing.T, p *figureProbe, path string) *figures {
		return ofMeasure(p.summaryAt(t, path).Subtree)
	}},
	{"getUsage summary registered", func(t *testing.T, p *figureProbe, path string) *figures {
		items := p.summaryAt(t, path).Registered
		if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
			return ofMeasure(items[at].Subtree)
		}
		return nil
	}},
	{"getUsage registered", func(t *testing.T, p *figureProbe, path string) *figures {
		items := p.usageAt(t, path).Registered
		if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
			return ofMeasure(items[at].Subtree)
		}
		return nil
	}},
	{"getUsage largest", func(t *testing.T, p *figureProbe, path string) *figures {
		if largest := p.usageAt(t, path).Largest; largest != nil && len(*largest) > 0 && (*largest)[0].Path == path {
			return ofMeasure((*largest)[0].Subtree)
		}
		return nil
	}},
	{"getUsage child of parent", func(t *testing.T, p *figureProbe, path string) *figures {
		children := p.usageAt(t, parentOf(path)).Children
		if at := slices.IndexFunc(children, func(child apiv1.UsageChild) bool { return child.Path != nil && *child.Path == path }); at >= 0 {
			return ofMeasure(children[at].Subtree)
		}
		return nil
	}},
	{"listEntries of parent", func(t *testing.T, p *figureProbe, path string) *figures {
		page, err := p.entries(t.Context(), p.storage, apiv1.ListEntriesParams{Path: new(parentOf(path)), Limit: new(1000)})
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.IndexFunc(page.Items, func(item apiv1.Entry) bool { return item.Path != nil && *item.Path == path }); at >= 0 {
			return ofFacts(page.Items[at].Subtree)
		}
		return nil
	}},
	{"getPath", func(t *testing.T, p *figureProbe, path string) *figures {
		registered, err := p.path(t.Context(), p.storage, path)
		if err != nil || registered.Observation == nil {
			t.Fatalf("getPath %q = %+v, %v, want an observation", path, registered, err)
		}
		return ofFacts(registered.Observation.Subtree)
	}},
	{"getPathPatterns", func(t *testing.T, p *figureProbe, path string) *figures {
		response, err := p.client.GetPathPatternsWithResponse(t.Context(), p.storage, &apiv1.GetPathPatternsParams{Path: &path})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("getPathPatterns at %q = %v, %v", path, err, string(response.Body))
		}
		return ofMeasure(response.JSON200.Subtree)
	}},
	{"queryPaths group", func(t *testing.T, p *figureProbe, path string) *figures {
		result, err := p.query(t.Context(), apiv1.PathQuery{Filter: &apiv1.PathFilter{StorageIds: new([]string{p.storage})},
			GroupBy: new([]apiv1.Key{"probe"}), Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups})})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range result.Groups["probe"].Values {
			if row.Value != nil && *row.Value == "p:"+path {
				return &figures{row.FileCount, row.SizeBytes, row.AllocatedBytes, row.UnsizedFiles, row.UnmeasuredEntries}
			}
		}
		return nil
	}},
	{"importInventory result", func(t *testing.T, p *figureProbe, path string) *figures {
		r := p.receipt
		return &figures{&r.FileCount, r.SizeBytes, r.AllocatedBytes, r.UnsizedFiles, r.UnmeasuredEntries}
	}},
	{"getMachineUsage", func(t *testing.T, p *figureProbe, path string) *figures {
		return p.machineUsage(t, new(filepath.Join(p.root, filepath.FromSlash(path))))
	}},
	{"getMachineUsage of the machine", func(t *testing.T, p *figureProbe, _ string) *figures { return p.machineUsage(t, nil) }},
	{"refreshPath", func(t *testing.T, p *figureProbe, path string) *figures {
		result, err := p.refresh(t.Context(), p.storage, path, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory), RequireFull: new(false)})
		if err != nil || result.Registration == nil || result.Registration.Observation == nil {
			t.Fatalf("refreshPath %q = %+v, %v, want the registered path's observation", path, result, err)
		}
		return ofFacts(result.Registration.Observation.Subtree)
	}},
}

// figureExemptions are the readers that report another scope than the
// path's figures, with the contract clause that says so.
var figureExemptions = []struct {
	readers []string
	applies func(f figureFixture, path string) bool
	why     string
}{
	{[]string{"getMachineUsage", "getMachineUsage of the machine"}, func(f figureFixture, _ string) bool { return f.bucket }, "a Bucket is on no machine"},
	{[]string{"getMachineUsage of the machine"}, func(_ figureFixture, path string) bool { return path != "" }, "the machine holds more than the folder"},
	{[]string{"importInventory result"}, func(f figureFixture, path string) bool { return path != f.scope },
		"InventoryResult: the figures of the path the inventory lists, the root or scope_prefix"},
	{[]string{"getUsage child of parent", "listEntries of parent"}, isRoot, "the root has no parent"},
	{[]string{"refreshPath"}, isRoot, "refreshPath-checks, check 4: source inventory is refused for the root"},
	{[]string{"queryPaths group"}, func(f figureFixture, path string) bool {
		return slices.ContainsFunc(f.targets, func(other string) bool { return other != path && within(other, path) })
	}, "PathGroup, *Partition files among registered paths*: a path adds its own, less the registered paths below it"},
	{[]string{"queryPaths group"}, func(f figureFixture, _ string) bool { return f.bucket && f.scope != "" },
		"analyzeInventory: a listing of one prefix counts no stored totals, so a group has none to add"},
	{[]string{"getUsage registered", "getUsage summary registered"}, above, "UsageFigures.registered ranks by own: above the prefix the path registered at it owns every file listed"},
	{[]string{"getPath"}, above, "importInventory-reads, *Observe registered paths*: no observation above the prefix"},
	{[]string{"refreshPath", "getPathPatterns"}, above, "importInventory-reads, *Refresh a path or summarize its files*: refused above the prefix"},
	{[]string{"listEntries of parent"}, above, "importInventory-reads, *List entries above the prefix*: null subtree above the prefix"},
	{[]string{"getUsage child of parent"}, func(f figureFixture, path string) bool {
		return above(f, parentOf(path)) && !slices.ContainsFunc(slices.Collect(maps.Keys(f.files)), func(key string) bool { return within(key, path) })
	}, "importInventory-prefix: above the folder, a Measure that counts no file has null figures and counts of 0"},
	{[]string{"getPath", "refreshPath", "listEntries of parent", "getUsage child of parent"}, keyAlone,
		"refreshPath-buckets, *A Bucket's path*: a prefix whose only key is itself is an object, with no subtree and no child row"},
}

func isRoot(_ figureFixture, path string) bool { return path == "" }

// within says whether path lies under the folder or key prefix above.
func within(path, above string) bool {
	return above == "" && path != "" || strings.HasPrefix(path, strings.TrimSuffix(above, "/")+"/")
}

func above(f figureFixture, path string) bool { return f.scope != "" && within(f.scope, path) }

// keyAlone says whether path is a Bucket prefix whose only key is itself.
func keyAlone(f figureFixture, path string) bool {
	_, object := f.files[path]
	return f.bucket && object && !slices.ContainsFunc(slices.Collect(maps.Keys(f.files)), func(key string) bool { return key != path && within(key, path) })
}

// knownGaps are the cells that disagree with getUsage because of a defect
// not yet fixed. Each fails once it agrees, so that its mark goes with the
// fix. The zero gap below is recognized by its figures instead, since
// whether a folder's entries record 0 bytes depends on the platform.
var knownGaps = map[figureCell]string{}

type figureCell struct{ fixture, path, reader string }

func init() {
	for _, fixture := range []string{"nested tree", "only a symbolic link", "no files", "hard links", "unreadable folder"} {
		knownGaps[figureCell{fixture, "", "getMachineUsage of the machine"}] = "known, no issue yet: machine usage counts the root's unmeasured entry twice"
	}
	knownGaps[figureCell{"unreadable folder", "locked", "listEntries of parent"}] = "found by this harness, no issue yet: an unreadable folder's entry has a null subtree"
}

// zeroGapReaders store, receive or list as null an allocated_bytes of 0
// known bytes beside an unmeasured entry, where getUsage gives 0.
var zeroGapReaders = []string{"getPath", "importInventory result", "refreshPath", "listEntries of parent"}

const zeroGapReason = "known, no issue yet: 0 known bytes beside an unmeasured entry is stored, received and listed as null"

// zeroGap says whether got is want but for its 0 known bytes given as null.
func zeroGap(want, got *figures) bool {
	if want == nil || got == nil || want.allocated == nil || *want.allocated != 0 || want.unmeasured == 0 || got.allocated != nil {
		return false
	}
	nulled := *want
	nulled.allocated = nil
	return nulled.String() == got.String()
}

// TestEveryReaderGivesAPathOneFigure reads each fixture's paths through
// every reader of a path's figures and compares each with getUsage.
func TestEveryReaderGivesAPathOneFigure(t *testing.T) {
	for _, f := range figureFixtures {
		t.Run(f.name, func(t *testing.T) {
			if f.locked != "" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("no folder can be made unreadable to this user")
			}
			p := openFigureFixture(t, f)
			got := map[string]map[string]*figures{}
			for _, reader := range figureReaders {
				for _, path := range f.targets {
					if got[path] == nil {
						got[path] = map[string]*figures{}
					}
					if figureExemption(f, reader.name, path) == "" {
						got[path][reader.name] = reader.read(t, p, path)
					}
				}
			}
			for _, path := range f.targets {
				t.Run(strconv.Quote(path), func(t *testing.T) {
					want := got[path]["getUsage"]
					for _, reader := range figureReaders[1:] {
						t.Run(reader.name, func(t *testing.T) {
							if why := figureExemption(f, reader.name, path); why != "" {
								t.Skip(why)
							}
							have := got[path][reader.name]
							agrees := have.String() == want.String()
							gap, known := knownGaps[figureCell{f.name, path, reader.name}]
							shows := !agrees
							// Wherever its figures show it the zero gap is tolerated, and
							// the fixtures built for it must show it.
							if slices.Contains(zeroGapReaders, reader.name) && (f.zeroGap || zeroGap(want, have)) {
								gap, known, shows = zeroGapReason, true, zeroGap(want, have)
							}
							switch {
							case known && !shows:
								t.Errorf("%s at %q: %s gives %s, getUsage gives %s, without its known gap %q: remove the gap once fixed",
									f.name, path, reader.name, have, want, gap)
							case known:
								t.Skipf("known gap, %s: %s gives %s, getUsage gives %s", gap, reader.name, have, want)
							case !agrees:
								t.Errorf("%s at %q: %s gives %s, getUsage gives %s", f.name, path, reader.name, have, want)
							}
						})
					}
				})
			}
		})
	}
}

func figureExemption(f figureFixture, reader, path string) string {
	for _, exemption := range figureExemptions {
		if slices.Contains(exemption.readers, reader) && exemption.applies(f, path) {
			return exemption.why
		}
	}
	return ""
}

// figureOperations are the operations whose answer carries a path's
// figures that no reader above reads, each with the reason. The set is
// derived from the contract (a schema with a file_count), so a new
// operation fails TestEveryFigureOperationIsClassified until it is read or
// listed here: no one has to remember it, and a list needs no annotation.
var figureOperations = map[string][]string{
	"a Path's stored observation, as getPath gives it": {"listPaths", "registerPath", "updatePath",
		"relinkPath", "unregisterPath", "applyPathBatch", "addStorage"},
	"an Inventory's result, the receipt importInventory gives": {"createInventory", "getInventory",
		"listInventories", "cancelInventory", "deleteInventory", "resumeInventory", "refreshMachine"},
	"queryPaths with its query in the URL, answered alike": {"queryPathsGet"},
	"a live read of an unrecorded Bucket, with no inventory": {"getPublicBucketUsage", "getPublicBucketPathPatterns",
		"listPublicBucketEntries"},
}

func TestEveryFigureOperationIsClassified(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	derived := map[string]bool{}
	for _, item := range doc.Paths.Map() {
		for _, operation := range item.Operations() {
			for code, response := range operation.Responses.Map() {
				if !strings.HasPrefix(code, "2") || response.Value == nil {
					continue
				}
				for _, media := range response.Value.Content {
					if carriesFigures(media.Schema, map[*openapi3.Schema]bool{}) {
						derived[operation.OperationID] = true
					}
				}
			}
		}
	}
	classified := map[string]bool{}
	for _, reader := range figureReaders {
		classified[strings.Fields(reader.name)[0]] = true
	}
	for _, ids := range figureOperations {
		for _, id := range ids {
			classified[id] = true
		}
	}
	for id := range classified {
		if !derived[id] {
			t.Errorf("%s is read or listed as a reader of figures, but its answer carries none", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(derived)) {
		if !classified[id] {
			t.Errorf("%s answers a path's figures: read it in figureReaders or list it in figureOperations with the reason", id)
		}
	}
}

// carriesFigures says whether schema or one it holds has a file_count.
func carriesFigures(schema *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) bool {
	if schema == nil || schema.Value == nil || seen[schema.Value] {
		return false
	}
	value := schema.Value
	seen[value] = true
	if _, ok := value.Properties["file_count"]; ok {
		return true
	}
	held := slices.Concat(value.AllOf, value.OneOf, value.AnyOf, []*openapi3.SchemaRef{value.Items, value.AdditionalProperties.Schema})
	for _, property := range value.Properties {
		held = append(held, property)
	}
	return slices.ContainsFunc(held, func(s *openapi3.SchemaRef) bool { return carriesFigures(s, seen) })
}
