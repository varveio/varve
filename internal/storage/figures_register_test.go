// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// lakeObject is one object of a fakeLake: its length, -1 for none; its
// storage class; and its modification time in Unix microseconds, with
// dated false for none.
type lakeObject struct {
	key      string
	size     int64
	class    string
	modified int64
	dated    bool
}

// fakeLake is a Bucket's listing held in memory, sorted by key, that a
// count and a registration read as they read the inventory in use
// (storage.FiguresReader, storage.PathFiguresReader). It records the keys
// of each read of one path, can refuse such reads, and can hold one at a
// barrier.
type fakeLake struct {
	objects []lakeObject

	mu      sync.Mutex
	read    []string
	refuse  bool
	barrier func(path string)
	counted func()
}

func (lake *fakeLake) ListBucketChildren(context.Context, storage.BucketRecord, storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	return storage.BucketChildrenResult{}, errors.New("fake lake: no children")
}

func (lake *fakeLake) ReadFigures(ctx context.Context, _ extid.StorageID, _ storage.FiguresSource, request usage.FiguresRequest) (usage.Figures, error) {
	figures, err := usage.BuildFigures(ctx, lakeListing(lake.objects), request)
	lake.mu.Lock()
	counted := lake.counted
	lake.mu.Unlock()
	if counted != nil {
		counted()
	}
	return figures, err
}

func (lake *fakeLake) ReadPathFigures(ctx context.Context, _ extid.StorageID, _ storage.FiguresSource, path string, request usage.FiguresRequest) (usage.Figures, error) {
	lake.mu.Lock()
	refuse, barrier := lake.refuse, lake.barrier
	lake.mu.Unlock()
	if barrier != nil {
		barrier(path)
	}
	if refuse {
		return usage.Figures{}, errors.New("fake lake: this listing cannot be read here")
	}
	var under []lakeObject
	for _, object := range lake.objects {
		if object.key == path || (path == "" || strings.HasSuffix(path, "/")) && strings.HasPrefix(object.key, path) {
			under = append(under, object)
		}
	}
	lake.mu.Lock()
	for _, object := range under {
		lake.read = append(lake.read, object.key)
	}
	lake.mu.Unlock()
	return usage.BuildFigures(ctx, lakeListing(under), request)
}

// keysRead are the keys the reads of one path have read since the last
// call.
func (lake *fakeLake) keysRead() []string {
	lake.mu.Lock()
	defer lake.mu.Unlock()
	read := lake.read
	lake.read = nil
	return read
}

// lakeListing is objects in key order as an ordered listing of up to n
// ranges.
type lakeListing []lakeObject

func (listing lakeListing) Ranges(_ context.Context, n int) ([]usage.OrderedRange, error) {
	var ranges []usage.OrderedRange
	size := max((len(listing)+n-1)/max(n, 1), 1)
	for start := 0; start < len(listing); start += size {
		ranges = append(ranges, lakeRange(listing[start:min(start+size, len(listing))]))
	}
	return ranges, nil
}

type lakeRange []lakeObject

func (objects lakeRange) Scan(ctx context.Context, fn func(usage.Batch) error) error {
	for start := 0; start < len(objects); start += 3 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(lakeBatch(objects[start:min(start+3, len(objects))])); err != nil {
			return err
		}
	}
	return nil
}

type lakeBatch []lakeObject

func (batch lakeBatch) Len() int          { return len(batch) }
func (batch lakeBatch) Key(i int) []byte  { return []byte(batch[i].key) }
func (batch lakeBatch) Size(i int) int64  { return batch[i].size }
func (lakeBatch) Kind(int) ([]byte, bool) { return nil, false }
func (lakeBatch) Identity(int) usage.Identity {
	return usage.Identity{}
}

func (batch lakeBatch) LastModified(i int) (int64, bool) {
	return batch[i].modified, batch[i].dated
}

func (batch lakeBatch) StorageClass(i int) ([]byte, bool) {
	if batch[i].class == "" {
		return nil, false
	}
	return []byte(batch[i].class), true
}

// lakeRecord is a service over its own record with a Bucket whose
// inventory in use is lake.
type lakeRecord struct {
	service *storage.Service
	store   *storesqlite.Store
	id      extid.StorageID
	lake    *fakeLake
}

