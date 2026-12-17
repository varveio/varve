// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// profileTop is how many extensions a profile lists by name, and
	// ListedChildren how many child folders, each with its split by
	// storage class; they keep a profile to tens of kilobytes at most. A
	// usage report lists as many child folders at most, whatever it is
	// read from.
	profileTop     = 32
	ListedChildren = 256

	// trackedExtensions bounds the extensions a folder's counts keep by
	// name: past it they keep those first by extensionOrder and add the
	// others to the rest. Below it, which real listings stay (the largest
	// Bucket met has 7,191 at its root), a profile lists the true leading
	// extensions by bytes. An extension kept costs about 100 bytes
	// (extensionTally); a range holds at most one count of them for each
	// folder open at its key, and the counts of the paths kept.
	trackedExtensions = 1 << 13

	// trackedClasses bounds the storage classes one build counts. Each
	// folder keeps a figure for every class its range has met, so classes
	// multiply with folders; providers have a few dozen at most, and a
	// listing with more fails the build (ErrStorageClasses) rather than
	// add up classes whose minimums differ. A range fails at the first
	// object past it.
	trackedClasses = 256
)

// ErrStorageClasses refuses a listing that names more storage classes than
// a build of stored figures counts (trackedClasses).
var ErrStorageClasses = fmt.Errorf("usage: the listing names more than %d storage classes", trackedClasses)

// errKeyOrder refuses a range whose keys do not ascend, which a count in
// key order cannot place.
var errKeyOrder = fmt.Errorf("%w: the keys of a range are out of order", ErrInvalidObject)

// OrderedListing is a listing that can be read in ranges of consecutive
// keys, each in key order.
type OrderedListing interface {
	// Ranges divides the listing into at most n ranges that hold every
	// object once, each a run of consecutive keys, in key order.
	Ranges(ctx context.Context, n int) ([]OrderedRange, error)
}

// OrderedRange is one range of an OrderedListing. Scan hands fn its
// objects in batches, in ascending key order, from one goroutine.
type OrderedRange interface {
	Scan(ctx context.Context, fn func(Batch) error) error
}

// FiguresRequest is what BuildFigures counts a Bucket listing by. Paths
// are the Bucket's registered paths; the root, "", is counted whether it
// is among them or not. ClassMinimums are the least bytes the provider
// bills for one object of a storage class, as Request.ClassMinimums.
// Workers is how many ranges the listing is read in at once. Truncated
// says the listing left something out, which every profile then says. A
// positive FolderMinimum also keeps, as a path of the figures, every
// folder, a key prefix ending in "/", of at least that many objects
// (Figures.Folders). Of the folders it finds that are not among Paths, it
// keeps none whose name Nameable, where not nil, refuses, and none past the
// first FoundLimit, where positive: it only counts them (Figures.Unnamed,
// Figures.Unkept), so that a caller that can keep no more than FoundLimit
// learns how many there are without holding their figures. Which folders
// take the first FoundLimit places depends on which range reaches them
// first: once Unkept is positive, the paths and own figures are not those
// of any other read, and a caller uses only the counts, to refuse.
//
// Reference is the end of the listing, which a usage report counts ages
// and months against (Request.Reference), and UnreadEntries the entries
// the listing could not read (Run.UnreadEntries).
//
// Observe, where not nil, is called once for each range, and the observer
// it returns is given every object of that range in key order
// (FiguresObserver). With ObserveOnly the build counts nothing but gives
// the objects to the observers, and its Figures say nothing. Sample, where
// not nil, makes the samples of each path's own objects
// (PathFigures.Sample).
type FiguresRequest struct {
	Paths         []string
	ClassMinimums map[string]int64
	Workers       int
	Truncated     bool
	Reference     time.Time
	UnreadEntries int64
	FolderMinimum int64
	FoundLimit    int64
	Nameable      func(folder string) bool
	Observe       func() FiguresObserver
	ObserveOnly   bool
	Sample        func() FolderSample
}

// FiguresObserver is given every object of one range of a build, on that
// range's goroutine and in key order: its key, which is borrowed until
// Object returns, and its length or unknownLength. An error fails the
// build.
type FiguresObserver interface {
	Object(key []byte, size int64) error
}

// FolderSample is a sample of objects that a build keeps for each folder
// open where it reads and adds up as it decides which folder owns them:
// Merge takes in another sample of the same build, whatever the order. Add
// is given the key, which is borrowed until it returns, and the length or
// unknownLength. An error fails the build. Kept is called once when the
// build keeps the sample as a path's (PathFigures.Sample), on the range's
// goroutine or after the ranges are read: until BuildFigures returns, the
// build adds nothing to it and merges nothing into it.
type FolderSample interface {
	Add(key []byte, size int64) error
	Merge(other FolderSample) error
	Kept()
}

