// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// ScanFileLimit is the most files at or under a path of a Bucket that a
// summary reads one by one from the inventory in use: above it, its
// patterns are answered from stored totals or refused; and a
// registration reads the keys of the path registered above it in its
// stead no further than this (Service.registrationFigures).
const ScanFileLimit int64 = DefaultScanFileLimit

// DefaultScanFileLimit is ScanFileLimit as a server has it.
const DefaultScanFileLimit = 1_000_000

// DefaultRegisterMinObjects is FiguresOptions.RegisterMinObjects of a build
// that names none: the server's ScanFileLimit, so that every folder too
// large for a summary to read on request gets stored totals.
const DefaultRegisterMinObjects = DefaultScanFileLimit

// StoredFigures is what the record holds to answer a usage report of one
// path of a Bucket from its stored totals, read in one snapshot.
// Complete says the storage's figures were counted for its inventory in
// use at its manifest and for the paths registered now. Registered says
// the path is the root or a registered path. Profiles are the profiles of
// the path and of the registered paths above it counted from the
// inventory in use at its manifest, by path, whatever paths were
// registered then, of the version this server reads. Own are, when
// Complete, the own totals of every registered path at or under the path
// that has them. InventoryFiles is the inventory in use's count of files,
// nil when unknown. A Filesystem, or a storage with no inventory in use,
// has none of these but InventoryFiles.
//
// InventoryID and ManifestSHA256 are the inventory in use and the manifest
// of its handle in that snapshot, and Registrations the registered paths a
// usage report reads in it: every one, or those at or under the path.
type StoredFigures struct {
	InventoryID    *extid.Payload
	ManifestSHA256 string
	Registrations  []Registration
	Complete       bool
	Registered     bool
	Profiles       map[string]usage.Profile
	Own            map[string]usage.OwnFigures
	InventoryFiles *int64
}

// LevelFigures is what the record holds, in one snapshot, to size the
// child prefixes of one page of a level of a Bucket from it instead of from
// the inventory. Registrations are those of the children asked for that are
// registered. Profile is the level's own stored profile when the storage's
// figures are counted for its inventory in use at Version and for the paths
// registered now (StoredFigures.Complete) and the level is the root or a
// registered path that has one; nil otherwise.
type LevelFigures struct {
	Registrations []PathRecord
	Profile       *usage.Profile
	Version       InventoryVersion
}

// FiguresSource is what a build of a storage's stored totals counts from,
// read from the record in one snapshot: the inventory in use, by its handle
// and the binding its listing is read through, with its coverage and the
// prefix it lists, nil for the whole storage; the Bucket, whose settings
// give the class minimums; every registered path, the root included, in
// byte order, and those of them that are automatic registrations, by
// their method (PathRecord.RegistrationMethod); and the registration
// generation those paths are at; and the objects the inventory records,
// nil where it records none.
//
// Complete says the storage's figures are counted for that inventory at
// its handle's manifest and for those paths (StoredFigures.Complete), and
// Uncounted names the registered paths that have no own totals then:
// those whose registration could not count them.
type FiguresSource struct {
	Handle      InventoryHandleRecord
	Binding     RefreshBinding
	Bucket      *BucketRecord
	Coverage    InventoryCoverage
	ScopePrefix *string
	Paths       []string
	Automatic   map[string]RegistrationMethod
	Generation  int64
	Objects     *int64
	Complete    bool
	Uncounted   map[string]bool
}