// newLakeRecord adds a Bucket to a new record and puts lake in use for it,
// as a whole listing of every object, ended after every object's time.
func newLakeRecord(t *testing.T, lake *fakeLake) lakeRecord {
	t.Helper()
	ctx := t.Context()
	service := testServiceWith(t, storage.Machine{}, storage.Readers{Buckets: lake})
	store := storeOf(t, service)
	id := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-lake", Region: stringPointer("us-east-1")})

	ended := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	inventory := extid.Payload{7}
	manifest := strings.Repeat("ab", 32)
	files := int64(len(lake.objects))
	_, _, err := store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: "/lake", ImportedAt: ended,
		Result: storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, ListingStartedAt: &ended, ListingFinishedAt: ended,
			ManifestSHA256: manifest, FileCount: &files,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, Location: "/lake", PublishedAt: ended, ManifestSHA256: manifest, AttachedAt: ended, ListingFinishedAt: &ended}
	if _, err := store.AttachInventoryHandle(ctx, id, handle, nil); err != nil {
		t.Fatal(err)
	}
	return lakeRecord{service: service, store: store, id: id, lake: lake}
}

// count runs an inventory count that registers nothing automatically.
func (record lakeRecord) count(t *testing.T) {
	t.Helper()
	if _, err := record.service.BuildFigures(t.Context(), record.id, storage.FiguresOptions{}); err != nil {
		t.Fatalf("count: %v", err)
	}
}

func (record lakeRecord) register(t *testing.T, path string) {
	t.Helper()
	written, err := record.service.CreatePath(t.Context(), record.id, path, storage.PathPatch{})
	if err != nil || !written.Created {
		t.Fatalf("register %q = (%+v, %v), want it registered", path, written, err)
	}
}

// relink moves the registration of path, and those under it, to to.
func (record lakeRecord) relink(t *testing.T, path, to string) {
	t.Helper()
	if _, err := record.service.RelinkPath(t.Context(), storage.NamedStorage{ID: record.id}, path, to); err != nil {
		t.Fatalf("relink %q to %q: %v", path, to, err)
	}
}

func (record lakeRecord) unregister(t *testing.T, path string) {
	t.Helper()
	err := record.service.UnregisterPath(t.Context(), storage.NamedStorage{ID: record.id}, path, true, func(storage.MetadataState) error { return nil })
	if err != nil {
		t.Fatalf("unregister %q: %v", path, err)
	}
}

// lakeFigures is what the record stores of a Bucket's figures: whether
// they are complete, every registered path, and of each that has them,
// its own figures, its profile, its layouts and its rules, as JSON.
type lakeFigures struct {
	complete bool
	paths    []string
	own      map[string]usage.OwnFigures
	profiles map[string]string
	layouts  map[string]string
	rules    map[string]string
}

func (record lakeRecord) figures(t *testing.T) lakeFigures {
	t.Helper()
	ctx := t.Context()
	stored, err := record.store.StoredFigures(ctx, record.id, "", true)
	if err != nil {
		t.Fatal(err)
	}
	figures := lakeFigures{complete: stored.Complete, own: stored.Own, profiles: map[string]string{}, layouts: map[string]string{}, rules: map[string]string{}}
	for _, registration := range stored.Registrations {
		figures.paths = append(figures.paths, registration.Path)
	}
	slices.Sort(figures.paths)
	for _, path := range figures.paths {
		at, err := record.store.StoredFigures(ctx, record.id, path, false)
		if err != nil {
			t.Fatal(err)
		}
		if profile, ok := at.Profiles[path]; ok {
			encoded, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			figures.profiles[path] = string(encoded)
		}
		layouts, err := record.store.StoredLayouts(ctx, record.id, path)
		if err != nil {
			t.Fatal(err)
		}
		if layouts.Summary != nil {
			figures.layouts[path] = string(layouts.Summary)
		}
	}
	rules, err := record.store.LayoutRules(ctx, record.id)
	if err != nil {
		t.Fatal(err)
	}
	for path, set := range rules {
		figures.rules[path] = string(set.Rules)
	}
	return figures
}