// Figures is what BuildFigures counted: every object read, and the figures
// of the root, of each registered path and of each folder it kept, by
// path. Folders holds every folder of at least FiguresRequest.FolderMinimum
// objects, registered or not, with its objects: those whose keys begin
// with it. It is nil without a minimum. Unnamed and Unkept count the
// folders of at least the minimum, outside the registered paths, that the
// build found but kept neither in Paths nor in Folders: those whose names
// FiguresRequest.Nameable refused, and those past FiguresRequest.FoundLimit.
type Figures struct {
	Objects int64
	Paths   map[string]PathFigures
	Folders map[string]int64
	Unnamed int64
	Unkept  int64
}

// PathFigures are one path's own figures, the profile of its whole
// subtree, the object at its key, and the sample of its own objects, nil
// without FiguresRequest.Sample.
type PathFigures struct {
	Own     OwnFigures
	Profile Profile
	Self    *SelfObject
	Sample  FolderSample

	// newest, atNewest, dated and undated are the own objects' times,
	// which fold with another path's own objects (Figures.Fold).
	newest, atNewest, dated, undated int64
}

// SelfObject is the object at exactly a registered path's key: its length,
// nil when the listing records none, and its modification time, nil for
// none.
type SelfObject struct {
	Size     *int64
	Modified *time.Time
}

// OwnFigures are the objects a path is the nearest path of the figures
// of, by the rule of a usage report's Registered: its exact key, then each
// prefix ending in "/", then the root. No object is any two paths' own,
// so own figures add up without counting an object twice. Newest is nil
// when the path owns no object or one without a modification time, and
// NewestFiles counts the own objects modified at Newest, 0 when it is nil:
// with it, taking some of the objects away tells whether Newest stays
// (SubtractOwn). Classes splits them by storage class, most bytes first,
// each with the minimum its billable bytes were counted with.
type OwnFigures struct {
	Measure
	Newest      *time.Time
	NewestFiles int64
	Classes     []OwnClass
}

// OwnClass is one storage class of a path's own objects, with the minimum
// size per object, from FiguresRequest.ClassMinimums, that Billable and
// AtMinimum were counted with.
type OwnClass struct {
	ClassGroup
	Minimum int64
}