// FiguresPublication is a build's figures as one write publishes them, for
// the inventory, manifest and registration generation they were counted
// for (FiguresRepository.PublishFigures), with Read, the observation of every
// registered path they give, as putting the inventory in use reads them.
// Unregister are the automatic registrations the build removes, Register
// the folders it registers automatically, at RegisteredAt, and Remethod
// the automatic registrations it keeps by another rule than they were
// made by, each with its method; the figures are of the paths they leave.
// Planned is the method of each automatic registration the build planned
// against: a removal or a move applies only while the row still has it.
type FiguresPublication struct {
	StorageID      extid.StorageID
	InventoryID    extid.Payload
	ManifestSHA256 string
	Generation     int64
	Coverage       InventoryCoverage
	Figures        usage.Figures
	Read           PathRead
	Register       map[string]RegistrationMethod
	Unregister     []string
	Remethod       map[string]RegistrationMethod
	Planned        map[string]RegistrationMethod
	RegisteredAt   time.Time

	// Patterns is each path's stored summary of its patterns
	// (EncodeStoredPatterns), written beside its profile; a path
	// without one has none. Rules are the rules a later build counts
	// against, by path, in RulesFormat (pathshape.Rules), which replace
	// every rule set the storage has.
	Patterns    map[string][]byte
	Rules       map[string][]byte
	RulesFormat int
}

// StoredPatterns is what the record holds, in one snapshot, for an answer
// of getPathPatterns from the stored patterns of path: the inventory in use
// and the manifest of its handle, whether the storage's figures are
// complete (StoredFigures.Complete), and the summary stored beside the
// path's profile counted from that inventory at that manifest, nil for
// none.
type StoredPatterns struct {
	InventoryID    *extid.Payload
	ManifestSHA256 string
	Complete       bool
	Summary        []byte
}

// PatternRules is one path's stored rules, in Format.
type PatternRules struct {
	Format int
	Rules  []byte
}

// FiguresChange is why a publication of figures was refused: what it was
// counted for is no longer current.
type FiguresChange string

const (
	// FiguresInventoryChanged is another inventory in use, or none, or
	// the one in use at another manifest.
	FiguresInventoryChanged FiguresChange = "inventory"
	// FiguresRegistrationsChanged is a path registered or unregistered.
	FiguresRegistrationsChanged FiguresChange = "registrations"
)

// FiguresChangedError refuses a publication of figures counted for a
// version of the inventory or of the registered paths that is no longer
// current. Current is the inventory in use when it refused, nil for none.
type FiguresChangedError struct {
	Change  FiguresChange
	Current *extid.Payload
}

func (err *FiguresChangedError) Error() string {
	return "the stored totals were counted for an inventory or registered paths that changed: " + string(err.Change)
}

// FiguresRepository stores a Bucket's stored totals: what a build counts
// from and publishes, what a registration reads and publishes to keep them
// exact, and what browsing, usage reports and path patterns read of them.
type FiguresRepository interface {
	// FiguresSource reads what a build of stored totals counts from, in
	// one snapshot.
	FiguresSource(ctx context.Context, id extid.StorageID) (FiguresSource, error)

	// PublishFigures writes, in one transaction, the own totals, class
	// rows and profile of every path, replacing any the storage has, the
	// handle's stamp of what they were counted for, the inventory's
	// totals where it has none, and the observations of the
	// publication's read, settled as a refresh's are, and returns, from
	// the same transaction, how many automatic registrations the storage
	// then has; or, with a FiguresChangedError when the inventory in use,
	// its manifest or the registration generation is not the
	// publication's, nothing. One that a person registered, tagged or
	// edited since the snapshot is manual, and not counted, though no
	// generation moved.
	PublishFigures(ctx context.Context, publication FiguresPublication) (int, error)

	// StoredFigures reads, in one snapshot, what a usage report of path
	// answers from (StoredFigures): the registered paths at or under
	// path, or every one when everyRegistration is set. A usage report
	// answers from it only while Complete is true and its inventory and
	// manifest are those of the handle the report read; otherwise it
	// reads the listing, or reads again where the inventory in use moved.
	StoredFigures(ctx context.Context, id extid.StorageID, path string, everyRegistration bool) (StoredFigures, error)

	// LevelFigures reads, in one snapshot, what a page of the children of
	// the path level sizes its child prefixes from (LevelFigures): the
	// registrations of children that are registered, and the level's own
	// profile only where the figures are complete; a nil Profile leaves
	// those prefixes to the inventory.
	LevelFigures(ctx context.Context, id extid.StorageID, level string, children []string) (LevelFigures, error)

	// StoredPatterns reads, in one snapshot, the patterns stored for path
	// (StoredPatterns). getPathPatterns answers from them only while
	// Complete is true, a summary is stored and their inventory and
	// manifest are those of the handle it read; otherwise it reads the
	// listing, or decides again where the inventory in use moved.
	StoredPatterns(ctx context.Context, id extid.StorageID, path string) (StoredPatterns, error)

	// PatternRules reads every rule set stored for the storage's paths,
	// by path, each with the format it was stored in; none is an empty
	// map.
	PatternRules(ctx context.Context, id extid.StorageID) (map[string]PatternRules, error)

	// HolderFigures reads, in one snapshot, the nearest registered path
	// above path of a Bucket that has own totals: its path, its own
	// totals, and the objects the stored totals count at or under it.
	// found is false where the storage's figures are not complete or no
	// path above has own totals; the registration then reads no holder.
	HolderFigures(ctx context.Context, id extid.StorageID, path string) (holder string, own usage.OwnFigures, files int64, found bool, err error)

	// PublishRegistrationFigures gives a path registered with no own
	// totals the figures read for it since (RegistrationFigures), in a
	// write of its own, as registering it with them does: where the
	// stored totals are complete and the path is still registered with
	// none. Where the record and the read disagree on the same objects,
	// the stored totals of the storage are no longer complete.
	PublishRegistrationFigures(ctx context.Context, id extid.StorageID, figures RegistrationFigures) error
}