// wantFresh checks the figures got, kept by registrations and removals
// since a count, against fresh, a count of the same listing with the same
// registered paths: complete; each path with own figures has fresh's own
// figures, with those of the paths below it that have none (whose objects
// it holds), and fresh's profile, layouts and rules. A path with no own
// figures has no profile.
func wantFresh(t *testing.T, step string, got, fresh lakeFigures) {
	t.Helper()
	if !got.complete || !fresh.complete {
		t.Fatalf("%s: complete = %t, fresh %t; want both", step, got.complete, fresh.complete)
	}
	if !slices.Equal(got.paths, fresh.paths) {
		t.Fatalf("%s: paths %q, fresh %q", step, got.paths, fresh.paths)
	}
	want := map[string]usage.OwnFigures{}
	for _, path := range fresh.paths {
		holder := path
		for {
			if _, counted := got.own[holder]; counted {
				break
			}
			holder = holder[:strings.LastIndexByte(strings.TrimSuffix(holder, "/"), '/')+1]
			for holder != "" && !slices.Contains(got.paths, holder) {
				holder = holder[:strings.LastIndexByte(strings.TrimSuffix(holder, "/"), '/')+1]
			}
		}
		want[holder] = usage.AddOwn(want[holder], fresh.own[path])
	}
	for _, path := range got.paths {
		own, counted := got.own[path]
		if !counted {
			if _, ok := got.profiles[path]; ok {
				t.Errorf("%s: %q has no own figures and a profile", step, path)
			}
			continue
		}
		if !usage.SameOwn(own, want[path]) {
			t.Errorf("%s: own figures of %q = %+v, want %+v", step, path, own, want[path])
		}
		if got.profiles[path] != fresh.profiles[path] {
			t.Errorf("%s: profile of %q = %s, want %s", step, path, got.profiles[path], fresh.profiles[path])
		}
		if got.layouts[path] != fresh.layouts[path] {
			t.Errorf("%s: layouts of %q = %s, want %s", step, path, got.layouts[path], fresh.layouts[path])
		}
		if got.rules[path] != fresh.rules[path] {
			t.Errorf("%s: rules of %q = %s, want %s", step, path, got.rules[path], fresh.rules[path])
		}
	}
}

// randomLake is a listing of up to 60 objects under a few nested folders:
// names that sort around "/", doubled slashes, folder markers, objects of
// no length, several storage classes, and times from a few values, so
// that many tie, or none.
func randomLake(random *rand.Rand) []lakeObject {
	names := []string{"a", "b", "a-1", "a.b", "", "z"}
	classes := []string{"", "STANDARD", "STANDARD_IA", "GLACIER_IR"}
	times := []int64{1_700_000_000_000_000, 1_710_000_000_000_000, 1_720_000_000_000_000}
	keys := map[string]lakeObject{}
	for range 1 + random.IntN(60) {
		var key strings.Builder
		for depth := random.IntN(4); depth > 0; depth-- {
			key.WriteString(names[random.IntN(len(names))] + "/")
		}
		object := lakeObject{size: random.Int64N(300_000), class: classes[random.IntN(len(classes))]}
		switch random.IntN(8) {
		case 0:
			object.size = 0 // a folder marker
		case 1:
			object.size = -1
			key.WriteString(names[random.IntN(len(names))])
		default:
			key.WriteString(names[random.IntN(len(names))] + ".dat")
		}
		if random.IntN(10) > 0 {
			object.modified, object.dated = times[random.IntN(len(times))]+random.Int64N(2), true
		}
		object.key = key.String()
		if object.key != "" {
			keys[object.key] = object
		}
	}
	var objects []lakeObject
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		objects = append(objects, keys[key])
	}
	return objects
}

// candidates are paths a test registers in objects: every folder of a
// key, every key, and a folder and a key that hold nothing.
func candidates(objects []lakeObject) []string {
	seen := map[string]bool{"none/": true, "a/none": true}
	for _, object := range objects {
		seen[object.key] = true
		for at := strings.IndexByte(object.key, '/'); at >= 0; at = strings.IndexByte(object.key[at+1:], '/') + at + 1 {
			seen[object.key[:at+1]] = true
			if strings.IndexByte(object.key[at+1:], '/') < 0 {
				break
			}
		}
	}
	delete(seen, "")
	return slices.Sorted(maps.Keys(seen))
}

// registrationModel is which registered paths of a fakeLake must have own
// figures after registrations, removals and relinks since a count, from
// the objects alone, as buildFigures says: a relink's targets have none;
// a registration's path has its own, but where the objects it takes from
// the nearest path above with own figures hold every object of that path
// modified at its newest time, or one with no time, beside others, and
// that path holds more than ScanFileLimit objects; and the counted ones
// keep theirs.
type registrationModel struct {
	objects   []lakeObject
	counted   map[string]bool
	uncounted map[string]bool
	fallbacks map[string]int
}

func newRegistrationModel(objects []lakeObject) *registrationModel {
	return &registrationModel{objects: objects, counted: map[string]bool{"": true}, uncounted: map[string]bool{}, fallbacks: map[string]int{}}
}

// count is an inventory count of registered: every path has own figures.
func (model *registrationModel) count(registered map[string]bool) {
	model.counted, model.uncounted = map[string]bool{"": true}, map[string]bool{}
	for path, ok := range registered {
		if ok {
			model.counted[path] = true
		}
	}
}

// at reports whether key lies at path: is it, or is under it as a folder.
func at(path, key string) bool {
	return key == path || (path == "" || strings.HasSuffix(path, "/")) && strings.HasPrefix(key, path)
}

