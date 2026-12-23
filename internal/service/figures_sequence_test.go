// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// sequenceOptions are what one sequence of steps on a counted Bucket does:
// the kinds of step it takes, how many, whether it counts again after
// each, whether its first count registers folders automatically, and
// whether it relinks a registered folder before the first step, which
// leaves it with no own totals.
type sequenceOptions struct {
	kinds       []string
	steps       int
	recount     bool
	automatic   bool
	relinkFirst bool
}

// sequenceFolders are the folders a sequence puts objects in and
// registers: names that sort around "/", nested ones, and doubled
// slashes.
var sequenceFolders = []string{"a/", "a/b/", "a/b-1/", "a/b/c/", "d/", "d/e/", "f/", "f/g/", "h//", "h//i/"}

// runSequence makes a Bucket of random objects, folder markers among
// them, with random folders and object keys registered, counts it, and
// takes the steps options asks for, each the same on a second record of
// the same objects, which a fresh count then counts (kept and fresh), and
// on a third, which takes the items of a batch as registrations one at a
// time, in the batch's order (single). A batch names paths above and
// under one another in any order, in some batches a path registered
// already, and in some, which are then not atomic, an item that is
// refused. After each step it checks the
// stored totals of kept against the objects and fresh's (wantKept): each
// path's own totals, every field and class, are those of its objects or
// it has none, and a path the step touched has fresh's profile, patterns
// and rules, and a path above a refreshed folder no current profile;
// after a batch, every stored total of kept is single's. A refresh may
// clear the figures instead, and a query then counts every path as
// uncounted (wantCleared); no other step may. At the end it compares the
// answers of queryPaths, grouped and summarized, with and without a
// filter, with fresh's. It adds the steps by kind to tally.
func runSequence(t *testing.T, random *rand.Rand, name string, options sequenceOptions, tally map[string]int) {
	t.Helper()
	classes := []string{"STANDARD", "STANDARD_IA", "GLACIER_IR"}
	store := testobjectstore.New(t, "example-lake")
	for index := range 4 + random.IntN(20) {
		folder := ""
		if random.IntN(5) > 0 {
			folder = sequenceFolders[random.IntN(len(sequenceFolders))]
		}
		key := fmt.Sprintf("%s%02d.dat", folder, index)
		size := 1 + random.Int64N(200_000)
		if folder != "" && random.IntN(6) == 0 {
			key, size = folder, 0 // a folder marker
		}
		store.Put(key, size, classes[random.IntN(len(classes))])
	}
	candidates := func() []string {
		paths := slices.Clone(sequenceFolders)
		for key := range store.Objects() {
			if !slices.Contains(paths, key) {
				paths = append(paths, key)
			}
		}
		slices.Sort(paths)
		return paths
	}
	var manual []string
	for _, path := range candidates() {
		if random.IntN(4) == 0 {
			manual = append(manual, path)
		}
	}
	kept, fresh, single := newBucketRecordOn(t, store, manual...), newBucketRecordOn(t, store, manual...), newBucketRecordOn(t, store, manual...)
	if options.automatic {
		kept.build(t, `{"register_parents": true, "register_min_objects": 3}`)
		fresh.build(t, `{"register_parents": true, "register_min_objects": 3}`)
		single.build(t, `{"register_parents": true, "register_min_objects": 3}`)
	} else {
		kept.count(t)
		single.count(t)
	}
	methods, _ := kept.methods(t)
	registered := map[string]bool{}
	for path, method := range methods {
		registered[path] = method != "manual"
	}
	delete(registered, "")

	every := func(step, method, target, body string, statuses ...int) {
		t.Helper()
		for _, record := range []bucketRecord{kept, fresh, single} {
			if status, answer := record.lister.serve(method, target, body); !slices.Contains(statuses, status) {
				t.Fatalf("%s: %s %s = %d %v", step, method, target, status, answer)
			}
		}
	}
	relink := func(step, path, to string) {
		every(step, http.MethodPost, "/api/v1/storage/lake/path/relink?path="+path, fmt.Sprintf(`{"to_path": %q}`, to), http.StatusOK)
		for _, moved := range slices.Sorted(maps.Keys(registered)) {
			if strings.HasPrefix(moved, path) {
				if !registered[moved] {
					registered[to+strings.TrimPrefix(moved, path)] = false
				}
				delete(registered, moved)
			}
		}
	}
	// relinkable is a manual registered folder and a folder to move it to
	// that neither holds, is under nor is above a registered path.
	relinkable := func(path string) (string, bool) {
		if !strings.HasSuffix(path, "/") || registered[path] {
			return "", false
		}
		if slices.ContainsFunc(slices.Collect(maps.Keys(registered)), func(other string) bool { return strings.HasPrefix(other, path) && registered[other] }) {
			return "", false
		}
		to := sequenceFolders[random.IntN(len(sequenceFolders))]
		if strings.HasPrefix(to, path) || strings.HasPrefix(path, to) || slices.ContainsFunc(slices.Collect(maps.Keys(registered)), func(other string) bool { return strings.HasPrefix(other, to) }) {
			return "", false
		}
		return to, true
	}
	if options.relinkFirst {
		for _, path := range slices.Sorted(maps.Keys(registered)) {
			if to, ok := relinkable(path); ok {
				relink(name+": relink first", path, to)
				break
			}
		}
	}

	for step := range options.steps {
		label := fmt.Sprintf("%s step %d", name, step)
		var touched []string
		refreshed := ""
		switch kind := options.kinds[random.IntN(len(options.kinds))]; kind {
		case "refresh":
			folder := sequenceFolders[random.IntN(len(sequenceFolders))]
			for change := range 1 + random.IntN(3) {
				keys := slices.DeleteFunc(slices.Sorted(maps.Keys(store.Objects())), func(key string) bool { return !strings.HasPrefix(key, folder) })
				switch {
				case len(keys) > 0 && random.IntN(3) == 0:
					store.Remove(keys[random.IntN(len(keys))])
				case len(keys) > 0 && random.IntN(2) == 0:
					store.Put(keys[random.IntN(len(keys))], 1+random.Int64N(200_000), classes[random.IntN(len(classes))])
				default:
					store.Put(fmt.Sprintf("%snew-%d-%d.dat", folder, step, change), 1+random.Int64N(200_000), classes[random.IntN(len(classes))])
				}
			}
			label += ": refresh " + folder
			every(label, http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+folder, `{}`, http.StatusOK, http.StatusAccepted)
			refreshed = folder
		case "unregister":
			// An automatic registration goes as a manual one does.
			paths := slices.Sorted(maps.Keys(registered))
			if len(paths) == 0 {
				continue
			}
			path := paths[random.IntN(len(paths))]
			label += ": unregister " + path
			if registered[path] {
				tally["automatic registrations unregistered"]++
			}
			every(label, http.MethodDelete, "/api/v1/storage/lake/path?path="+path+"&force=true", "", http.StatusOK)
			delete(registered, path)
		case "relink":
			paths := slices.Sorted(maps.Keys(registered))
			if len(paths) == 0 {
				continue
			}
			path := paths[random.IntN(len(paths))]
			to, ok := relinkable(path)
			if !ok {
				continue
			}
			label += ": relink " + path + " to " + to
			relink(label, path, to)
		case "register", "batch":
			paths := slices.DeleteFunc(candidates(), func(path string) bool { _, ok := registered[path]; return ok })
			if len(paths) == 0 {
				continue
			}
			touched = append(touched, paths[random.IntN(len(paths))])
			if kind == "register" {
				label += ": register " + touched[0]
				every(label, http.MethodPost, "/api/v1/storage/lake/paths", fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}, "refresh": false}`, touched[0]), http.StatusCreated)
				registered[touched[0]] = false
				break
			}
			// A batch names a path above or under one it names, where there
			// is one, and others, in any order.
			for range 1 + random.IntN(3) {
				nested := slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
					return slices.Contains(touched, path) || !slices.ContainsFunc(touched, func(other string) bool { return holds(path, other) || holds(other, path) })
				})
				if len(nested) > 0 && random.IntN(2) == 0 {
					touched = append(touched, nested[random.IntN(len(nested))])
				} else if path := paths[random.IntN(len(paths))]; !slices.Contains(touched, path) {
					touched = append(touched, path)
				}
			}
			random.Shuffle(len(touched), func(i, j int) { touched[i], touched[j] = touched[j], touched[i] })
			var items []string
			for _, path := range touched {
				items = append(items, fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}}`, path))
			}
			// A path registered already, by hand or by a count, anywhere.
			existing := ""
			if others := slices.Sorted(maps.Keys(registered)); len(others) > 0 && random.IntN(3) == 0 {
				existing = others[random.IntN(len(others))]
				items = slices.Insert(items, random.IntN(len(items)+1), fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}}`, existing))
			}
			// An item refused for its tag, before the last.
			refused := random.IntN(3) == 0
			if refused {
				items = slices.Insert(items, random.IntN(len(items)), `{"path": "refused/", "tags": {"varve.team": "keep"}}`)
			}
			atomic := !refused && random.IntN(2) == 0
			label += fmt.Sprintf(": batch %s (registered %q, atomic %t, refused item %t)", strings.Join(touched, " "), existing, atomic, refused)
			for _, record := range []bucketRecord{kept, fresh} {
				if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths/batch", fmt.Sprintf(`{"items": [%s], "atomic": %t}`, strings.Join(items, ", "), atomic)); status != http.StatusOK {
					t.Fatalf("%s: batch = %d %v", label, status, answer)
				}
			}
			for _, item := range items {
				want := []int{http.StatusCreated}
				switch {
				case strings.Contains(item, "varve.team"):
					want = []int{http.StatusBadRequest}
				case existing != "" && item == fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}}`, existing):
					want = []int{http.StatusOK, http.StatusCreated}
				}
				if status, answer := single.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", strings.TrimSuffix(item, "}")+`, "refresh": false}`); !slices.Contains(want, status) {
					t.Fatalf("%s: register %s alone = %d %v", label, item, status, answer)
				}
			}
			if slices.ContainsFunc(touched, func(path string) bool {
				return slices.ContainsFunc(touched, func(other string) bool { return other != path && holds(path, other) })
			}) {
				tally["batches naming a path under another"]++
			}
			if refused {
				tally["batches with an item refused"]++
			}
			if existing != "" {
				tally["batches naming a registered path"]++
				registered[existing] = false
			}
			for _, path := range touched {
				registered[path] = false
			}
			got, alone := kept.storedRows(t), single.storedRows(t)
			for _, key := range slices.Sorted(maps.Keys(got)) {
				if value, ok := alone[key]; !ok || value != got[key] {
					t.Errorf("%s: %s = %q; registered one at a time, %q", label, key, got[key], value)
				}
			}
			for _, key := range slices.Sorted(maps.Keys(alone)) {
				if _, ok := got[key]; !ok {
					t.Errorf("%s: %s is not stored; registered one at a time, %q", label, key, alone[key])
				}
			}
		}
		tally[strings.Fields(strings.SplitN(label, ": ", 2)[1])[0]]++

		got := kept.storedRows(t)
		if got["complete"] != "true" {
			if refreshed == "" {
				t.Fatalf("%s: the figures are no longer complete; only a refresh may clear them", label)
			}
			tally["refreshes that cleared the figures"]++
			wantCleared(t, label, kept, got)
			kept.count(t)
			single.count(t)
			continue
		}
		fresh.count(t)
		wantKept(t, label, store.Objects(), got, fresh.storedRows(t), touched, refreshed, tally)
		if t.Failed() {
			t.Fatalf("%s: registered %v, objects %v", label, slices.Sorted(maps.Keys(registered)), slices.Sorted(maps.Keys(store.Objects())))
		}
		if options.recount {
			kept.count(t)
			single.count(t)
		}
	}

	fresh.count(t)
	wantSameAnswers(t, name, kept, fresh, tally)
}

