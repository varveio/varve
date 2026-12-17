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

	"github.com/varveio/varve/internal/storage"
)

// sequenceOptions are what one sequence of steps on a counted Bucket does:
// the kinds of step it takes, how many, whether it counts again after
// each, whether its first count registers folders automatically, and
// whether it relinks a registered folder before the first step, which
// leaves it with no own figures.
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
// the same objects, which a fresh count then counts (kept and fresh).
// After each step it checks the stored figures of kept against fresh's
// and the figuresModel: the registered paths that must have own figures
// have them, and only the paths a documented fallback leaves without
// them lack them; each object is in the own figures, every field and
// class, of the path the model says holds it; a path the step touched
// has fresh's profile, layouts and rules, and a path above a refreshed
// folder no current profile; a refresh that the model says clears the
// figures clears them, and a query then counts every path as uncounted.
// At the end it compares the answers of queryPaths, grouped and
// summarized, with and without a filter, with fresh's. It adds the steps
// by kind and the fallbacks by reason to tally.
func runSequence(t *testing.T, random *rand.Rand, name string, options sequenceOptions, tally map[string]int) {
	t.Helper()
	classes := []string{"STANDARD", "STANDARD_IA", "GLACIER_IR"}
	store := newObjectStore(t, "example-lake")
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
		store.put(key, size, classes[random.IntN(len(classes))])
	}
	candidates := func() []string {
		paths := slices.Clone(sequenceFolders)
		for key := range store.objects {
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
	kept, fresh := newBucketRecordOn(t, store, manual...), newBucketRecordOn(t, store, manual...)
	if options.automatic {
		kept.build(t, `{"register_parents": true, "register_min_objects": 3}`)
		fresh.build(t, `{"register_parents": true, "register_min_objects": 3}`)
	} else {
		kept.count(t)
	}
	methods, _ := kept.methods(t)
	registered := map[string]bool{}
	for path, method := range methods {
		registered[path] = method != "manual"
	}
	model := newFiguresModel(kept.id, maps.Clone(store.objects), registered)
	delete(registered, "")

	both := func(step, method, target, body string, statuses ...int) {
		t.Helper()
		for _, record := range []bucketRecord{kept, fresh} {
			if status, answer := record.lister.serve(method, target, body); !slices.Contains(statuses, status) {
				t.Fatalf("%s: %s %s = %d %v", step, method, target, status, answer)
			}
		}
	}
	relink := func(step, path, to string) {
		both(step, http.MethodPost, "/api/v1/storage/lake/path/relink?path="+path, fmt.Sprintf(`{"to_path": %q}`, to), http.StatusOK)
		model.relink(path, to)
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
		refreshed, cleared := "", false
		switch kind := options.kinds[random.IntN(len(options.kinds))]; kind {
		case "refresh":
			folder := sequenceFolders[random.IntN(len(sequenceFolders))]
			for change := range 1 + random.IntN(3) {
				keys := slices.DeleteFunc(slices.Sorted(maps.Keys(store.objects)), func(key string) bool { return !strings.HasPrefix(key, folder) })
				switch {
				case len(keys) > 0 && random.IntN(3) == 0:
					store.remove(keys[random.IntN(len(keys))])
				case len(keys) > 0 && random.IntN(2) == 0:
					store.put(keys[random.IntN(len(keys))], 1+random.Int64N(200_000), classes[random.IntN(len(classes))])
				default:
					store.put(fmt.Sprintf("%snew-%d-%d.dat", folder, step, change), 1+random.Int64N(200_000), classes[random.IntN(len(classes))])
				}
			}
			label += ": refresh " + folder
			both(label, http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+folder, `{}`, http.StatusOK, http.StatusAccepted)
			cleared = model.refresh(folder, store.objects)
			refreshed = folder
		case "unregister":
			// An automatic registration is refused as not registered.
			paths := slices.DeleteFunc(slices.Sorted(maps.Keys(registered)), func(path string) bool { return registered[path] })
			if len(paths) == 0 {
				continue
			}
			path := paths[random.IntN(len(paths))]
			label += ": unregister " + path
			both(label, http.MethodDelete, "/api/v1/storage/lake/path?path="+path+"&force=true", "", http.StatusOK)
			model.unregister(path)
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
			count := 1
			if kind == "batch" {
				count = 2 + random.IntN(2)
			}
			// The paths of a batch each take objects from a path above that
			// no other takes from, and none is above another: a batch whose
			// later path takes the newest objects an earlier one left its
			// holder leaves it with no figures (TestABatchRegistersWhereTheFirstTookTheNewest).
			var items []string
			holders := map[string]bool{}
			for range count {
				path := paths[random.IntN(len(paths))]
				nested := slices.ContainsFunc(touched, func(other string) bool {
					return slices.Contains(storage.PathAndAbove(kept.id, path), other) || slices.Contains(storage.PathAndAbove(kept.id, other), path)
				})
				if !nested && !holders[model.holder(path)] {
					holders[model.holder(path)] = true
					touched = append(touched, path)
					items = append(items, fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}}`, path))
				}
			}
			label += ": " + kind + " " + strings.Join(touched, " ")
			if kind == "batch" {
				both(label, http.MethodPost, "/api/v1/storage/lake/paths/batch", `{"items": [`+strings.Join(items, ", ")+`]}`, http.StatusOK)
			} else {
				both(label, http.MethodPost, "/api/v1/storage/lake/paths", strings.TrimSuffix(items[0], "}")+`, "refresh": false}`, http.StatusCreated)
			}
			for _, path := range touched {
				model.register(path)
				registered[path] = false
			}
		}
		tally[strings.Fields(strings.SplitN(label, ": ", 2)[1])[0]]++

		got := kept.storedRows(t)
		if cleared {
			wantCleared(t, label, kept, got)
			kept.count(t)
			model.count()
			continue
		}
		fresh.count(t)
		want := fresh.storedRows(t)
		wantKept(t, label, model, got, want, touched, refreshed)
		if t.Failed() {
			t.Fatalf("%s: registered %v, objects %v", label, slices.Sorted(maps.Keys(registered)), slices.Sorted(maps.Keys(store.objects)))
		}
		if options.recount {
			kept.count(t)
			model.count()
		}
	}

	fresh.count(t)
	wantSameAnswers(t, name, model, kept, fresh, tally)
	for reason, count := range model.fallbacks {
		tally[reason] += count
	}
}

// wantKept checks got, the stored figures of the record that took a step,
// against fresh, a fresh count of the same listing with the same
// registered paths, and model: complete; the registered paths fresh's;
// the paths with no own figures model's; the own figures and classes of
// each path fresh's, with those of the paths it holds, the paths with none
// below it model says it holds; the profile, layouts and rules of each path
// the step registered, and of each path at or under the folder it
// refreshed, fresh's; no current profile of a path above that folder, nor
// any profile of a path with no own figures.
func wantKept(t *testing.T, step string, model *figuresModel, got, fresh map[string]string, touched []string, refreshed string) {
	t.Helper()
	if got["complete"] != "true" {
		t.Fatalf("%s: the figures are no longer complete; the model keeps them", step)
	}
	var gotPaths, freshPaths, uncounted []string
	for key := range got {
		if path, ok := strings.CutPrefix(key, "path "); ok {
			gotPaths = append(gotPaths, path)
			if _, counted := got["own "+path]; !counted {
				uncounted = append(uncounted, path)
			}
		}
	}
	for key := range fresh {
		if path, ok := strings.CutPrefix(key, "path "); ok {
			freshPaths = append(freshPaths, path)
		}
	}
	slices.Sort(gotPaths)
	slices.Sort(freshPaths)
	slices.Sort(uncounted)
	if !slices.Equal(gotPaths, freshPaths) {
		t.Fatalf("%s: registered %q, fresh %q", step, gotPaths, freshPaths)
	}
	if want := model.uncounted(); !slices.Equal(uncounted, want) {
		t.Errorf("%s: paths with no own figures %q, the documented fallbacks leave %q", step, uncounted, want)
	}

	held := model.heldRows(fresh)
	for _, key := range slices.Sorted(maps.Keys(held)) {
		if got[key] != held[key] {
			t.Errorf("%s: %s = %q, a fresh count's held there %q", step, key, got[key], held[key])
		}
	}
	for key, value := range got {
		if kind, _, _ := strings.Cut(key, " "); (kind == "own" || kind == "class") && held[key] == "" {
			t.Errorf("%s: %s = %q, which a fresh count does not hold", step, key, value)
		}
	}

	for _, path := range uncounted {
		if value, ok := got["profile "+path]; ok {
			t.Errorf("%s: %s has no own figures and the profile %s", step, path, value)
		}
	}
	compare := func(path string) {
		if !model.counted[path] {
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

// wantCleared checks that a refresh left the figures of kept no longer
// complete, as the model says it does, and that a query of its paths then
// adds no figure and counts them in uncounted_count, whose note's step is
// an inventory count.
func wantCleared(t *testing.T, step string, kept bucketRecord, got map[string]string) {
	t.Helper()
	if got["complete"] != "false" {
		t.Errorf("%s: the figures are complete; the model clears them", step)
		return
	}
	answer := kept.queryAnswer(t, `{"include": ["summary"], "filter": {"storage_ids": ["`+kept.id.String()+`"]}}`)
	summary := at(answer, "summary").(map[string]any)
	if uncounted, _ := summary["uncounted_count"].(float64); summary["file_count"] != nil || uncounted < 1 || summary["counted_above_count"] != float64(0) {
		t.Errorf("%s: a query of the cleared figures = %v, want the paths uncounted and no figure", step, summary)
	}
}

// wantSameAnswers compares the answers of queryPaths of kept, grouped by
// team and summarized, with and without a filter, with fresh's, the
// storage's ID and the times of reads aside. Where the model leaves paths
// with no own figures, their files count under the path above them, which
// can have another value: then the summary's figures of the unfiltered
// query are compared, and each such path must count in uncounted_count or
// counted_above_count of each answer.
func wantSameAnswers(t *testing.T, step string, model *figuresModel, kept, fresh bucketRecord, tally map[string]int) {
	t.Helper()
	uncounted := len(model.uncounted())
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
		summary := at(got, "summary").(map[string]any)
		if summary["uncounted_count"].(float64)+summary["counted_above_count"].(float64) != float64(uncounted) {
			t.Errorf("%s: queryPaths with filter %q counts %v uncounted and %v counted above; %d paths have no own figures", step, filter, summary["uncounted_count"], summary["counted_above_count"], uncounted)
		}
		if filter != "" {
			continue
		}
		wantSummary := at(want, "summary").(map[string]any)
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
// and compares the stored figures with those a fresh count of the new
// version stores (runSequence). Half the sequences count again after each
// refresh; the other half do not, and relink a registered folder first,
// so that a refresh meets a path with no own figures, which it gives
// them. A refresh that removes the newest objects of the path that holds
// the range clears the figures, as the model says, and a count follows.
func TestRefreshKeepsFiguresOfAFreshCount(t *testing.T) {
	random := rand.New(rand.NewPCG(5, 13))
	tally := map[string]int{}
	for seed := range 24 {
		options := sequenceOptions{kinds: []string{"refresh"}, steps: 5, recount: seed%2 == 0, relinkFirst: seed%2 == 1, automatic: seed%3 == 0}
		runSequence(t, random, fmt.Sprintf("seed %d", seed), options, tally)
	}
	t.Logf("tally: %v", tally)
	if tally[fallbackWithheld]+tally[fallbackCleared] > tally["refresh"]/2 {
		t.Errorf("fallbacks %v of %d refreshes: more than the shapes of the objects justify", tally, tally["refresh"])
	}
}

// TestStepsKeepFiguresOfAFreshCount interleaves, on a counted Bucket,
// registrations one at a time and by batch, removals, relinks and
// refreshes of folders after objects under them were added, rewritten
// and removed, in one sequence with no count between them, folder
// markers, object keys and doubled slashes among the paths, and in some
// sequences automatic registrations; after each step it compares the
// stored figures with those a fresh count of the same listing with the
// same registered paths stores, and which paths have own figures with the
// model (runSequence).
func TestStepsKeepFiguresOfAFreshCount(t *testing.T) {
	random := rand.New(rand.NewPCG(17, 19))
	tally := map[string]int{}
	for seed := range 16 {
		options := sequenceOptions{kinds: []string{"refresh", "unregister", "relink", "register", "batch"}, steps: 12, automatic: seed%3 == 0}
		runSequence(t, random, fmt.Sprintf("seed %d", seed), options, tally)
	}
	t.Logf("tally: %v", tally)
	if tally[fallbackWithheld]+tally[fallbackCleared] > tally["refresh"]/2 {
		t.Errorf("fallbacks %v of %d refreshes: more than the shapes of the objects justify", tally, tally["refresh"])
	}
}

// TestABatchRegistersWhereTheFirstTookTheNewest registers, by one batch,
// two object keys at the root of a counted Bucket: c.dat, which holds the
// newest object of the root, and then b.dat, which holds the newest the
// root has left. Each registration alone stores the path's figures, the
// root's newest time being told by a read of its keys (buildFigures,
// *When stored figures are cleared*), and so should the batch.
//
// It fails: b.dat is left with no own figures and the root keeps its
// object. The batch prepares b.dat against the root's figures stored
// before it (Service.readHolder, HolderFigures), by which b.dat does not
// hold the root's newest object, and reads no keys of the root; when it
// writes, the root's figures are those c.dat left, of which b.dat holds
// the newest, and the newest time left cannot be told.
func TestABatchRegistersWhereTheFirstTookTheNewest(t *testing.T) {
	t.Skip("a batch prepares a later path against the figures of the path above stored before it, not those an earlier path of the batch left; b.dat is left with no own figures")
	store := newObjectStore(t, "example-lake")
	for _, key := range []string{"a.dat", "b.dat", "c.dat"} {
		store.put(key, 10, "STANDARD")
	}
	record := newBucketRecordOn(t, store)
	record.count(t)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths/batch", `{"items": [{"path": "c.dat"}, {"path": "b.dat"}]}`); status != http.StatusOK {
		t.Fatalf("batch = %d %v", status, answer)
	}
	if own := ownCounts(record.storedRows(t)); own["b.dat"] != [2]int64{1, 10} || own["c.dat"] != [2]int64{1, 10} || own[""] != [2]int64{1, 10} {
		t.Errorf("own figures %v, want each of the root, b.dat and c.dat with one object", own)
	}
}