// BuildFigures counts every object of a Bucket listing, in one pass over
// request.Workers ranges of consecutive keys read at once, each in key
// order. A range keeps the folders open at its key on a stack, each with
// the counts of every object under it and of the objects it would own;
// when the keys leave a folder its counts are known, and it is kept as a
// path when it is registered or holds at least FolderMinimum objects, its
// profile then made, or else its own objects join the folder above it.
// The folders open where a range begins or ends may hold keys of another
// range: their counts are added up across ranges in key order, and the
// same rule applied to them once whole. The figures do not depend on the
// ranges, and every figure given beside a name is whole. A folder that
// cannot be kept is counted light, its objects logged until it closes,
// and counted in full only in the nearest folder that may be kept
// (figures_light.go). Memory grows with the depth of the folders, the
// ranges and the paths kept, and a log of at most lightObjects objects a
// range, not with objects or folders: with a FoundLimit, the paths kept
// are at most the registered ones, the root and FoundLimit more, whatever
// the listing. A
// Filesystem's entry fails the build: its hard links can move a file's
// owner between branches, which this count does not follow. So does a key
// with a NUL, as in a usage report, keys out of order within a range or
// across ranges, and sizes that add up past the largest figure
// (ErrSizeOverflow). It returns no partial result: a read failure or a
// canceled context fails it.
func BuildFigures(ctx context.Context, listing OrderedListing, request FiguresRequest) (Figures, error) {
	if ctx == nil || listing == nil {
		return Figures{}, fmt.Errorf("%w: missing context or listing", ErrInvalidRequest)
	}
	build := newFiguresBuild(request)
	ranges, err := listing.Ranges(ctx, max(request.Workers, 1))
	if err != nil {
		return Figures{}, err
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	workers := make([]*rangeWorker, len(ranges))
	errs := make([]error, len(ranges))
	var group sync.WaitGroup
	for index, read := range ranges {
		worker := build.newWorker()
		workers[index] = worker
		group.Go(func() {
			errs[index] = worker.read(ctx, read)
			if errs[index] != nil {
				cancel(errs[index])
			}
		})
	}
	group.Wait()
	if err := context.Cause(ctx); err != nil {
		// The first failure, not the cancellation it caused.
		return Figures{}, err
	}
	if err := errors.Join(errs...); err != nil {
		return Figures{}, err
	}
	// A range checks the order of its own keys; across ranges each
	// begins after the last key of the range before it that holds any.
	// The empty key is a key: whether a range came before is told by
	// before, not by its last key.
	var last []byte
	before := false
	for _, worker := range workers {
		if worker.objects == 0 {
			continue
		}
		if before && bytes.Compare(last, worker.first) >= 0 {
			return Figures{}, errKeyOrder
		}
		last, before = worker.last, true
	}
	if request.ObserveOnly {
		return Figures{}, nil
	}
	return build.combine(workers)
}

// figuresBuild is what every range of one build reads and never writes,
// but for found, the folders outside the registered paths that its ranges
// have kept for FolderMinimum so far, which bounds them (FoundLimit).
type figuresBuild struct {
	request    FiguresRequest
	registered map[string]bool
	exact      map[string]bool
	reference  int64
	coverage   string
	found      atomic.Int64
}

func newFiguresBuild(request FiguresRequest) *figuresBuild {
	build := &figuresBuild{
		request:    request,
		registered: map[string]bool{"": true},
		exact:      map[string]bool{},
		reference:  request.Reference.UnixMicro(),
		coverage:   "full",
	}
	if request.Truncated {
		build.coverage = "truncated"
	}
	for _, path := range request.Paths {
		if path == "" || strings.HasSuffix(path, "/") {
			build.registered[path] = true
		} else {
			build.exact[path] = true
		}
	}
	return build
}

// kept reports whether a folder of total objects is a path of the
// figures: a registered one, or one of at least FolderMinimum objects
// that Nameable takes, while no more than FoundLimit are kept. It counts
// a folder found and not kept in decided.
func (build *figuresBuild) kept(path string, total int64, decided *owners) bool {
	registered := build.registered[path]
	minimum := build.request.FolderMinimum
	switch {
	case minimum <= 0 || total < minimum:
		return registered
	case registered:
	case build.request.Nameable != nil && !build.request.Nameable(path):
		decided.unnamed++
		return false
	case build.request.FoundLimit > 0 && build.found.Add(1) > build.request.FoundLimit:
		decided.unkept++
		return false
	}
	decided.found[path] = total
	return true
}

// owners is where a range, or the combining of ranges, puts the paths it
// decided: their figures, the folders of at least FolderMinimum objects
// it kept, and how many it found and did not keep (Figures.Unnamed,
// Figures.Unkept).
type owners struct {
	paths           map[string]PathFigures
	found           map[string]int64
	unnamed, unkept int64
}

// folderState is one folder open on a range's stack: every object under
// it (subtree), the objects it would own, not under a folder kept below
// it, with their sample, and whether it was open at the range's first key,
// when it may hold keys of earlier ranges. A light folder counts none of
// these: its objects wait in its range's log from logged and children on
// (figures_light.go), and it counts only what its parent lists of it
// (light).
type folderState struct {
	path    string
	left    bool
	subtree ownCounts
	own     ownTally
	sample  FolderSample

	light            childCounts
	logged, children int
	stale            bool
}

// ownTally counts the objects a path owns: their measure, their newest
// time of the dated ones and how many have it, how many are dated and
// undated, and their split by storage class.
type ownTally struct {
	Measure
	newest, atNewest, dated, undated int64
	classes                          classSplit
}

func (own *ownTally) add(object figureObject) {
	own.Measure.add(object.size)
	if object.dated {
		own.newest, own.atNewest = newerCount(own.newest, own.atNewest, own.dated, object.modified, 1)
		own.dated++
	} else {
		own.undated++
	}
	own.classes.add(object.class, object.size)
}

// merge adds other, whose class indexes remap maps (nil for the same).
func (own *ownTally) merge(other ownTally, remap []int) {
	own.Measure.merge(other.Measure)
	if other.dated > 0 {
		own.newest, own.atNewest = newerCount(own.newest, own.atNewest, own.dated, other.newest, other.atNewest)
	}
	own.dated += other.dated
	own.undated += other.undated
	own.classes.merge(other.classes, remap)
}

// newerCount is the newer of the newest time of dated objects, at of them
// having it, and modified, which count objects have, with how many have
// the newer one.
func newerCount(newest, at, dated, modified, count int64) (int64, int64) {
	switch {
	case dated == 0 || modified > newest:
		return modified, count
	case modified == newest:
		return newest, at + count
	}
	return newest, at
}

// newestFiles is NewestFiles of own figures whose Newest is newest.
func newestFiles(newest *time.Time, at int64) int64 {
	if newest == nil {
		return 0
	}
	return at
}

// mergeSample adds other into into, either of them possibly nil.
func mergeSample(into *FolderSample, other FolderSample) error {
	switch {
	case other == nil:
		return nil
	case *into == nil:
		*into = other
		return nil
	}
	return (*into).Merge(other)
}

// close decides folder, whose keys are all read, below parent, the folder
// right above it: it adds what folder holds to parent's counts, and to
// parent's child folders, keeps it when it is a path of the figures, and
// otherwise gives its own objects and their sample to parent.
func (build *figuresBuild) close(folder, parent *folderState, classes *classIndex, decided *owners) error {
	total := folder.subtree.total.Objects
	parent.subtree.merge(&folder.subtree, nil, false)
	if total > 0 {
		counts := folder.subtree
		parent.subtree.children.addWhole(folder.path[len(parent.path):], childCounts{
			Measure: counts.total, markers: counts.markers, newest: counts.newest, dated: counts.dated, undated: counts.undated,
			classes: counts.classes.sparse(), exact: counts.exactKey,
		}, nil)
	}
	if build.kept(folder.path, total, decided) {
		decided.paths[folder.path] = build.finalize(folder, classes)
		return nil
	}
	parent.own.merge(folder.own, nil)
	return mergeSample(&parent.sample, folder.sample)
}

// finalize is the figures of a path kept: its own objects, its profile,
// the object at its key and its sample.
func (build *figuresBuild) finalize(folder *folderState, classes *classIndex) PathFigures {
	own := folder.own
	if folder.sample != nil {
		folder.sample.Kept()
	}
	newest := figureNewest(own.newest, own.dated, own.undated)
	figures := PathFigures{
		Own:     OwnFigures{Measure: own.Measure, Newest: newest, NewestFiles: newestFiles(newest, own.atNewest)},
		Profile: folder.subtree.profile(classes, build.coverage, build.request),
		Sample:  folder.sample,
		newest:  own.newest, atNewest: own.atNewest, dated: own.dated, undated: own.undated,
	}
	for _, class := range classes.groups(own.classes) {
		figures.Own.Classes = append(figures.Own.Classes, OwnClass{ClassGroup: class, Minimum: classes.minimums[classes.byName[class.Label]]})
	}
	if counts := folder.subtree; counts.exactKey {
		figures.Self = &SelfObject{}
		if counts.self.size != unknownLength {
			figures.Self.Size = &counts.self.size
		}
		if counts.self.dated {
			figures.Self.Modified = new(time.UnixMicro(counts.self.modified).UTC())
		}
	}
	return figures
}

// rangeWorker reads one range: its stack of open folders, the paths it
// decided, the folders it could not decide alone (pieces), in the order it
// left them, and its counts, by its own numbering of storage classes.
type rangeWorker struct {
	*figuresBuild
	classes  classIndex
	stack    []*folderState
	spare    []*folderState
	decided  owners
	pieces   []*folderState
	observer FiguresObserver
	objects  int64

	// The folders at the stack's first heavy are counted in full; those
	// above are light, their objects in the log (figures_light.go).
	heavy int
	log   objectLog

	// bytes and billable are the range's sums of known lengths and
	// billable bytes, checked against overflow: every other sum is part of
	// them.
	bytes    int64
	billable int64

	// first is the range's first key, and last the key before, which the
	// next must follow.
	first, last []byte

	// day and month cache the calendar month of the last day met.
	day   int64
	month int32
	dated bool

	scratch []byte
}

func (build *figuresBuild) newWorker() *rangeWorker {
	worker := &rangeWorker{
		figuresBuild: build,
		classes:      newClassIndex(build.request.ClassMinimums),
		decided:      owners{paths: map[string]PathFigures{}, found: map[string]int64{}},
	}
	if build.request.Observe != nil {
		worker.observer = build.request.Observe()
	}
	return worker
}

// read counts a range, then leaves every folder still open as a piece.
func (worker *rangeWorker) read(ctx context.Context, read OrderedRange) error {
	if err := read.Scan(ctx, worker.batch); err != nil {
		return err
	}
	for worker.heavy < len(worker.stack) {
		if err := worker.promote(); err != nil {
			return err
		}
	}
	worker.pieces = append(worker.pieces, worker.stack...)
	worker.stack = nil
	return nil
}

// batch counts a batch, each object in the folder of its key.
func (worker *rangeWorker) batch(batch Batch) error {
	for i := range batch.Len() {
		if _, entry := batch.Kind(i); entry {
			return fmt.Errorf("%w: a Filesystem entry in a Bucket listing", ErrInvalidObject)
		}
		key := batch.Key(i)
		if bytes.IndexByte(key, 0) >= 0 {
			return fmt.Errorf("%w: a key holds a NUL", ErrInvalidObject)
		}
		if worker.objects == 0 {
			worker.first = bytes.Clone(key)
		} else if bytes.Compare(worker.last, key) >= 0 {
			return errKeyOrder
		}
		worker.last = append(worker.last[:0], key...)
		worker.objects++
		size := batch.Size(i)
		if worker.observer != nil {
			if err := worker.observer.Object(key, size); err != nil {
				return err
			}
		}
		if worker.request.ObserveOnly {
			continue
		}

		name, _ := batch.StorageClass(i)
		object := figureObject{size: size, class: worker.classes.of(name)}
		if len(worker.classes.names) > trackedClasses {
			return ErrStorageClasses
		}
		object.age, object.marker = ageUnknown, FolderMarker(key, object.size)
		if modified, ok := batch.LastModified(i); ok {
			object.modified, object.dated, object.month = modified, true, worker.monthOf(modified)
			object.age = ageFuture
			if modified <= worker.reference {
				object.age = ageBand(ageDays(modified, worker.reference))
			}
		}
		if object.size != unknownLength {
			if err := addChecked(&worker.bytes, object.size); err != nil {
				return err
			}
			if err := addChecked(&worker.billable, max(object.size, object.class.minimum)); err != nil {
				return err
			}
		}
		if err := worker.object(key, object); err != nil {
			return err
		}
	}
	return nil
}

// object counts one object in the folder of its key, the top of the stack
// once the stack is moved there: in that folder's counts, among its direct
// objects, and among its own objects or those of the registered path of
// the object's exact key.
func (worker *rangeWorker) object(key []byte, object figureObject) error {
	slash := bytes.LastIndexByte(key, '/') + 1
	if err := worker.move(key[:slash]); err != nil {
		return err
	}
	folder := worker.stack[len(worker.stack)-1]
	worker.scratch = appendLower(worker.scratch[:0], fileType(key[slash:]))
	self := len(key) == len(folder.path)
	owned := len(worker.exact) > 0 && worker.exact[string(key)]
	if owned {
		// The registered path of the object's key owns it alone.
		exact := &folderState{path: string(key)}
		exact.subtree.add(worker.scratch, object)
		exact.subtree.direct.add(object.size)
		exact.subtree.directClasses.add(object.class, object.size)
		exact.subtree.exactKey, exact.subtree.self = true, object
		exact.own.add(object)
		if err := worker.sampleAdd(&exact.sample, key, object.size); err != nil {
			return err
		}
		worker.decided.paths[exact.path] = worker.finalize(exact, &worker.classes)
	}
	if worker.heavy < len(worker.stack) {
		return worker.logObject(key, object, self, owned)
	}

	counts := &folder.subtree
	counts.add(worker.scratch, object)
	counts.direct.add(object.size)
	counts.directClasses.add(object.class, object.size)
	if self {
		counts.exactKey, counts.self = true, object
	}
	if owned {
		return nil
	}
	folder.own.add(object)
	return worker.sampleAdd(&folder.sample, key, object.size)
}

func (worker *rangeWorker) sampleAdd(sample *FolderSample, key []byte, size int64) error {
	if worker.request.Sample == nil {
		return nil
	}
	if *sample == nil {
		*sample = worker.request.Sample()
	}
	return (*sample).Add(key, size)
}

// move makes dir, a folder ending in "/" or the root, the top of the stack:
// it closes the folders that do not hold it and opens those that it is in.
// The folders opened at the range's first key may hold keys of earlier
// ranges.
func (worker *rangeWorker) move(dir []byte) error {
	left := len(worker.stack) == 0
	if left {
		if err := worker.push("", true); err != nil {
			return err
		}
	}
	for {
		top := worker.stack[len(worker.stack)-1]
		if len(dir) == len(top.path) && string(dir) == top.path {
			return nil
		}
		if bytes.HasPrefix(dir, []byte(top.path)) {
			break
		}
		if err := worker.closeTop(); err != nil {
			return err
		}
	}
	for at := len(worker.stack[len(worker.stack)-1].path); at < len(dir); {
		at += bytes.IndexByte(dir[at:], '/') + 1
		if err := worker.push(string(dir[:at]), left); err != nil {
			return err
		}
	}
	return nil
}

// push opens a folder: in full when it is open at the range's first key
// or registered, and the folders below it then too; light otherwise.
func (worker *rangeWorker) push(path string, left bool) error {
	var folder *folderState
	if last := len(worker.spare) - 1; last >= 0 {
		folder, worker.spare = worker.spare[last], worker.spare[:last]
		folder.reset()
	} else {
		folder = &folderState{}
	}
	folder.path, folder.left = path, left
	heavy := left || worker.registered[path]
	if heavy {
		for worker.heavy < len(worker.stack) {
			if err := worker.promote(); err != nil {
				return err
			}
		}
	}
	folder.logged, folder.children = len(worker.log.objects), len(worker.log.children)
	worker.stack = append(worker.stack, folder)
	if heavy {
		folder.heavy()
		worker.heavy = len(worker.stack)
	}
	return nil
}

// closeTop closes the top folder of the stack: one open at the range's
// first key is left as a piece, the others decided (figuresBuild.close).
func (worker *rangeWorker) closeTop() error {
	last := len(worker.stack) - 1
	folder, parent := worker.stack[last], worker.stack[last-1]
	worker.stack = worker.stack[:last]
	if last >= worker.heavy {
		worker.spare = append(worker.spare, folder)
		return worker.closeLight(folder, parent)
	}
	worker.heavy = last
	if folder.left {
		worker.pieces = append(worker.pieces, folder)
		return nil
	}
	if err := worker.close(folder, parent, &worker.classes, &worker.decided); err != nil {
		return err
	}
	worker.spare = append(worker.spare, folder)
	return nil
}

// reset empties a folder for another, keeping the room of its counts,
// which it empties only when the folder is counted in full (heavy): a
// light folder counts none of them.
func (folder *folderState) reset() {
	*folder = folderState{subtree: folder.subtree, own: folder.own, light: childCounts{classes: folder.light.classes[:0]}, stale: true}
}

// heavy empties a folder's counts, unless they are new, for the folder
// to be counted in full.
func (folder *folderState) heavy() {
	if folder.stale {
		folder.subtree.reset()
		folder.own = ownTally{classes: folder.own.classes[:0]}
		folder.stale = false
	}
}

// monthOf returns the calendar month in UTC of a time in Unix microseconds,
// as a year times 12 plus the month's index from 0.
func (worker *rangeWorker) monthOf(micros int64) int32 {
	day := micros / microsecondsPerDay
	if micros%microsecondsPerDay < 0 {
		day--
	}
	if !worker.dated || day != worker.day {
		at := time.UnixMicro(micros).UTC()
		worker.day, worker.month, worker.dated = day, int32(at.Year()*12+int(at.Month())-1), true
	}
	return worker.month
}

// combine adds up the ranges in key order: their figures, and their pieces
// of each folder that a range could not decide alone, which it then
// decides, the deepest first, as a range would have, with the root last.
// Every registered path no range met has empty figures.
func (build *figuresBuild) combine(workers []*rangeWorker) (Figures, error) {
	classes := newClassIndex(build.request.ClassMinimums)
	decided := owners{paths: map[string]PathFigures{}, found: map[string]int64{}}
	whole := map[string]*folderState{}
	var objects, bytes, billable int64
	for _, worker := range workers {
		objects += worker.objects
		if err := addChecked(&bytes, worker.bytes); err != nil {
			return Figures{}, err
		}
		if err := addChecked(&billable, worker.billable); err != nil {
			return Figures{}, err
		}
		remap := classes.remap(&worker.classes)
		if len(classes.names) > trackedClasses {
			return Figures{}, ErrStorageClasses
		}
		maps.Copy(decided.paths, worker.decided.paths)
		maps.Copy(decided.found, worker.decided.found)
		decided.unnamed += worker.decided.unnamed
		decided.unkept += worker.decided.unkept
		for _, piece := range worker.pieces {
			folder := whole[piece.path]
			if folder == nil {
				folder = &folderState{path: piece.path}
				whole[piece.path] = folder
			}
			folder.subtree.merge(&piece.subtree, remap, true)
			folder.own.merge(piece.own, remap)
			if err := mergeSample(&folder.sample, piece.sample); err != nil {
				return Figures{}, err
			}
		}
	}

	if whole[""] == nil {
		whole[""] = &folderState{}
	}
	paths := slices.Collect(maps.Keys(whole))
	// A folder is longer than every folder above it.
	slices.SortFunc(paths, func(left, right string) int {
		return cmp.Or(cmp.Compare(len(right), len(left)), strings.Compare(left, right))
	})
	for _, path := range paths {
		if path == "" {
			decided.paths[""] = build.finalize(whole[""], &classes)
			continue
		}
		parent := whole[path[:strings.LastIndexByte(path[:len(path)-1], '/')+1]]
		if parent == nil {
			return Figures{}, fmt.Errorf("usage: a range left %q without the folder above it", path)
		}
		if err := build.close(whole[path], parent, &classes, &decided); err != nil {
			return Figures{}, err
		}
	}

	for path := range build.registered {
		if _, ok := decided.paths[path]; !ok {
			decided.paths[path] = build.finalize(&folderState{path: path}, &classes)
		}
	}
	for path := range build.exact {
		if _, ok := decided.paths[path]; !ok {
			decided.paths[path] = build.finalize(&folderState{path: path}, &classes)
		}
	}
	figures := Figures{Objects: objects, Paths: decided.paths, Unnamed: decided.unnamed, Unkept: decided.unkept}
	if build.request.FolderMinimum > 0 {
		figures.Folders = decided.found
	}
	return figures, nil
}

// Fold takes the paths remove out of the figures: each one's own objects,
// and their sample, join those of the nearest path above it that stays,
// the root at the last. The profiles of the paths that stay, of their
// whole subtrees, do not change. The root is not removed.
func (figures *Figures) Fold(remove []string) error {
	removed := map[string]bool{}
	for _, path := range remove {
		if path != "" {
			removed[path] = true
		}
	}
	for path := range removed {
		folded, ok := figures.Paths[path]
		if !ok {
			continue
		}
		above := ""
		for end := strings.LastIndexByte(strings.TrimSuffix(path, "/"), '/') + 1; end > 0; end = strings.LastIndexByte(path[:end-1], '/') + 1 {
			if _, ok := figures.Paths[path[:end]]; ok && !removed[path[:end]] {
				above = path[:end]
				break
			}
		}
		into := figures.Paths[above]
		into.foldOwn(folded)
		if err := mergeSample(&into.Sample, folded.Sample); err != nil {
			return err
		}
		figures.Paths[above] = into
	}
	for path := range removed {
		delete(figures.Paths, path)
	}
	return nil
}

// foldOwn adds the own objects of other to those of figures.
func (figures *PathFigures) foldOwn(other PathFigures) {
	own := &figures.Own
	own.Measure.merge(other.Own.Measure)
	if other.dated > 0 {
		figures.newest, figures.atNewest = newerCount(figures.newest, figures.atNewest, figures.dated, other.newest, other.atNewest)
	}
	figures.dated += other.dated
	figures.undated += other.undated
	own.Newest = figureNewest(figures.newest, figures.dated, figures.undated)
	own.NewestFiles = newestFiles(own.Newest, figures.atNewest)
	for _, class := range other.Own.Classes {
		index := slices.IndexFunc(own.Classes, func(held OwnClass) bool { return held.Label == class.Label })
		if index < 0 {
			own.Classes = append(own.Classes, class)
			continue
		}
		held := &own.Classes[index]
		held.Measure.merge(class.Measure)
		held.Billable += class.Billable
		held.AtMinimum += class.AtMinimum
	}
	slices.SortFunc(own.Classes, func(left, right OwnClass) int { return compareGroups(left.Group, right.Group, RankByBytes) })
}

// addChecked adds a known size to sum, or refuses it with ErrSizeOverflow.
func addChecked(sum *int64, size int64) error {
	if size > 0 && *sum > math.MaxInt64-size {
		return ErrSizeOverflow
	}
	*sum += max(size, 0)
	return nil
}

// figureObject is one object as the lanes count it: its length, or
// unknownLength; its storage class; whether it is a folder marker; its age
// band; and, when dated, its modification time in Unix microseconds and
// calendar month (figuresLane.monthOf).
type figureObject struct {
	size     int64
	class    classSlot
	modified int64
	month    int32
	age      int
	dated    bool
	marker   bool
}

// ownCounts is what a profile counts, for the objects of one registered
// path or, once folded, of its whole subtree. newest is the newest
// modification time of the dated objects, and undated counts the others.
// exactKey says the path owns the object at its own key, self.
type ownCounts struct {
	total         Measure
	direct        Measure
	directClasses classSplit
	exactKey      bool
	self          figureObject
	markers       int64
	newest        int64
	dated         int64
	undated       int64
	sizes         [len(sizeLabels)]Measure
	ages          [len(ageLabels)]Measure
	classes       classSplit

	types extensionTally

	months      map[int32]*Measure
	lastMonth   int32
	lastMonthAt *Measure

	children childTally
}

// childCounts is one child folder's objects, with how many are folder
// markers, the newest time of the dated ones and how many are undated,
// their split by storage class, and whether one has the folder's own key.
type childCounts struct {
	Measure
	markers int64
	newest  int64
	dated   int64
	undated int64
	classes childClasses
	exact   bool
}

// add counts one object, whose lowercased extension is extension, but for
// its place, which the lane counts (figuresLane.add).
func (counts *ownCounts) add(extension []byte, object figureObject) {
	size := object.size
	counts.total.add(size)
	counts.ages[object.age].add(size)
	if object.marker {
		counts.markers++
	}
	if object.dated {
		counts.newest = newer(counts.newest, counts.dated, object.modified)
		counts.dated++
	} else {
		counts.undated++
	}
	if size != unknownLength {
		counts.sizes[sizeBand(size)].add(size)
	}
	counts.classes.add(object.class, size)

	counts.types.add(extension, size)

	if object.age < ageUnknown {
		if counts.lastMonthAt == nil || counts.lastMonth != object.month {
			if counts.months == nil {
				counts.months = map[int32]*Measure{}
			}
			if counts.months[object.month] == nil {
				counts.months[object.month] = &Measure{}
			}
			counts.lastMonth, counts.lastMonthAt = object.month, counts.months[object.month]
		}
		counts.lastMonthAt.add(size)
	}
}

// merge adds other, whose class indexes remap maps (nil for the same
// indexes).
func (child *childCounts) merge(other childCounts, remap []int) {
	child.Measure.merge(other.Measure)
	child.markers += other.markers
	if other.dated > 0 {
		child.newest = newer(child.newest, child.dated, other.newest)
	}
	child.dated += other.dated
	child.undated += other.undated
	child.classes.merge(other.classes, remap)
	child.exact = child.exact || other.exact
}

// merge adds other's counts, with its class indexes mapped by remap (nil
// for the same indexes). Without place, the direct objects and child
// folders of other are left out: they are another path's.
func (counts *ownCounts) merge(other *ownCounts, remap []int, place bool) {
	counts.total.merge(other.total)
	counts.markers += other.markers
	if other.dated > 0 {
		counts.newest = newer(counts.newest, counts.dated, other.newest)
	}
	counts.dated += other.dated
	counts.undated += other.undated
	for band := range counts.sizes {
		counts.sizes[band].merge(other.sizes[band])
	}
	for band := range counts.ages {
		counts.ages[band].merge(other.ages[band])
	}
	counts.classes.merge(other.classes, remap)

	counts.types.merge(&other.types)

	for month, measure := range other.months {
		if counts.months == nil {
			counts.months = map[int32]*Measure{}
		}
		if counts.months[month] == nil {
			counts.months[month] = &Measure{}
		}
		counts.months[month].merge(*measure)
	}
	counts.lastMonthAt = nil

	if !place {
		return
	}
	counts.direct.merge(other.direct)
	counts.directClasses.merge(other.directClasses, remap)
	if other.exactKey {
		counts.exactKey, counts.self = true, other.self
	}
	counts.children.merge(&other.children, remap)
}

// reset empties the counts for another folder, keeping the room of their
// splits, lists and maps.
func (counts *ownCounts) reset() {
	*counts = ownCounts{
		directClasses: counts.directClasses[:0],
		classes:       counts.classes[:0],
		types:         counts.types,
		months:        counts.months,
		children:      counts.children,
	}
	counts.types.reset()
	clear(counts.months)
	counts.children.reset()
}

// newer is the newer of the newest time of dated objects and modified.
func newer(newest, dated, modified int64) int64 {
	if dated == 0 {
		return modified
	}
	return max(newest, modified)
}

// figureNewest is a newest time as figures report it: nil with no dated
// object or with an undated one.
func figureNewest(newest, dated, undated int64) *time.Time {
	if dated == 0 || undated > 0 {
		return nil
	}
	return new(time.UnixMicro(newest).UTC())
}

func (counts *ownCounts) profile(classes *classIndex, coverage string, request FiguresRequest) Profile {
	children, sole := counts.children.profile(classes)
	direct := counts.direct
	direct.merge(sole.Measure)
	directClasses := slices.Clone(counts.directClasses)
	directClasses.addChild(sole.classes, nil)

	profile := Profile{
		Reference: request.Reference.UTC(),
		Total: ProfileMeasure{
			ProfileCount:   profileCount(counts.total),
			LastModifiedAt: figureNewest(counts.newest, counts.dated, counts.undated),
		},
		FolderMarkers: counts.markers,
		Direct:        ProfileDirect{ProfileCount: profileCount(direct), Classes: profileClasses(classes, directClasses)},
		Sizes:         make([]ProfileGroup, len(sizeLabels)),
		Ages:          make([]ProfileGroup, len(ageLabels)),
		Months:        make([]ProfileGroup, 0, len(counts.months)),
		Classes:       profileClasses(classes, counts.classes),
		Children:      children,
		Coverage: ProfileCoverage{
			State:         coverage,
			UnsizedFiles:  counts.total.Unsized,
			UndatedFiles:  counts.undated,
			UnreadEntries: request.UnreadEntries,
		},
	}
	for band, label := range sizeLabels {
		profile.Sizes[band] = profileGroup(label, counts.sizes[band])
	}
	for band, label := range ageLabels {
		profile.Ages[band] = profileGroup(label, counts.ages[band])
	}

	types := make([]Group, 0, len(counts.types.kept))
	for extension, count := range counts.types.kept {
		types = append(types, Group{Label: extension, Measure: count.measure()})
	}
	slices.SortFunc(types, func(left, right Group) int { return compareGroups(left, right, RankByBytes) })
	profile.Extensions = ProfileRollup{Top: []ProfileGroup{}, Distinct: len(types), Capped: counts.types.capped}
	other := counts.types.rest.measure()
	for index, group := range types {
		if index < profileTop {
			profile.Extensions.Top = append(profile.Extensions.Top, profileGroup(group.Label, group.Measure))
			continue
		}
		other.merge(group.Measure)
	}
	profile.Extensions.Other = profileCount(other)

	months := make([]int32, 0, len(counts.months))
	for month := range counts.months {
		months = append(months, month)
	}
	slices.Sort(months)
	for _, month := range months {
		label := fmt.Sprintf("%04d-%02d", month/12, month%12+1)
		profile.Months = append(profile.Months, profileGroup(label, *counts.months[month]))
	}

	return profile
}

// profileClasses lists a split by storage class as a profile does: most
// bytes first, each class with the minimum its billable bytes were counted
// with.
func profileClasses(classes *classIndex, split classSplit) []ProfileClass {
	rows := []ProfileClass{}
	for _, class := range classes.groups(split) {
		rows = append(rows, ProfileClass{
			StorageClass:   class.Label,
			Files:          class.Objects,
			Bytes:          class.Bytes,
			UnsizedFiles:   class.Unsized,
			BillableBytes:  class.Billable,
			FilesAtMinimum: class.AtMinimum,
			MinimumBytes:   classes.minimums[classes.byName[class.Label]],
		})
	}
	return rows
}

func profileCount(measure Measure) ProfileCount {
	return ProfileCount{Files: measure.Objects, Bytes: measure.Bytes, UnsizedFiles: measure.Unsized}
}

func profileGroup(label string, measure Measure) ProfileGroup {
	return ProfileGroup{Label: label, Files: measure.Objects, Bytes: measure.Bytes, UnsizedFiles: measure.Unsized}
}