// holder is the nearest path with own figures above path, and the
// objects whose nearest path with own figures it is.
func (model *registrationModel) holder(path string) (string, []lakeObject) {
	holder := ""
	for counted := range model.counted {
		if counted != path && at(counted, path) && len(counted) >= len(holder) && (counted == "" || strings.HasSuffix(counted, "/")) {
			holder = counted
		}
	}
	var held []lakeObject
	for _, object := range model.objects {
		if owner := model.owner(object.key); owner == holder {
			held = append(held, object)
		}
	}
	return holder, held
}

func (model *registrationModel) owner(key string) string {
	owner := ""
	for counted := range model.counted {
		if at(counted, key) && (len(counted) > len(owner) || counted == key) && owner != key {
			owner = counted
		}
	}
	return owner
}

const fallbackNewestAbove = "the newest time left above is not told and that path holds more than ScanFileLimit objects"

func (model *registrationModel) register(path string) {
	holder, held := model.holder(path)
	var taken []lakeObject
	for _, object := range held {
		if at(path, object.key) {
			taken = append(taken, object)
		}
	}
	files := 0
	for _, object := range model.objects {
		if at(holder, object.key) {
			files++
		}
	}
	if !subtractTells(held, taken) && int64(files) > storage.ScanFileLimit {
		model.uncounted[path] = true
		model.fallbacks[fallbackNewestAbove]++
		return
	}
	model.counted[path] = true
}

func (model *registrationModel) unregister(path string) {
	delete(model.counted, path)
	delete(model.uncounted, path)
}

func (model *registrationModel) relink(path, to string, moved []string) {
	for _, from := range moved {
		model.unregister(from)
		model.uncounted[to+strings.TrimPrefix(from, path)] = true
		model.fallbacks["a relink registers its targets with no figures"]++
	}
}

// subtractTells reports whether a path that holds own and gives up part
// can tell the newest time it keeps from its figures (usage.SubtractOwn).
func subtractTells(own, part []lakeObject) bool {
	if len(part) == 0 || len(part) == len(own) {
		return true
	}
	newest := func(objects []lakeObject) (int64, int, bool) {
		var at int64
		files := 0
		for _, object := range objects {
			if !object.dated {
				return 0, 0, false
			}
			switch {
			case files == 0 || object.modified > at:
				at, files = object.modified, 1
			case object.modified == at:
				files++
			}
		}
		return at, files, true
	}
	ownAt, ownFiles, ownDated := newest(own)
	partAt, partFiles, partDated := newest(part)
	switch {
	case !ownDated:
		return partDated
	case partAt < ownAt:
		return true
	}
	return partFiles < ownFiles
}

// wantModel checks that the paths of got with no own figures are those
// model says.
func wantModel(t *testing.T, step string, model *registrationModel, got lakeFigures) {
	t.Helper()
	var uncounted []string
	for _, path := range got.paths {
		if _, ok := got.own[path]; !ok {
			uncounted = append(uncounted, path)
		}
	}
	if want := slices.Sorted(maps.Keys(model.uncounted)); !slices.Equal(uncounted, want) {
		t.Errorf("%s: paths with no own figures %q, the documented fallbacks leave %q", step, uncounted, want)
	}
}