// FiguresCounter counts the listing of a Bucket's inventory in use into
// stored totals (usage.AnalyzeInventory).
type FiguresCounter interface {
	// ReadFigures counts every key of the listing.
	ReadFigures(ctx context.Context, id extid.StorageID, source FiguresSource, request usage.FiguresRequest) (usage.Figures, error)

	// ReadPathFigures counts the keys at or under one path, as
	// ReadFigures counts every key: of the root every key, of a path
	// ending in "/" the keys that begin with it, and of any other path
	// its exact key.
	ReadPathFigures(ctx context.Context, id extid.StorageID, source FiguresSource, path string, request usage.FiguresRequest) (usage.Figures, error)

	// ReadFiguresWindows computes per-path surviving-range observation
	// windows for an inventory carrying RefreshedRanges, or nil when none
	// apply.
	ReadFiguresWindows(ctx context.Context, id extid.StorageID, source FiguresSource, paths map[string]observation.Kind, baseStart, baseEnd *time.Time) (map[string]ObservationWindow, error)
}

// InventoryAnalysis is what a build stored: the inventory and manifest it
// counted, how many registered paths, the root included, it stored totals
// for, AutomaticPaths of them automatic registrations, every object it
// counted with their known bytes and those of no length, the listing's
// coverage, how many profiles have a list capped at its limit, what it
// registered automatically, nil when it applied no rule, and how long the
// build took.
type InventoryAnalysis struct {
	InventoryID    extid.Payload
	ManifestSHA256 string
	Paths          int
	AutomaticPaths int
	Objects        int64
	Bytes          int64
	UnsizedObjects int64
	Coverage       InventoryCoverage
	CappedProfiles int
	Automatic      *AutomaticRegistrations
	Patterns       PatternsBuilt
	Elapsed        time.Duration
}

// PatternsBuilt is what a build stored of patterns: the paths summarized
// from a sample that held every file of the subtree, counted against
// rules, and estimated from a sample, Uncounted of these being paths the
// build would have counted but had no rules for yet; how many names each
// path's sample held at most; the rules it counted by; and how many reads
// the build made.
type PatternsBuilt struct {
	Sampled   int
	Counted   int
	Estimated int
	Uncounted int
	Limit     int
	Counts    PatternCounts
	Reads     int
}

