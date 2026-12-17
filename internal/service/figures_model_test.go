// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// figuresModel is what a test expects of a Bucket's stored figures from
// its objects and the steps taken alone, as buildFigures, *When stored
// figures are cleared*, says: the objects the inventory in use holds, the
// registered paths, the root among them, each with whether it is
// automatic, those of them that must have own figures, and the steps that
// left a path without them, or the figures incomplete, by the documented
// reason.
type figuresModel struct {
	id         extid.StorageID
	inventory  map[string]storeObject
	registered map[string]bool
	counted    map[string]bool
	fallbacks  map[string]int
}

// The documented reasons a step leaves a registered path without own
// figures, or the figures incomplete.
const (
	fallbackRelink   = "a relink registers its targets with no figures"
	fallbackWithheld = "a refresh leaves a path with none where the path above would not tell its newest time"
	fallbackCleared  = "a refresh clears the figures where the path above would not tell its newest time"
)

// newFiguresModel is the model of a count of objects with registered, by
// path, each with whether it is automatic: every registered path has own
// figures.
func newFiguresModel(id extid.StorageID, objects map[string]storeObject, registered map[string]bool) *figuresModel {
	model := &figuresModel{id: id, inventory: maps.Clone(objects), registered: maps.Clone(registered), fallbacks: map[string]int{}}
	model.registered[""] = false
	model.count()
	return model
}

// count is an inventory count: every registered path has own figures.
func (model *figuresModel) count() {
	model.counted = map[string]bool{}
	for path := range model.registered {
		model.counted[path] = true
	}
}