// TestRegistrationsKeepFiguresOfAFreshCount counts random listings with
// random registered paths, then registers, unregisters and relinks paths
// one at a time, and after each step compares every stored figure with a
// fresh count of the same listing with the same registered paths: a
// relinked path has no own figures, and the path above it holds its
// objects. Refreshes interleave with these steps in the service's
// TestStepsKeepFiguresOfAFreshCount, which lists objects for real. Every other
// listing is read with ScanFileLimit at 3, so that a registration whose
// holder's newest time cannot be told often leaves its path with no
// figures, and later steps register and unregister around such paths.
func TestRegistrationsKeepFiguresOfAFreshCount(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11))
	uncounted, steps, registers, counted, relinks := 0, 0, 0, 0, 0
	fallbacks := map[string]int{}
	limit := storage.ScanFileLimit
	t.Cleanup(func() { storage.ScanFileLimit = limit })
	for seed := range 40 {
		storage.ScanFileLimit = limit
		if seed%2 == 1 {
			storage.ScanFileLimit = 3
		}
		lake := &fakeLake{objects: randomLake(random)}
		kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
		paths := candidates(lake.objects)
		registered := map[string]bool{}
		for _, path := range paths {
			if random.IntN(3) == 0 {
				kept.register(t, path)
				fresh.register(t, path)
				registered[path] = true
			}
		}
		kept.count(t)
		model := newRegistrationModel(lake.objects)
		model.count(registered)

		for step := range 8 {
			path := paths[random.IntN(len(paths))]
			name := fmt.Sprintf("seed %d step %d", seed, step)
			folders := slices.DeleteFunc(slices.Clone(paths), func(candidate string) bool { return !strings.HasSuffix(candidate, "/") })
			to := folders[random.IntN(len(folders))]
			clear := !strings.HasPrefix(to, path) && !strings.HasPrefix(path, to) && !slices.ContainsFunc(slices.Collect(maps.Keys(registered)), func(other string) bool {
				return registered[other] && strings.HasPrefix(other, to)
			})
			switch {
			case registered[path] && strings.HasSuffix(path, "/") && clear && random.IntN(2) == 0:
				name += ": relink " + path + " to " + to
				kept.relink(t, path, to)
				fresh.relink(t, path, to)
				var movedPaths []string
				for _, moved := range slices.Sorted(maps.Keys(registered)) {
					if registered[moved] && strings.HasPrefix(moved, path) {
						movedPaths = append(movedPaths, moved)
					}
				}
				model.relink(path, to, movedPaths)
				for _, moved := range slices.Sorted(maps.Keys(registered)) {
					if registered[moved] && strings.HasPrefix(moved, path) {
						registered[moved] = false
						registered[to+strings.TrimPrefix(moved, path)] = true
					}
				}
				fresh.count(t)
				relinked := kept.figures(t)
				wantFresh(t, name, relinked, fresh.figures(t))
				wantModel(t, name, model, relinked)
				if t.Failed() {
					t.Fatalf("%s: listing %+v", name, lake.objects)
				}
				steps++
				relinks++
				continue
			case registered[path]:
				name += ": unregister " + path
				kept.unregister(t, path)
				fresh.unregister(t, path)
				model.unregister(path)
			default:
				name += ": register " + path
				kept.register(t, path)
				fresh.register(t, path)
				model.register(path)
			}
			registered[path] = !registered[path]
			fresh.count(t)
			got := kept.figures(t)
			wantFresh(t, name, got, fresh.figures(t))
			wantModel(t, name, model, got)
			if t.Failed() {
				t.Fatalf("%s: listing %+v", name, lake.objects)
			}
			uncounted += len(got.paths) - len(got.own)
			steps++
			if registered[path] {
				registers++
				if _, ok := got.own[path]; ok {
					counted++
				}
			}
		}
		for reason, count := range model.fallbacks {
			fallbacks[reason] += count
		}
	}
	t.Logf("%d steps, %d of them registrations, %d with own figures, and %d relinks; %d registered paths left with no own figures, summed over the steps", steps, registers, counted, relinks, uncounted)
	t.Logf("fallbacks: %v", fallbacks)
	if fallbacks[fallbackNewestAbove] > registers/4 {
		t.Errorf("%d of %d registrations left with no figures: more than the listings of more than ScanFileLimit objects justify", fallbacks[fallbackNewestAbove], registers)
	}
}

// focusLake is a small listing: names that sort before and after "a/b/",
// a folder marker, an object of no length, a doubled slash, an object at
// the root, a folder of three objects, and a/n/, which holds the object
// of a/ modified last.
func focusLake() *fakeLake {
	at := func(day int64) int64 { return 1_760_000_000_000_000 + day*86_400_000_000 }
	return &fakeLake{objects: []lakeObject{
		{key: "a//double.dat", size: 1, class: "STANDARD", modified: at(1), dated: true},
		{key: "a/b-1/w.dat", size: 5, modified: at(2), dated: true},
		{key: "a/b/c/", size: 0, class: "STANDARD", modified: at(0), dated: true},
		{key: "a/b/c/z.dat", size: 30, class: "GLACIER_IR", modified: at(1), dated: true},
		{key: "a/b/y.dat", size: 20, class: "STANDARD_IA", modified: at(3), dated: true},
		{key: "a/b0.dat", size: 7, class: "STANDARD", modified: at(2), dated: true},
		{key: "a/d/e/f", size: -1, class: "STANDARD", modified: at(3), dated: true},
		{key: "a/n/new.dat", size: 2, class: "STANDARD", modified: at(9), dated: true},
		{key: "a/x.dat", size: 10, class: "STANDARD", modified: at(2), dated: true},
		{key: "k", size: 3, class: "STANDARD", modified: at(4), dated: true},
		{key: "p/q/r/1", size: 1, class: "STANDARD", modified: at(5), dated: true},
		{key: "p/q/r/2", size: 1, class: "STANDARD", modified: at(5), dated: true},
		{key: "p/q/r/3", size: 1, class: "STANDARD", modified: at(6), dated: true},
		{key: "p/q/s", size: 1, class: "STANDARD", modified: at(6), dated: true},
		{key: "top.bin", size: 100, class: "STANDARD", modified: at(10), dated: true},
	}}
}