// AnalyzeInventory counts the listing of a Bucket's inventory in use, with no
// transaction open, into each registered path's own totals and the
// profile of its subtree, and publishes them in one write that refuses,
// writing nothing, when the inventory in use or the registered paths
// changed while it counted. A Filesystem is NOT_IMPLEMENTED: a hard link
// can make a file the own file of a path in another branch, which a count
// by key does not follow, so its own totals and profiles stay null. A
// storage with no inventory in use is INVENTORY_REQUIRED, and an imported
// listing of one prefix in use, which leaves the root and the paths above
// it uncounted, is INVENTORY_NOT_USABLE with the reason outside_prefix.
// With a rule of automatic registration in options it counts the paths
// those rules can name before reading (firstPaths) and, in the same read,
// every folder of at least register_min_objects objects; it applies the rules to
// what it counted (planAutomatic), folds the figures of the paths they
// remove into the paths above them (usage.Figures.Fold), and publishes the
// registrations in the write of the figures, so that a build that fails
// registers nothing. It reads the listing once, but for patterns counted
// in a second read (PatternCountsFresh).
func (s *Service) AnalyzeInventory(ctx context.Context, id extid.StorageID, options FiguresOptions) (InventoryAnalysis, error) {
	plan, err := s.planAnalysis(ctx, id, options)
	if err != nil {
		return InventoryAnalysis{}, err
	}
	return s.analyze(ctx, plan)
}

// analysisPlan is a build that passed the checks made before its listing is
// read, with what they read of the record.
type analysisPlan struct {
	start   time.Time
	storage extid.StorageID
	options FiguresOptions
	source  FiguresSource
}

// inventory is the inventory in use that the build counts.
func (plan analysisPlan) inventory() extid.Payload { return *plan.source.Handle.InventoryID }

// planAnalysis makes the checks of AnalyzeInventory that read no listing.
func (s *Service) planAnalysis(ctx context.Context, id extid.StorageID, options FiguresOptions) (analysisPlan, error) {
	start := s.now()
	if err := requireStorageKind(id); err != nil {
		return analysisPlan{}, err
	}
	if err := options.check(); err != nil {
		return analysisPlan{}, err
	}
	if s.figures == nil {
		return analysisPlan{}, apierr.New(apierr.CodeUnavailable, "stored totals cannot be built by this server", nil)
	}

	source, err := s.repository.FiguresSource(ctx, id)
	if err != nil {
		return analysisPlan{}, MapStorageNotFound(id, err)
	}
	if id.Type == extid.Filesystem {
		return analysisPlan{}, apierr.New(apierr.CodeNotImplemented, "stored totals are built for Buckets only", map[string]any{"storage_id": id.String(), "kind": "filesystem"})
	}
	inventory := source.Handle.InventoryID
	if inventory == nil {
		return analysisPlan{}, InventoryRequired(id.Owner(), ReasonNoInventory, "stored totals are counted from the inventory in use, and the storage has none")
	}
	if source.ScopePrefix != nil {
		return analysisPlan{}, apierr.New(codeInventoryNotUsable, "the inventory in use lists one prefix, and stored totals count the whole Bucket", map[string]any{
			"storage_id":   id.String(),
			"inventory_id": extid.NewInventoryID(*inventory).String(),
			"reason":       "outside_prefix",
			"scope_prefix": *source.ScopePrefix,
			"path":         "",
		})
	}
	if source.Handle.Location == "" {
		return analysisPlan{}, inventoryNotUsable(id, *inventory)
	}
	return analysisPlan{start: start, storage: id, options: options, source: source}, nil
}

