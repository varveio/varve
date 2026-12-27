// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// RegistrationFigures are the stored totals that registering Path in a
// Bucket publishes, in the transaction of the registration, so that the
// storage's figures stay complete and exact: read, with no transaction
// open, from the keys at or under Path in the inventory in use at
// ManifestSHA256, whose figures were complete then. Own are the own
// totals, as a count stores them, of Path and of every registered path
// under it that had own totals, which the read counted as registered:
// the objects of one under it with none go to the nearest of those above
// it. Profile, Patterns and Rules, in RulesFormat, are Path's as a count
// stores them, sampled with the limit the paths registered then set,
// Patterns and Rules nil where it stores none.
//
// Where Holder is not nil, the read was of the keys at or under it, the
// nearest registered path above Path that has own totals, and Own holds
// its own totals, and those of every registered path under it that had
// them, as a count with Path registered gives them.
//
// The writer checks them against the record (FiguresRepository): the inventory
// and manifest of complete figures, and the registered paths under what
// was read that have own totals, each with the own totals Own gives it,
// the holder with those Path takes. It takes Path's own objects from the
// nearest registered path above it that has own totals, which keeps those
// Own gives it where it was read and what is left otherwise
// (usage.SubtractOwn), and stamps the figures complete for the
// registration. Where the registered paths under Path differ, or what is
// left above cannot be told, Path is registered with no figures and every
// other path keeps its own; where the record and the read disagree, no
// figure of the storage stays complete.
type RegistrationFigures struct {
	Path           string
	Holder         *string
	InventoryID    extid.Payload
	ManifestSHA256 string
	Coverage       InventoryCoverage
	Own            map[string]usage.OwnFigures
	Profile        usage.Profile
	Patterns       []byte
	Rules          []byte
	RulesFormat    int
}

// AppliesTo reports whether figures were read for the version and coverage
// that before, the stamp of complete figures, says they were counted for,
// and hold Path's own totals. The writer registers Path with no figures
// otherwise.
func (figures RegistrationFigures) AppliesTo(before FiguresStamp) bool {
	version := InventoryVersion{InventoryID: figures.InventoryID, ManifestSHA256: figures.ManifestSHA256}
	_, counted := figures.Own[figures.Path]
	return counted && before.CountedFor(version, figures.Coverage)
}

// CountedUnder is the prefix that the registered paths figures were counted
// with begin with, where holder is the nearest registered path above Path
// that has own totals: Path, or the holder where it was read. The prefix is
// nil for a key, under which no path is. ok is false where the holder read
// is another path.
func (figures RegistrationFigures) CountedUnder(holder string) (prefix *string, ok bool) {
	read := figures.Path
	if figures.Holder != nil {
		if *figures.Holder != holder {
			return nil, false
		}
		read = holder
	}
	if !storagepath.IsKeyPrefix(read) {
		return nil, true
	}
	return &read, true
}

// HolderKeeps is what holder, whose own totals are held, keeps once Path
// takes its own: with usage.OwnExact, the writer stores it with Path's.
// under are the stored own totals of the registered paths CountedUnder
// names. It is usage.OwnUnknown where they are other paths than those
// figures were counted with, or what is left cannot be told, and
// usage.OwnInconsistent where the record and figures disagree on the same
// paths.
func (figures RegistrationFigures) HolderKeeps(holder string, held usage.OwnFigures, under map[string]usage.OwnFigures) (usage.OwnFigures, usage.OwnChange) {
	// The paths are compared whole before any totals, so that a record
	// counted by other paths is told from one that disagrees on the same
	// paths whatever order the map gives them in.
	if len(under)+1 != len(figures.Own) {
		return usage.OwnFigures{}, usage.OwnUnknown
	}
	for below := range under {
		if _, ok := figures.Own[below]; !ok || below == figures.Path {
			return usage.OwnFigures{}, usage.OwnUnknown
		}
	}
	own := figures.Own[figures.Path]
	for below, stored := range under {
		counted := figures.Own[below]
		if below == holder {
			counted = usage.AddOwn(counted, own)
		}
		if !usage.SameOwn(stored, counted) {
			return usage.OwnFigures{}, usage.OwnInconsistent
		}
	}
	if figures.Holder != nil {
		return figures.Own[holder], usage.OwnExact
	}
	return usage.SubtractOwn(held, own)
}