// wantKept checks got, the stored totals of the record that took a step,
// against objects, the listing, and fresh, a fresh count of the same
// listing with the same registered paths: complete, with fresh's
// registered paths; the own totals of each path exact or none
// (wantOwnRows); the profile and rules of each path with own totals that
// the step registered, or that lies at or under the folder it refreshed,
// fresh's; no current profile of a path above that folder, nor any
// profile of a path with no own totals. It adds to tally the paths
// checked and those with no own totals.
func wantKept(t *testing.T, step string, objects map[string]testobjectstore.Object, got, fresh map[string]string, touched []string, refreshed string, tally map[string]int) {
	t.Helper()
	var gotPaths, freshPaths []string
	for key := range got {
		if path, ok := strings.CutPrefix(key, "path "); ok {
			gotPaths = append(gotPaths, path)
		}
	}
	for key := range fresh {
		if path, ok := strings.CutPrefix(key, "path "); ok {
			freshPaths = append(freshPaths, path)
		}
	}
	slices.Sort(gotPaths)
	slices.Sort(freshPaths)
	if !slices.Equal(gotPaths, freshPaths) {
		t.Fatalf("%s: registered %q, fresh %q", step, gotPaths, freshPaths)
	}
	wantOwnRows(t, step, objects, got)

	counted := func(path string) bool { _, ok := got["own "+path]; return ok }
	for _, path := range gotPaths {
		switch {
		case !counted(path):
			tally["registered paths with no own totals"]++
			if value, ok := got["profile "+path]; ok {
				t.Errorf("%s: %s has no own totals and the profile %s", step, path, value)
			}
		case path != "":
			tally["registered paths whose own totals were checked"]++
		}
	}
	compare := func(path string) {
		if !counted(path) {
			return
		}
		for _, kind := range []string{"profile ", "rules "} {
			if got[kind+path] != fresh[kind+path] {
				t.Errorf("%s: %s%s = %q, a fresh count stores %q", step, kind, path, got[kind+path], fresh[kind+path])
			}
		}
	}
	for _, path := range touched {
		compare(path)
	}
	if refreshed == "" {
		return
	}
	for _, path := range gotPaths {
		switch {
		case strings.HasPrefix(path, refreshed):
			compare(path)
		case strings.HasPrefix(refreshed, path):
			if value := got["profile "+path]; strings.HasPrefix(value, "true") {
				t.Errorf("%s: the profile of %q is still current: its subtree changed", step, path)
			}
		}
	}
}