// counted are the paths of got that have own figures.
func (figures lakeFigures) counted() []string {
	return slices.Sorted(maps.Keys(figures.own))
}

// TestRegisteringKeepsFiguresWhereverThePathLies registers one path at a
// time where it lies among those registered when they were counted, and
// unregisters it again: the figures are a fresh count's after each, the
// path has its own, its read holds only the keys at or under it, and
// unregistering it gives back the figures counted, byte for byte. Where
// the path holds every object the path above it owns modified last, beside
// others, the figures cannot tell the newest time left above: the read is
// of that path's keys, or, where it holds more than ScanFileLimit objects,
// the registered path has no figures.
func TestRegisteringKeepsFiguresWhereverThePathLies(t *testing.T) {
	tests := []struct {
		name       string
		registered []string
		path       string
		holder     string
		limit      int64
	}{
		{name: "above two registered paths", registered: []string{"a/b/c/", "a/d/e/"}, path: "a/"},
		{name: "under a registered path", registered: []string{"a/"}, path: "a/d/"},
		{name: "between two", registered: []string{"a/", "a/b/c/"}, path: "a/b/"},
		{name: "a sibling", registered: []string{"a/b/"}, path: "a/b-1/"},
		{name: "a child of the root", registered: []string{"a/b/"}, path: "p/"},
		{name: "a folder of no object", registered: []string{"a/"}, path: "none/"},
		{name: "an object's key", registered: []string{"a/"}, path: "a/x.dat"},
		{name: "an object's key at the root", path: "k"},
		{name: "a doubled slash", registered: []string{"a/"}, path: "a//"},
		{name: "the objects modified last above it", registered: []string{"a/", "a/b/"}, path: "a/n/", holder: "a/"},
		{name: "the objects modified last above it, of many objects", registered: []string{"a/"}, path: "a/n/", holder: "a/", limit: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.limit > 0 {
				limit := storage.ScanFileLimit
				storage.ScanFileLimit = test.limit
				t.Cleanup(func() { storage.ScanFileLimit = limit })
			}
			lake := focusLake()
			kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
			for _, path := range test.registered {
				kept.register(t, path)
				fresh.register(t, path)
			}
			kept.count(t)
			counted := kept.figures(t)
			lake.keysRead()

			kept.register(t, test.path)
			fresh.register(t, test.path)
			fresh.count(t)
			got := kept.figures(t)
			wantFresh(t, "register "+test.path, got, fresh.figures(t))
			wantCounted := append([]string{""}, test.registered...)
			if test.limit == 0 {
				wantCounted = append(wantCounted, test.path)
			}
			slices.Sort(wantCounted)
			if !slices.Equal(got.counted(), wantCounted) {
				t.Errorf("paths with own figures = %q, want %q: every registered path, %s but where the read of the path above would be too large", got.counted(), wantCounted, test.path)
			}
			// The keys of the path, then, where read, those of the holder.
			var want []string
			for _, scope := range []string{test.path, test.holder} {
				if scope == "" {
					break
				}
				for _, object := range lake.objects {
					if object.key == scope || strings.HasSuffix(scope, "/") && strings.HasPrefix(object.key, scope) {
						want = append(want, object.key)
					}
				}
				if test.limit > 0 {
					break
				}
			}
			if read := lake.keysRead(); !slices.Equal(read, want) {
				t.Errorf("the registration read %q, want %q", read, want)
			}

			kept.unregister(t, test.path)
			if after := kept.figures(t); !reflect.DeepEqual(after, counted) {
				t.Errorf("after unregistering %s: %+v, want the figures counted, %+v", test.path, after, counted)
			}
		})
	}
}