// analyze is AnalyzeInventory once its checks have passed.
func (s *Service) analyze(ctx context.Context, plan analysisPlan) (InventoryAnalysis, error) {
	start, id, options, source := plan.start, plan.storage, plan.options, plan.source
	inventory := source.Handle.InventoryID
	first := firstPaths(source, options)
	request, err := figuresRequest(&source)
	if err != nil {
		return InventoryAnalysis{}, apierr.Wrap(apierr.CodeUnavailable, "could not read the rate card for stored totals", nil, err)
	}
	request.Paths = first
	if source.Coverage == InventoryCoverageFull {
		// More folders found than the limit fail the build: it keeps the
		// figures of no more, and of none it cannot register.
		request.FolderMinimum, request.FoundLimit = options.RegisterMinObjects, options.limit()
		request.Nameable = func(folder string) bool { return storagepath.Valid(id, folder) }
	}

	count := func(request usage.FiguresRequest) (usage.Figures, error) {
		figures, err := s.figures.ReadFigures(ctx, id, source, request)
		var changed *FiguresChangedError
		if errors.As(err, &changed) {
			return usage.Figures{}, figuresConflict(id, *inventory, changed)
		}
		if err != nil {
			if ctx.Err() != nil {
				return usage.Figures{}, ctx.Err()
			}
			var reported *apierr.Error
			if errors.As(err, &reported) && (reported.Code() == apierr.CodeInternal || reported.Code() == apierr.CodeReadOnly || reported.Code() == codeInventoryNotUsable) {
				return usage.Figures{}, err
			}
			return usage.Figures{}, inventoryReadRefusal(id, *inventory, err)
		}
		if err := ValidateFigures(figures); err != nil {
			return usage.Figures{}, err
		}
		return figures, nil
	}
	mode := options.PatternCounts
	if mode == "" {
		mode = PatternCountsSampled
	}
	var stored map[string]*pathshape.Rules
	if mode == PatternCountsKnown {
		rows, err := s.repository.PatternRules(ctx, id)
		if err != nil {
			return InventoryAnalysis{}, err
		}
		stored = storedRules(rows)
	}
	// A count's bound is the objects of the listing it reads: those the
	// inventory records, or those the first read counted.
	files := pathshape.UnknownCount
	if source.Objects != nil {
		files = *source.Objects
	}
	// The read lowers the limit as it keeps more paths (patternRead.keep).
	limit := patternLimit(len(patternScopes(first)))
	read := newPatternRead(limit, true, stored, files)
	read.scanFileLimit = s.ScanFileLimit()
	read.request(&request)
	figures, err := count(request)
	if err == nil {
		err = read.finish()
	}
	if err != nil {
		return InventoryAnalysis{}, err
	}
	counted, countedRules, readCount := read, stored, 1

	publication := FiguresPublication{
		StorageID:      id,
		InventoryID:    *inventory,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Generation:     source.Generation,
		Coverage:       source.Coverage,
		Figures:        figures,
	}
	var automatic *AutomaticRegistrations
	if options.automatic() {
		if automatic, err = s.registerAutomatic(source, options, &publication); err != nil {
			return InventoryAnalysis{}, err
		}
		figures = publication.Figures
	}
	read.adopt(figures)
	if mode == PatternCountsFresh {
		// Learn in the read, count in a second of the same listing.
		rules, err := read.learnedRules(ctx, figures, request.Workers)
		if err != nil {
			return InventoryAnalysis{}, err
		}
		if len(rules) > 0 {
			// The second read only counts: it samples nothing and gives
			// its objects to the counts alone (ObserveOnly).
			second := newPatternRead(limit, false, rules, figures.Objects)
			second.request(&request)
			request.FolderMinimum, request.ObserveOnly = 0, true
			if _, err := count(request); err != nil {
				return InventoryAnalysis{}, err
			}
			if err := second.finish(); err != nil {
				return InventoryAnalysis{}, err
			}
			counted, countedRules, readCount = second, rules, 2
		}
	}
	layouts, err := read.outcome(ctx, figures, counted, countedRules, mode, request.Workers)
	if err != nil {
		return InventoryAnalysis{}, err
	}
	publication.Patterns, publication.Rules, publication.RulesFormat = layouts.Patterns, layouts.Rules, pathshape.RulesFormat
	// The read is of the paths the build leaves, the automatic
	// registrations included, as the figures are.
	var changed *FiguresChangedError
	if publication.Read, err = s.figuresRead(ctx, id, source, figures); err != nil {
		if errors.As(err, &changed) {
			return InventoryAnalysis{}, figuresConflict(id, *inventory, changed)
		}
		return InventoryAnalysis{}, err
	}
	// The automatic registrations the build leaves: those it registered,
	// and those it kept that no person made manual while it read.
	automaticPaths, err := s.repository.PublishFigures(ctx, publication)
	if err != nil {
		if errors.As(err, &changed) {
			return InventoryAnalysis{}, figuresConflict(id, *inventory, changed)
		}
		return InventoryAnalysis{}, err
	}
	if automatic != nil {
		automatic.Kept = automaticPaths - len(automatic.Registered)
	}

	capped := 0
	for _, path := range figures.Paths {
		if path.Profile.Extensions.Capped {
			capped++
		}
	}
	root := figures.Paths[""].Profile.Total
	return InventoryAnalysis{
		AutomaticPaths: automaticPaths,
		CappedProfiles: capped,
		InventoryID:    *inventory,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Paths:          len(figures.Paths),
		Objects:        figures.Objects,
		Bytes:          root.Bytes,
		UnsizedObjects: root.UnsizedFiles,
		Coverage:       source.Coverage,
		Automatic:      automatic,
		Patterns: PatternsBuilt{
			Sampled:   layouts.Sampled,
			Counted:   layouts.Counted,
			Estimated: layouts.Estimated,
			Limit:     read.sampleLimit(),
			Counts:    mode,
			Uncounted: layouts.Uncounted,
			Reads:     readCount,
		},
		Elapsed: s.now().Sub(start),
	}, nil
}

