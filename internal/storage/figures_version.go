// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"slices"
	"strings"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// VersionCountRequest asks the preparation of a version of a Bucket's
// inventory in use to count the keys of the range the version replaced,
// as a count of stored totals does (usage.AnalyzeInventory): in the version
// it replaces with Old, and in the new one with New. Each counts as
// registered the paths of its Paths that begin with the range's prefix;
// the preparation sets each request's UnreadEntries from its listing.
// Old's are the registered paths with own totals, which own their
// objects in the version replaced; New's are every registered path, so
// that one with no figures gets them, as a count gives them.
type VersionCountRequest struct {
	Old, New usage.FiguresRequest
}

// VersionCount is what a preparation counted for a VersionCountRequest:
// Prefix is the range the version replaced, the keys that begin with it,
// and Old and New its figures in the version replaced and the new one.
type VersionCount struct {
	Prefix   string
	Old, New usage.Figures
}

// VersionCounter is a RangeVersionWriter that counts, as it prepares the
// next version, the range it replaces (InventoryVersionUpdate.Counted).
type VersionCounter interface {
	CountVersion(request VersionCountRequest)
}

// VersionFigures are the stored totals a new version of a Bucket's
// inventory in use publishes for the range it replaced, the keys that
// begin with Prefix, in the transaction of the version, so that the
// storage's figures stay complete: of every registered path that begins
// with Prefix, its own totals in the new version (Own) and its profile,
// patterns and rules counted from it, Patterns and Rules nil where a count
// stores none, and of those with own totals, their own totals in the
// version replaced (Old); and OldRest and Rest, the objects of the range
// no such path owns, in each version: the nearest registered path above
// the range that has own totals owns them. A path of Own that is not in
// Old has no own totals before the version, and its objects there are
// in OldRest or the Old of the path of the range above it.
//
// The writer checks them against the record: the inventory, manifest and
// coverage of complete figures, the registered paths of the range, those
// with own totals each with Old and the others with none. It gives each
// its Own and the rest, and the holder of the range its own with OldRest
// replaced by Rest (usage.ReplaceOwn). The profile of every registered path above the
// range, of a subtree the version changed, is no longer stored; the
// others are carried to the new version. Where the holder's newest time
// cannot be told, or the record and the counts disagree, no figure stays
// complete.
type VersionFigures struct {
	Prefix         string
	InventoryID    extid.Payload
	ManifestSHA256 string
	Coverage       InventoryCoverage
	Own            map[string]usage.OwnFigures
	Old            map[string]usage.OwnFigures
	Rest, OldRest  usage.OwnFigures
	Profiles       map[string]usage.Profile
	Patterns       map[string][]byte
	Rules          map[string][]byte
	RulesFormat    int
}

// WithheldGains is figures.Rest with the own objects of each path of the
// range that has no own totals before the version and no path of the
// range with them above it, whose objects the holder of the range held,
// each of which it deletes from gains: those paths stay without figures,
// and the holder keeps their objects, as before the version. The holder
// then gives up only what it held of the range that a path of the range
// with own totals holds now, and its newest time may be told where it
// could not be had it given up those paths' objects too.
func (figures *VersionFigures) WithheldGains(gains map[string]usage.OwnFigures) usage.OwnFigures {
	rest := figures.Rest
	for path, own := range figures.Own {
		if _, counted := figures.Old[path]; counted {
			continue
		}
		held := true
		ancestors := AncestorsFor(extid.Bucket, path)
		ancestors.Next() // the path itself
		for ancestor, ok := ancestors.Next(); ok && held; ancestor, ok = ancestors.Next() {
			_, counted := figures.Old[ancestor]
			held = !counted
		}
		if held {
			rest = usage.AddOwn(rest, own)
			delete(gains, path)
		}
	}
	return rest
}

// versionCount is a request to count a version's range, with what makes
// its figures once counted: the snapshot of the storage's figures and the
// samples of the new version's read.
type versionCount struct {
	source  *FiguresSource
	read    *patternRead
	request VersionCountRequest
}

// versionCount prepares the count of the range the next version of a
// Bucket's inventory in use replaces, nil where its figures are not
// complete or there is nothing to keep (RefreshSupport.UpdatableFiguresSource).
func (service *Refresher) versionCount(ctx context.Context, id extid.StorageID) (*versionCount, error) {
	source, err := service.paths.UpdatableFiguresSource(ctx, id)
	if err != nil || source == nil {
		return nil, err
	}
	request, err := figuresRequest(source)
	if err != nil {
		return nil, nil
	}
	old := request
	for _, path := range source.Paths {
		if !source.Uncounted[path] {
			old.Paths = append(old.Paths, path)
		}
	}
	request.Paths = source.Paths
	count := &versionCount{source: source, request: VersionCountRequest{Old: old, New: request}}
	count.read = newPatternRead(patternLimit(len(patternScopes(source.Paths))), true, nil, pathshape.UnknownCount)
	count.read.request(&count.request.New)
	return count, nil
}

// figures are the VersionFigures of what was counted, nil where the
// version replaced no range of a folder.
func (count *versionCount) figures(ctx context.Context, counted *VersionCount, manifest string) (*VersionFigures, error) {
	if counted == nil {
		return nil, nil
	}
	figures := &VersionFigures{
		Prefix:         counted.Prefix,
		InventoryID:    *count.source.Handle.InventoryID,
		ManifestSHA256: manifest,
		Coverage:       count.source.Coverage,
		Own:            map[string]usage.OwnFigures{},
		Old:            map[string]usage.OwnFigures{},
		Profiles:       map[string]usage.Profile{},
		Patterns:       map[string][]byte{},
		Rules:          map[string][]byte{},
		RulesFormat:    pathshape.RulesFormat,
	}
	var folders []string
	for path, read := range counted.New.Paths {
		if path == "" && counted.Prefix != "" {
			figures.Rest, figures.OldRest = read.Own, counted.Old.Paths[""].Own
			continue
		}
		figures.Own[path] = read.Own
		if counted, ok := counted.Old.Paths[path]; ok {
			figures.Old[path] = counted.Own
		}
		figures.Profiles[path] = read.Profile
		if path == "" || strings.HasSuffix(path, "/") {
			folders = append(folders, path)
		}
	}
	count.read.adopt(counted.New)
	for _, path := range slices.Sorted(slices.Values(folders)) {
		layouts, rules, err := count.read.pathPatterns(ctx, counted.New, path)
		if err != nil {
			return nil, err
		}
		figures.Patterns[path] = layouts
		if rules != nil {
			figures.Rules[path] = rules
		}
	}
	return figures, nil
}