// TestRegisteringOverAutomaticRegistrations registers p/ by hand and
// counts with registration by object count, which registers p/q/ and
// p/q/r/, then unregisters p/ and registers it again: its read counts the
// automatic ones under it, and its figures are a fresh count's.
// Registering p/q/ by hand makes it a manual registration, answered as a
// new one, and changes no figure.
func TestRegisteringOverAutomaticRegistrations(t *testing.T) {
	lake := &fakeLake{objects: slices.DeleteFunc(focusLake().objects, func(object lakeObject) bool { return !strings.HasPrefix(object.key, "p/") })}
	kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
	kept.register(t, "p/")
	if _, err := kept.service.BuildFigures(t.Context(), kept.id, storage.FiguresOptions{RegisterMinObjects: 3, RegisterLimit: 10}); err != nil {
		t.Fatal(err)
	}
	if got := kept.figures(t).paths; !slices.Equal(got, []string{"", "p/", "p/q/", "p/q/r/"}) {
		t.Fatalf("automatic registrations = %q", got)
	}
	before := kept.figures(t)
	if written, err := kept.service.CreatePath(t.Context(), kept.id, "p/q/", storage.PathPatch{}); err != nil || !written.Created || !written.Changed {
		t.Fatalf("register p/q/ by hand = (%+v, %v), want it registered anew", written, err)
	}
	if after := kept.figures(t); !reflect.DeepEqual(after, before) {
		t.Errorf("registering the automatic p/q/ by hand changed the figures: %+v, want %+v", after, before)
	}

	kept.unregister(t, "p/")
	kept.register(t, "p/")
	for _, path := range []string{"p/", "p/q/", "p/q/r/"} {
		fresh.register(t, path)
	}
	fresh.count(t)
	got := kept.figures(t)
	wantFresh(t, "register p/ over automatic registrations", got, fresh.figures(t))
	if !slices.Equal(got.counted(), []string{"", "p/", "p/q/", "p/q/r/"}) {
		t.Errorf("paths with own figures = %q, want every one", got.counted())
	}
}

// TestRegisteringWithoutARead registers a path where no read can keep the
// figures exact. Where they are complete and the listing cannot be read
// here, the path has no figures, its objects stay with the path above,
// and every other path keeps its own: the figures stay complete. Where
// they are not complete, never counted, of another inventory than the one
// in use, or of an imported listing of one prefix, nothing is read and
// they stay as they were.
func TestRegisteringWithoutARead(t *testing.T) {
	t.Run("a listing that cannot be read here", func(t *testing.T) {
		lake := focusLake()
		kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
		kept.register(t, "a/")
		fresh.register(t, "a/")
		kept.count(t)
		lake.refuse = true
		kept.register(t, "a/b/")
		fresh.register(t, "a/b/")
		fresh.count(t)
		got := kept.figures(t)
		wantFresh(t, "register a/b/ unread", got, fresh.figures(t))
		if !slices.Equal(got.counted(), []string{"", "a/"}) {
			t.Errorf("paths with own figures = %q, want a/b/ to have none", got.counted())
		}
		if _, ok := got.layouts["a/b/"]; ok {
			t.Error("a/b/ has layouts")
		}
	})
	t.Run("never counted", func(t *testing.T) {
		lake := focusLake()
		kept := newLakeRecord(t, lake)
		kept.register(t, "a/")
		if got := kept.figures(t); got.complete || len(got.own) > 0 || len(lake.keysRead()) > 0 {
			t.Errorf("figures = %+v, read %q; want none and no read", got, lake.read)
		}
	})
	t.Run("another inventory in use", func(t *testing.T) {
		lake := focusLake()
		kept := newLakeRecord(t, lake)
		kept.count(t)
		ended := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		inventory, manifest := extid.Payload{8}, strings.Repeat("cd", 32)
		_, _, err := kept.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
			ID: inventory, StorageID: kept.id, Location: "/lake2", ImportedAt: ended,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &ended, ListingFinishedAt: ended, ManifestSHA256: manifest},
		})
		if err != nil {
			t.Fatal(err)
		}
		handle := storage.InventoryHandleRecord{InventoryID: &inventory, Location: "/lake2", PublishedAt: ended, ManifestSHA256: manifest, AttachedAt: ended}
		if _, err := kept.store.AttachInventoryHandle(t.Context(), kept.id, handle, nil); err != nil {
			t.Fatal(err)
		}
		kept.register(t, "a/")
		if got := kept.figures(t); got.complete || len(lake.keysRead()) > 0 {
			t.Errorf("figures complete %t, read %q; want neither", got.complete, lake.read)
		}
	})
	t.Run("a listing of one prefix", func(t *testing.T) {
		lake := focusLake()
		kept := testServiceWith(t, storage.Machine{}, storage.Readers{Buckets: lake})
		store := storeOf(t, kept)
		id := addTestBucket(t, kept, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-lake", Region: stringPointer("us-east-1")})
		ended := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		inventory, manifest := extid.Payload{9}, strings.Repeat("ef", 32)
		_, _, err := store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
			ID: inventory, StorageID: id, Location: "/lake", ImportedAt: ended, ScopePrefix: "a/",
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &ended, ListingFinishedAt: ended, ManifestSHA256: manifest},
		})
		if err != nil {
			t.Fatal(err)
		}
		handle := storage.InventoryHandleRecord{InventoryID: &inventory, ScopePrefix: "a/", Location: "/lake", PublishedAt: ended, ManifestSHA256: manifest, AttachedAt: ended}
		if _, err := store.AttachInventoryHandle(t.Context(), id, handle, nil); err != nil {
			t.Fatal(err)
		}
		record := lakeRecord{service: kept, store: store, id: id, lake: lake}
		if _, err := kept.BuildFigures(t.Context(), id, storage.FiguresOptions{}); err == nil {
			t.Fatal("a count of a listing of one prefix stored figures")
		}
		record.register(t, "a/b/")
		if got := record.figures(t); got.complete || len(lake.keysRead()) > 0 {
			t.Errorf("figures complete %t, read %q; want neither", got.complete, lake.read)
		}
	})
}