// ownerOf is the path among counted whose own totals hold the object at
// key: its exact key, then the nearest prefix ending in "/", then the
// root (usage.OwnFigures).
func ownerOf(counted map[string]bool, key string) string {
	for end := len(key); end > 0; end = strings.LastIndexByte(key[:end-1], '/') + 1 {
		if counted[key[:end]] {
			return key[:end]
		}
	}
	return ""
}

// holds reports whether key lies at path: is it, or is under it as a
// folder or the root.
func holds(path, key string) bool {
	return key == path || (path == "" || strings.HasSuffix(path, "/")) && strings.HasPrefix(key, path)
}

// wantOwnRows checks the own totals of got, rows of storedRows, against
// objects alone, by enumerating them: each object belongs to the nearest
// registered path that has own totals (ownerOf), and each such path's
// own row and class rows are exactly those of its objects, every class
// billed at the minimum stored for it. A path with no own totals, and no
// class rows, is no wrong number, but the objects the figures count at or
// under a registered path never exceed those there, and are all of them
// where the path has own totals.
func wantOwnRows(t *testing.T, step string, objects map[string]testobjectstore.Object, got map[string]string) {
	t.Helper()
	counted := map[string]bool{}
	for key := range got {
		if path, ok := strings.CutPrefix(key, "own "); ok {
			counted[path] = true
		}
	}
	held := map[string][]testobjectstore.Object{}
	for key, object := range objects {
		owner := ownerOf(counted, key)
		held[owner] = append(held[owner], object)
	}
	for path, objects := range held {
		if !counted[path] {
			t.Errorf("%s: %d objects belong to %q, which has no own totals", step, len(objects), path)
		}
	}

	for path := range counted {
		var files, size, atNewest int64
		var newest time.Time
		classes := map[string][]int64{}
		for _, object := range held[path] {
			files++
			size += object.Size
			classes[object.Class] = append(classes[object.Class], object.Size)
			switch {
			case object.Modified.After(newest):
				newest, atNewest = object.Modified, 1
			case object.Modified.Equal(newest):
				atNewest++
			}
		}
		fields := strings.Fields(got["own "+path])
		if len(fields) == 4 {
			fields = slices.Insert(fields, 3, "")
		}
		var row [4]int64
		if _, err := fmt.Sscan(strings.Join([]string{fields[0], fields[1], fields[2], fields[4]}, " "), &row[0], &row[1], &row[2], &row[3]); err != nil {
			t.Fatalf("%s: own row of %q, %q: %v", step, path, got["own "+path], err)
		}
		told, err := time.Parse(time.RFC3339Nano, fields[3])
		switch {
		case row[0] != files || row[1] != size || row[2] != 0:
			t.Errorf("%s: %q owns %q; its objects are %d of %d bytes", step, path, got["own "+path], files, size)
		case files == 0 && (fields[3] != "" || row[3] > 0):
			t.Errorf("%s: %q owns nothing and has newest time %q of %d objects", step, path, fields[3], row[3])
		case files > 0 && (err != nil || !told.Equal(newest) || row[3] != atNewest):
			t.Errorf("%s: %q has newest time %q of %d objects; want %v of %d", step, path, fields[3], row[3], newest, atNewest)
		}

		for label, lengths := range classes {
			var values [6]int64
			value, ok := got["class "+path+" "+label]
			if _, err := fmt.Sscan(strings.Trim(value, "[]"), &values[0], &values[1], &values[2], &values[3], &values[4], &values[5]); !ok || err != nil {
				t.Errorf("%s: %q has no class row of %q: %q", step, path, label, value)
				continue
			}
			want := [6]int64{5: values[5]}
			for _, length := range lengths {
				want[0]++
				want[1] += length
				want[3] += max(length, values[5])
				if length < values[5] {
					want[4]++
				}
			}
			if values != want {
				t.Errorf("%s: class %q of %q = %v; its objects give %v", step, label, path, values, want)
			}
		}
	}
	for key, value := range got {
		rest, class := strings.CutPrefix(key, "class ")
		path, label, _ := strings.Cut(rest, " ")
		if class && !slices.ContainsFunc(held[path], func(object testobjectstore.Object) bool { return object.Class == label }) {
			t.Errorf("%s: %s = %s, which none of its objects are", step, key, value)
		}
	}

	stored := ownCounts(got)
	for key := range got {
		path, registered := strings.CutPrefix(key, "path ")
		if !registered {
			continue
		}
		var sum, there [2]int64
		for below, own := range stored {
			if holds(path, below) {
				sum[0], sum[1] = sum[0]+own[0], sum[1]+own[1]
			}
		}
		for key, object := range objects {
			if holds(path, key) {
				there[0], there[1] = there[0]+1, there[1]+object.Size
			}
		}
		if sum[0] > there[0] || sum[1] > there[1] || counted[path] && sum != there {
			t.Errorf("%s: the figures count %d objects of %d bytes at or under %q, which holds %d of %d", step, sum[0], sum[1], path, there[0], there[1])
		}
	}
}