// UpdatableFiguresSource is the snapshot of a Bucket's figures that the
// reads of its new registrations (Service.registrationFigures), and the
// count of a new version of its inventory in use (Refresher), count
// against. It is nil where no read can keep them exact: a storage that is
// no Bucket, a service with no figures counter (Readers.Figures), and
// figures that are not complete.
func (s *Service) UpdatableFiguresSource(ctx context.Context, id extid.StorageID) (*FiguresSource, error) {
	if id.Type != extid.Bucket {
		return nil, nil
	}
	if s.figures == nil {
		return nil, nil
	}
	source, err := s.repository.FiguresSource(ctx, id)
	if err != nil {
		return nil, MapStorageNotFound(id, err)
	}
	if !source.Complete || source.Handle.InventoryID == nil || source.ScopePrefix != nil || source.Handle.Location == "" {
		return nil, nil
	}
	return &source, nil
}

// registrationFigures reads, from the inventory in use, the figures that
// registering path in a Bucket publishes (RegistrationFigures), against the
// registered paths of source and their own totals. beyond is how many more
// paths than source has are registered when path is, path aside: the paths
// a batch registers before it, or, less, those it registered after it,
// which source has with no own totals; the count samples names with the
// limit that many paths set. It reads only the keys at or under path, in
// key order, and its cost follows the objects there; it honors ctx and
// returns its error, so that a registration canceled while it reads writes
// nothing. Where the newest time that the nearest registered path above
// path with own totals keeps cannot be told from its figures and path's
// (usage.SubtractOwn), and that path holds at most ScanFileLimit objects,
// it reads the keys at or under that path instead
// (RegistrationFigures.Holder). It is nil, and the registration records
// path with no figures, where source is nil, for the root and a path
// registered already with own totals, and where the listing cannot be read
// here: a remote one this server does not read, one replaced since the
// snapshot, or one that does not read as recorded.
func (s *Service) registrationFigures(ctx context.Context, id extid.StorageID, source *FiguresSource, path string, beyond int) (*RegistrationFigures, error) {
	if source == nil || path == "" {
		return nil, nil
	}
	if _, registered := slices.BinarySearch(source.Paths, path); registered && !source.Uncounted[path] {
		return nil, nil
	}
	request, err := figuresRequest(source)
	if err != nil {
		return nil, nil
	}
	// A count samples each path's names with the limit its paths set
	// (patternRead.adopt): those registered, the root among them, and this
	// one.
	scopes := len(source.Paths) + beyond + 1
	if _, rooted := slices.BinarySearch(source.Paths, ""); !rooted {
		scopes++
	}
	limit := patternLimit(scopes)
	read := newPatternRead(limit, true, nil, pathshape.UnknownCount)
	read.request(&request)
	figures, err := s.readRegistration(ctx, id, source, path, path, request)
	if err != nil || figures == nil {
		return nil, err
	}
	read.adopt(*figures)
	layouts, rules, err := read.pathPatterns(ctx, *figures, path)
	if err != nil {
		// What a count would refuse leaves the path with no figures.
		return nil, ctx.Err()
	}

	prepared := &RegistrationFigures{
		Path:           path,
		InventoryID:    *source.Handle.InventoryID,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Coverage:       source.Coverage,
		Own:            map[string]usage.OwnFigures{},
		Profile:        figures.Paths[path].Profile,
		Patterns:       layouts,
		Rules:          rules,
		RulesFormat:    pathshape.RulesFormat,
	}
	// The root is no path of a read of the keys under path.
	for registered, counted := range figures.Paths {
		if registered != "" {
			prepared.Own[registered] = counted.Own
		}
	}
	return prepared, s.readHolder(ctx, id, source, prepared, request)
}