// figuresRequest is what every count of source asks, on every processor:
// truncated where its listing is, against the listing's end, and at the
// class minimums of the Bucket's rate card where it has one. Its error is
// the rate card's.
func figuresRequest(source *FiguresSource) (usage.FiguresRequest, error) {
	request := usage.FiguresRequest{
		Workers:   runtime.GOMAXPROCS(0),
		Reference: source.Handle.FinishedAt(),
	}
	if source.Bucket != nil {
		estimated, err := objprice.Estimated(string(source.Bucket.Provider))
		if err != nil {
			return usage.FiguresRequest{}, err
		}
		if estimated {
			prices, err := BucketPrices(*source.Bucket)
			if err != nil {
				return usage.FiguresRequest{}, err
			}
			request.ClassMinimums = prices.ClassMinimums()
		}
	}
	return request, nil
}

// figuresRead is the read of the root and every registered path that a
// build's figures give, as putting the inventory in use reads them
// (PrepareInventoryUse): one read of the listing, from its start to its
// end, each path observed when the listing ended with the whole subtree's
// files, known bytes, files of no length and newest time; a path ending
// in "/" absent when it holds nothing, an object when it holds only the
// object at its key, and an object and a prefix when it holds more; any
// other path an object or absent. A path whose own object has no length
// is kept as it is, where putting the inventory in use refuses the whole
// read: the count publishes the other paths. A listing that left
// something out truncates every path, a managed one's too, whose read
// truncates only the paths where an omission lies: a count does not know
// where.
func (s *Service) figuresRead(ctx context.Context, id extid.StorageID, source FiguresSource, figures usage.Figures) (PathRead, error) {
	record, err := s.repository.GetInventoryRecord(ctx, *source.Handle.InventoryID)
	if err != nil {
		return PathRead{}, err
	}
	if record.Result == nil || record.Result.ListingStartedAt == nil {
		return PathRead{}, inventoryNotUsable(id, *source.Handle.InventoryID)
	}

	read := PathRead{
		StorageID:   id,
		Source:      ObservationSourceInventory,
		InventoryID: source.Handle.InventoryID,
		Run:         source.Handle.ManifestSHA256,
		BeganAt:     record.Result.ListingStartedAt.UTC(),
		EndedAt:     record.Result.ListingFinishedAt.UTC(),
		FromReport:  record.Result.FromReport(),
		LeftOut:     source.Coverage != InventoryCoverageFull,
		Captured:    make(map[string]bool, len(figures.Paths)),
	}
	results := make([]observation.TargetResult, 0, len(figures.Paths))
	for path, figure := range figures.Paths {
		read.Captured[path] = true
		result, ok := figureObservation(path, figure, read.BeganAt, read.EndedAt, read.LeftOut)
		if !ok {
			if read.Blocked == nil {
				read.Blocked = map[string]bool{}
			}
			read.Blocked[path] = true
			continue
		}
		if result.Coverage == observation.CoverageTruncated {
			result.UnreadEntriesOnly = source.Handle.UnreadEntriesOnly
		}
		results = append(results, observation.TargetResult{Path: path, Meaningful: true, Result: result})
	}
	read.captureResults(results)
	kinds := make(map[string]observation.Kind, len(read.Captured))
	for path := range read.Captured {
		if found, exists := read.Found[path]; exists {
			kinds[path] = found.Kind
		} else {
			kinds[path] = ""
		}
	}
	windows, err := s.figures.ReadFiguresWindows(ctx, id, source, kinds, &read.BeganAt, &read.EndedAt)
	if err != nil {
		return PathRead{}, err
	}
	if len(windows) > 0 {
		read.PathWindows = windows
	}
	return read, nil
}