// TestCanceledRegistrationWritesNothing cancels a registration while it
// reads: the path is not registered and the figures are as counted.
func TestCanceledRegistrationWritesNothing(t *testing.T) {
	lake := focusLake()
	kept := newLakeRecord(t, lake)
	kept.count(t)
	counted := kept.figures(t)

	ctx, cancel := context.WithCancel(t.Context())
	lake.barrier = func(string) { cancel() }
	if _, err := kept.service.CreatePath(ctx, kept.id, "a/", storage.PathPatch{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled registration = %v, want it canceled", err)
	}
	if after := kept.figures(t); !reflect.DeepEqual(after, counted) {
		t.Errorf("after a canceled registration: %+v, want the figures counted, %+v", after, counted)
	}
}

// TestRegistrationDuringACount registers a path while a count reads: the
// count stores nothing, and the registration keeps the figures exact.
func TestRegistrationDuringACount(t *testing.T) {
	lake := focusLake()
	kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
	kept.count(t)
	lake.counted = func() {
		lake.counted = nil
		kept.register(t, "a/b/")
	}
	_, err := kept.service.BuildFigures(t.Context(), kept.id, storage.FiguresOptions{})
	assertCode(t, err, "INVENTORY_CONFLICT")

	fresh.register(t, "a/b/")
	fresh.count(t)
	got := kept.figures(t)
	wantFresh(t, "register a/b/ during a count", got, fresh.figures(t))
	if !slices.Contains(got.counted(), "a/b/") {
		t.Errorf("a/b/ has no own figures: %q", got.counted())
	}
}

// TestRegistrationsAtOnce registers two paths at once, each read done
// before either writes: siblings both keep their figures, and of nested
// paths the one written second keeps them only where its read still holds.
// No figure is lost either way.
func TestRegistrationsAtOnce(t *testing.T) {
	for _, pair := range [][2]string{{"a/b/", "a/d/"}, {"a/", "a/b/"}, {"a/b/", "a/"}} {
		t.Run(pair[0]+" and "+pair[1], func(t *testing.T) {
			lake := focusLake()
			kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
			kept.count(t)
			var reads sync.WaitGroup
			reads.Add(2)
			lake.barrier = func(string) {
				reads.Done()
				reads.Wait()
			}
			var writes sync.WaitGroup
			for _, path := range pair {
				writes.Go(func() {
					if _, err := kept.service.CreatePath(t.Context(), kept.id, path, storage.PathPatch{}); err != nil {
						t.Errorf("register %s: %v", path, err)
					}
				})
			}
			writes.Wait()
			for _, path := range pair {
				fresh.register(t, path)
			}
			fresh.count(t)
			got := kept.figures(t)
			wantFresh(t, "register "+pair[0]+" and "+pair[1]+" at once", got, fresh.figures(t))
			t.Logf("paths with own figures: %q", got.counted())
		})
	}
}

// TestRegisteringStoresTheLayoutsOfACount registers a folder of more files
// than a sample holds: its layouts are an estimate, with the rules learned
// for it, the same as a fresh count stores.
func TestRegisteringStoresTheLayoutsOfACount(t *testing.T) {
	lake := &fakeLake{}
	for run := range 50 {
		for step := range 100 {
			key := fmt.Sprintf("big/run-%03d/step-%02d.bin", run, step)
			lake.objects = append(lake.objects, lakeObject{key: key, size: int64(1000 + step), class: "STANDARD", modified: 1_760_000_000_000_000 + int64(run), dated: true})
		}
	}
	lake.objects = append(lake.objects, lakeObject{key: "top.bin", size: 1, class: "STANDARD", modified: 1_770_000_000_000_000, dated: true})
	kept, fresh := newLakeRecord(t, lake), newLakeRecord(t, lake)
	kept.count(t)
	kept.register(t, "big/")
	fresh.register(t, "big/")
	fresh.count(t)
	got := kept.figures(t)
	wantFresh(t, "register big/", got, fresh.figures(t))
	if got.layouts["big/"] == "" || got.rules["big/"] == "" {
		t.Errorf("big/ has layouts %q and rules %q, want both", got.layouts["big/"], got.rules["big/"])
	}
}