// readHolder reads, for prepared, the keys at or under the nearest
// registered path above its path that has own totals, where what that
// path keeps of them cannot be told otherwise and it holds at most
// ScanFileLimit objects, each of its classes counted at the minimum the
// read counts it at; and leaves prepared as it is otherwise.
func (s *Service) readHolder(ctx context.Context, id extid.StorageID, source *FiguresSource, prepared *RegistrationFigures, request usage.FiguresRequest) error {
	holder, held, files, found, err := s.repository.HolderFigures(ctx, id, prepared.Path)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return nil
	}
	if !found || files > s.ScanFileLimit() {
		return nil
	}
	if _, change := usage.SubtractOwn(held, prepared.Own[prepared.Path]); change != usage.OwnUnknown {
		return nil
	}
	if !usage.ClassesAtMinimums(held.Classes, request.ClassMinimums) {
		return nil
	}
	request.Sample, request.Observe = nil, nil
	figures, err := s.readRegistration(ctx, id, source, holder, prepared.Path, request)
	if err != nil || figures == nil {
		return err
	}
	prepared.Own, prepared.Holder = map[string]usage.OwnFigures{}, &holder
	for registered, counted := range figures.Paths {
		if registered != "" || holder == "" {
			prepared.Own[registered] = counted.Own
		}
	}
	return nil
}

// readRegistration counts the keys at or under scope, path or a
// registered path above it, with path and the registered paths under scope
// that have own totals as registered. It is nil where the listing cannot
// be read here, and the context's error where it ended.
func (s *Service) readRegistration(ctx context.Context, id extid.StorageID, source *FiguresSource, scope, path string, request usage.FiguresRequest) (*usage.Figures, error) {
	request.Paths = []string{scope, path}
	if storagepath.IsKeyPrefix(scope) {
		for _, registered := range pathsUnder(source.Paths, scope) {
			if registered != scope && strings.HasPrefix(registered, scope) && !source.Uncounted[registered] {
				request.Paths = append(request.Paths, registered)
			}
		}
	}
	request.Paths = slices.Compact(request.Paths)
	figures, err := s.figures.ReadPathFigures(ctx, id, *source, scope, request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, nil
	}
	if err := ValidateFigures(figures); err != nil {
		return nil, nil
	}
	return &figures, nil
}

// pathPatterns is what a count with no pattern counts stores of the patterns
// of path from the read's samples of figures, adopted: its summary and its
// rules, each nil where it stores none, as for a path that is no folder.
func (read *patternRead) pathPatterns(ctx context.Context, figures usage.Figures, path string) (layouts, rules []byte, err error) {
	if !storagepath.IsKeyPrefix(path) {
		return nil, nil, nil
	}
	if err := read.fold(slices.Collect(maps.Keys(figures.Paths))); err != nil {
		return nil, nil, err
	}
	result, err := read.settle(ctx, path, figures.Paths[path], nil, nil, PatternCountsSampled)
	if err != nil {
		return nil, nil, err
	}
	if layouts, err = EncodeStoredPatterns(result.summary); err != nil {
		return nil, nil, err
	}
	if result.rules != nil {
		if rules, err = json.Marshal(result.rules); err != nil {
			return nil, nil, err
		}
	}
	return layouts, rules, nil
}

// pathsUnder is the paths of sorted, in byte order, whose bytes begin
// with prefix.
func pathsUnder(sorted []string, prefix string) []string {
	start, _ := slices.BinarySearch(sorted, prefix)
	end := start
	for end < len(sorted) && strings.HasPrefix(sorted[end], prefix) {
		end++
	}
	return sorted[start:end]
}