// uncounted are the registered paths that must have no own figures.
func (model *figuresModel) uncounted() []string {
	var paths []string
	for path := range model.registered {
		if !model.counted[path] {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

// owner is the path a key's object belongs to: the nearest registered
// path at or above it that within says counts.
func (model *figuresModel) owner(key string, within func(string) bool) (string, bool) {
	for _, path := range storage.PathAndAbove(model.id, key) {
		if _, registered := model.registered[path]; registered && within(path) {
			return path, true
		}
	}
	return "", false
}

// holder is the nearest registered path above path that has own figures.
func (model *figuresModel) holder(path string) string {
	for _, above := range storage.PathAndAbove(model.id, path)[1:] {
		if model.counted[above] {
			return above
		}
	}
	return ""
}

// heldBy are the objects of objects whose nearest registered path with
// own figures is holder.
func (model *figuresModel) heldBy(objects map[string]storeObject, holder string) []storeObject {
	var held []storeObject
	for key, object := range objects {
		if owner, _ := model.owner(key, func(path string) bool { return model.counted[path] }); owner == holder {
			held = append(held, object)
		}
	}
	return held
}

// register registers path, which takes its objects from the path above
// that holds them: with every listing of the test well within
// storage.ScanFileLimit, the registration rereads that path where the
// objects taken would leave its newest time untold, and the path always
// has own figures.
func (model *figuresModel) register(path string) {
	model.registered[path] = false
	model.counted[path] = true
}

// unregister gives the objects of path to the path above.
func (model *figuresModel) unregister(path string) {
	delete(model.registered, path)
	delete(model.counted, path)
}

// relink moves the manual registrations at or under path to to, with no
// own figures, and drops the automatic ones there.
func (model *figuresModel) relink(path, to string) {
	for _, moved := range slices.Sorted(maps.Keys(model.registered)) {
		if !strings.HasPrefix(moved, path) {
			continue
		}
		automatic := model.registered[moved]
		model.unregister(moved)
		if !automatic {
			model.registered[to+strings.TrimPrefix(moved, path)] = false
			model.fallbacks[fallbackRelink]++
		}
	}
}

// refresh writes the objects store holds under prefix into the inventory
// in use, as a refresh of the folder does, and keeps the figures as
// buildFigures says: every registered path under prefix has own figures
// counted from the new version, and the path above that held the objects
// of the range no path under it with own figures held gives them up,
// where it can then tell its newest time. Where it cannot, the paths of
// the range that had none and no path with figures above them in the
// range keep none, and the path above their objects; where it still
// cannot, the figures are cleared. It reports whether they were.
func (model *figuresModel) refresh(prefix string, store map[string]storeObject) bool {
	under := func(objects map[string]storeObject) map[string]storeObject {
		kept := map[string]storeObject{}
		for key, object := range objects {
			if strings.HasPrefix(key, prefix) {
				kept[key] = object
			}
		}
		return kept
	}
	old := maps.Clone(model.inventory)
	before, after := under(old), under(store)
	for key := range before {
		delete(model.inventory, key)
	}
	maps.Copy(model.inventory, after)

	inRange := func(path string) bool { return strings.HasPrefix(path, prefix) }
	var gained []string
	for path := range model.registered {
		if inRange(path) && !model.counted[path] {
			gained = append(gained, path)
		}
	}
	if _, registered := model.registered[prefix]; registered && model.counted[prefix] {
		model.gain(gained)
		return false
	}

	holder := model.holder(prefix)
	held := model.heldBy(old, holder)
	var oldRest []storeObject
	for key, object := range before {
		if owner, _ := model.owner(key, func(path string) bool { return model.counted[path] }); owner == holder {
			oldRest = append(oldRest, object)
		}
	}
	// The new version's rest: the objects of the range no registered path
	// there holds, and with withheld those that no path there with figures
	// before the version holds.
	rest := func(withheld bool) []storeObject {
		var objects []storeObject
		for key, object := range after {
			owner, ok := model.owner(key, inRange)
			if !ok || withheld && !model.counted[owner] && !model.countedAboveIn(owner, prefix) {
				objects = append(objects, object)
			}
		}
		return objects
	}
	if replaceTells(held, oldRest, rest(false)) {
		model.gain(gained)
		return false
	}
	if replaceTells(held, oldRest, rest(true)) {
		var kept []string
		for _, path := range gained {
			if model.countedAboveIn(path, prefix) {
				kept = append(kept, path)
			} else {
				model.fallbacks[fallbackWithheld]++
			}
		}
		model.gain(kept)
		return false
	}
	model.fallbacks[fallbackCleared]++
	return true
}

// countedAboveIn reports whether a registered path with own figures lies
// above path and at or under prefix.
func (model *figuresModel) countedAboveIn(path, prefix string) bool {
	for _, above := range storage.PathAndAbove(model.id, path)[1:] {
		if strings.HasPrefix(above, prefix) && model.counted[above] {
			return true
		}
	}
	return false
}

func (model *figuresModel) gain(paths []string) {
	for _, path := range paths {
		model.counted[path] = true
	}
}

// newest is the newest time of objects and how many have it.
func newest(objects []storeObject) (time.Time, int) {
	var at time.Time
	files := 0
	for _, object := range objects {
		switch {
		case object.modified.After(at):
			at, files = object.modified, 1
		case object.modified.Equal(at):
			files++
		}
	}
	return at, files
}

// replaceTells reports whether a path that held own, of which it gives
// up part and takes with, can tell its newest time from its figures
// alone (usage.ReplaceOwn): the objects of a Bucket's listing all have a
// time here.
func replaceTells(own, part, with []storeObject) bool {
	if len(part) == 0 || len(part) == len(own) {
		return true
	}
	ownAt, ownFiles := newest(own)
	partAt, partFiles := newest(part)
	if partAt.Before(ownAt) || partFiles < ownFiles {
		return true
	}
	withAt, _ := newest(with)
	return len(with) > 0 && !withAt.Before(ownAt)
}

// ownRow is a stored row of own figures: its objects, bytes, objects of no
// length, newest time, "" for none, and the objects that have it.
type ownRow struct {
	files, size, unsized int64
	newest               string
	newestFiles          int64
}

func parseOwnRow(value string) ownRow {
	var row ownRow
	fields := strings.Fields(value)
	if len(fields) == 4 {
		fields = slices.Insert(fields, 3, "")
	}
	if _, err := fmt.Sscan(strings.Join([]string{fields[0], fields[1], fields[2], fields[4]}, " "), &row.files, &row.size, &row.unsized, &row.newestFiles); err != nil {
		panic(fmt.Sprintf("own row %q: %v", value, err))
	}
	row.newest = fields[3]
	return row
}

func (row ownRow) String() string {
	return fmt.Sprintf("%d %d %d %s %d", row.files, row.size, row.unsized, row.newest, row.newestFiles)
}

// add is the own figures of row and other as one path's (usage.AddOwn).
func (row ownRow) add(other ownRow) ownRow {
	switch {
	case other.files == 0:
		return row
	case row.files == 0:
		return other
	}
	sum := ownRow{files: row.files + other.files, size: row.size + other.size, unsized: row.unsized + other.unsized}
	if row.newest != "" && other.newest != "" {
		sum.newest, sum.newestFiles = row.newest, row.newestFiles
		switch {
		case other.newest > row.newest:
			sum.newest, sum.newestFiles = other.newest, other.newestFiles
		case other.newest == row.newest:
			sum.newestFiles += other.newestFiles
		}
	}
	return sum
}

// heldRows are fresh's rows of own figures and classes, a count's of the
// listing with every path model registers, each given to the path that
// holds it in model: itself where it has own figures, and else the path
// above that does.
func (model *figuresModel) heldRows(fresh map[string]string) map[string]string {
	own := map[string]ownRow{}
	classes := map[string][6]int64{}
	for key, value := range fresh {
		kind, rest, _ := strings.Cut(key, " ")
		path, class, _ := strings.Cut(rest, " ")
		holder := path
		if !model.counted[path] {
			holder = model.holder(path)
		}
		switch kind {
		case "own":
			own[holder] = own[holder].add(parseOwnRow(value))
		case "class":
			var values [6]int64
			if _, err := fmt.Sscan(strings.Trim(value, "[]"), &values[0], &values[1], &values[2], &values[3], &values[4], &values[5]); err != nil {
				panic(err)
			}
			sum := classes[holder+" "+class]
			for at := range 5 {
				sum[at] += values[at]
			}
			sum[5] = values[5]
			classes[holder+" "+class] = sum
		}
	}
	rows := map[string]string{}
	for path, row := range own {
		rows["own "+path] = row.String()
	}
	for key, values := range classes {
		rows["class "+key] = fmt.Sprint(values)
	}
	return rows
}