// figureObservation is what a read of the listing observes at path, from
// its figures, as inventoryResult in internal/service gives it from the
// listing's summary; false when the object at its key has no length.
func figureObservation(path string, figure usage.PathFigures, startedAt, observedAt time.Time, truncated bool) (observation.Result, bool) {
	self, total := figure.Self, figure.Profile.Total
	if self != nil && self.Size == nil {
		return observation.Result{}, false
	}
	kind := observation.BucketKind(path, total.Files, self != nil)
	result := observation.Result{
		Kind:        kind,
		Coverage:    observation.CoverageFull,
		Consistency: observation.ConsistencyBestEffort,
		StartedAt:   startedAt,
		ObservedAt:  observedAt,
		Producer:    "varve",
	}
	if truncated {
		result.Coverage = observation.CoverageTruncated
	}
	if kind == observation.KindObject || kind == observation.KindObjectAndPrefix {
		result.Exact = &observation.Exact{Bytes: *self.Size, ModifiedAt: self.Modified}
	}
	if kind == observation.KindPrefix || kind == observation.KindObjectAndPrefix {
		result.Stats = &observation.Stats{Count: total.Files, Bytes: total.Bytes, ModifiedAt: total.LastModifiedAt, UnsizedFiles: total.UnsizedFiles}
	}
	return result, true
}

// figuresConflict is INVENTORY_CONFLICT for figures counted from expected
// that the record refused, with the reason it gives: inventory when the
// inventory in use or its manifest changed, registrations when a path was
// registered or unregistered.
func figuresConflict(id extid.StorageID, expected extid.Payload, changed *FiguresChangedError) error {
	details := map[string]any{
		"storage_id":            id.String(),
		"expected_inventory_id": extid.NewInventoryID(expected).String(),
		"inventory_id":          nil,
		"reason":                string(changed.Change),
	}
	if changed.Current != nil {
		details["inventory_id"] = extid.NewInventoryID(*changed.Current).String()
	}
	message := "the inventory in use changed while its figures were counted; nothing was stored"
	if changed.Change == FiguresRegistrationsChanged {
		message = "a path was registered or unregistered while the figures were counted; nothing was stored"
	}
	return apierr.New(apierr.CodeInventoryConflict, message, details)
}

// OwnObjectBelow reports whether a registered path of a Bucket strictly
// under path, a folder or the root, owns an object: paths are those with
// own totals, in byte order, so that those under path follow it, and
// objects is how many each owns.
func OwnObjectBelow(paths []string, path string, objects func(path string) int64) bool {
	if !storagepath.IsKeyPrefix(path) {
		return false
	}
	at, _ := slices.BinarySearch(paths, path)
	for _, below := range paths[at:] {
		if !strings.HasPrefix(below, path) {
			return false
		}
		if below != path && objects(below) > 0 {
			return true
		}
	}
	return false
}