// wantCleared checks that a refresh left the figures of kept no longer
// complete, and that a query of its paths then adds no figure and counts
// them in without_stored_totals_count, whose note's step is an inventory analysis.
func wantCleared(t *testing.T, step string, kept bucketRecord, got map[string]string) {
	t.Helper()
	if got["complete"] != "false" {
		t.Errorf("%s: the figures are complete; the model clears them", step)
		return
	}
	answer := kept.queryAnswer(t, `{"include": ["summary"], "filter": {"storage_ids": ["`+kept.id.String()+`"]}}`)
	summary := swathtest.At(answer, "summary").(map[string]any)
	if uncounted, _ := summary["without_stored_totals_count"].(float64); summary["file_count"] != nil || uncounted < 1 || summary["totals_in_ancestor_count"] != float64(0) {
		t.Errorf("%s: a query of the cleared figures = %v, want the paths uncounted and no figure", step, summary)
	}
}

// wantSameAnswers compares the answers of queryPaths of kept, grouped by
// team and summarized, with and without a filter, with fresh's, the
// storage's ID and the times of reads aside. Where kept has registered
// paths with no own totals, their files count under the path above them,
// which can have another value: then the summary's figures of the
// unfiltered query are compared, and each such path must count in
// without_stored_totals_count or totals_in_ancestor_count of each answer.
func wantSameAnswers(t *testing.T, step string, kept, fresh bucketRecord, tally map[string]int) {
	t.Helper()
	rows, uncounted := kept.storedRows(t), 0
	for key := range rows {
		if path, ok := strings.CutPrefix(key, "path "); ok && rows["own "+path] == "" {
			uncounted++
		}
	}
	for _, filter := range []string{"", `, "query": "team:keep"`} {
		answers := [2]map[string]any{}
		for at, record := range []bucketRecord{kept, fresh} {
			answer := record.queryAnswer(t, `{"include": ["groups", "summary"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.id.String()+`"]`+filter+`}}`)
			delete(answer, "items")
			encoded, err := json.Marshal(normalized(answer))
			if err != nil {
				t.Fatal(err)
			}
			answers[at] = map[string]any{}
			if err := json.Unmarshal([]byte(strings.ReplaceAll(string(encoded), record.id.String(), "lake")), &answers[at]); err != nil {
				t.Fatal(err)
			}
		}
		got, want := answers[0], answers[1]
		if uncounted == 0 {
			tally["public answers compared whole"]++
			if !jsonEqual(got, want) {
				t.Errorf("%s: queryPaths with filter %q = %v, a fresh count's %v", step, filter, got, want)
			}
			continue
		}
		tally["public answers compared with paths counted above"]++
		summary := swathtest.At(got, "summary").(map[string]any)
		if summary["without_stored_totals_count"].(float64)+summary["totals_in_ancestor_count"].(float64) != float64(uncounted) {
			t.Errorf("%s: queryPaths with filter %q counts %v uncounted and %v counted above; %d paths have no own totals", step, filter, summary["without_stored_totals_count"], summary["totals_in_ancestor_count"], uncounted)
		}
		if filter != "" {
			continue
		}
		wantSummary := swathtest.At(want, "summary").(map[string]any)
		for _, field := range []string{"file_count", "size_bytes", "unsized_files", "last_modified_at", "estimated_storage_cost"} {
			if !jsonEqual(summary[field], wantSummary[field]) {
				t.Errorf("%s: the summary's %s = %v, a fresh count's %v", step, field, summary[field], wantSummary[field])
			}
		}
	}
}

// jsonEqual reports whether two decoded JSON values are equal.
func jsonEqual(left, right any) bool {
	encodedLeft, errLeft := json.Marshal(left)
	encodedRight, errRight := json.Marshal(right)
	return errLeft == nil && errRight == nil && string(encodedLeft) == string(encodedRight)
}

// TestRefreshKeepsFiguresOfAFreshCount counts random Buckets with random
// registered paths, then changes objects under a random folder,
// registered or not, adding, rewriting and removing them, refreshes it,
// and compares the stored totals with those a fresh count of the new
// version stores (runSequence). Half the sequences count again after each
// refresh; the other half do not, and relink a registered folder first,
// so that a refresh meets a path with no own totals, which it gives
// them. A refresh that clears the figures is followed by a count.
func TestRefreshKeepsFiguresOfAFreshCount(t *testing.T) {
	random := rand.New(rand.NewPCG(5, 13))
	tally := map[string]int{}
	for seed := range sequenceSeeds(24) {
		options := sequenceOptions{kinds: []string{"refresh"}, steps: 5, recount: seed%2 == 0, relinkFirst: seed%2 == 1, automatic: seed%3 == 0}
		runSequence(t, random, fmt.Sprintf("seed %d", seed), options, tally)
	}
	t.Logf("tally: %v", tally)
	if tally["registered paths whose own totals were checked"] == 0 {
		t.Fatal("no registered path had own totals: the steps checked the root alone")
	}
}

// sequenceSeeds is how many of n random sequences a test runs: a quarter
// under the race detector, where each costs several times as much. The
// sequences kept still take every option a seed chooses, and the reads
// and workers under each step still run under the detector.
func sequenceSeeds(n int) int {
	if raceEnabled {
		return n / 4
	}
	return n
}

// TestStepsKeepFiguresOfAFreshCount interleaves, on a counted Bucket,
// registrations one at a time and by batch, removals, relinks and
// refreshes of folders after objects under them were added, rewritten
// and removed, in one sequence with no count between them, folder
// markers, object keys and doubled slashes among the paths, and in some
// sequences automatic registrations, which removals take too; after each
// step it checks the stored totals against the objects and those a fresh
// count of the same listing with the same registered paths stores
// (runSequence).
func TestStepsKeepFiguresOfAFreshCount(t *testing.T) {
	random := rand.New(rand.NewPCG(17, 19))
	tally := map[string]int{}
	for seed := range sequenceSeeds(16) {
		options := sequenceOptions{kinds: []string{"refresh", "unregister", "relink", "register", "batch"}, steps: 12, automatic: seed%3 == 0}
		runSequence(t, random, fmt.Sprintf("seed %d", seed), options, tally)
	}
	t.Logf("tally: %v", tally)
	if tally["registered paths whose own totals were checked"] == 0 {
		t.Fatal("no registered path had own totals: the steps checked the root alone")
	}
	if tally["batches naming a path under another"] == 0 || tally["batches with an item refused"] == 0 || tally["batches naming a registered path"] == 0 {
		t.Fatal("no batch named a path under another, had an item refused or named a registered path")
	}
	if tally["automatic registrations unregistered"] == 0 {
		t.Fatal("no step unregistered an automatic registration")
	}
}

// TestABatchRegistersWhereTheFirstTookTheNewest registers, by one batch,
// two object keys at the root of a counted Bucket: c.dat, which holds the
// newest object of the root, and then b.dat, which holds the newest the
// root has left. Each registration alone stores the path's figures, the
// root's newest time being told by a read of its keys (analyzeInventory,
// *When stored totals are cleared*), and so should the batch: it reads
// b.dat's figures once c.dat's are published.
func TestABatchRegistersWhereTheFirstTookTheNewest(t *testing.T) {
	store := testobjectstore.New(t, "example-lake")
	for _, key := range []string{"a.dat", "b.dat", "c.dat"} {
		store.Put(key, 10, "STANDARD")
	}
	for _, atomic := range []bool{false, true} {
		record := newBucketRecordOn(t, store)
		record.count(t)
		if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths/batch", fmt.Sprintf(`{"items": [{"path": "c.dat"}, {"path": "b.dat"}], "atomic": %t}`, atomic)); status != http.StatusOK {
			t.Fatalf("batch, atomic %t = %d %v", atomic, status, answer)
		}
		if own := ownCounts(record.storedRows(t)); own["b.dat"] != [2]int64{1, 10} || own["c.dat"] != [2]int64{1, 10} || own[""] != [2]int64{1, 10} {
			t.Errorf("atomic %t: own totals %v, want each of the root, b.dat and c.dat with one object", atomic, own)
		}
	}
}
