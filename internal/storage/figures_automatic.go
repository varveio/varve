// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"maps"
	"slices"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
)

// DefaultRegisterLimit is the most automatic registrations a build leaves
// a storage with when FiguresOptions.RegisterLimit is 0.
const DefaultRegisterLimit = 10_000

// FiguresOptions are what a build of stored totals registers on its own,
// so that the folders registered have stored totals. With a positive
// RegisterMinObjects it registers every folder of the Bucket, a key prefix
// ending in "/", of at least that many objects; with RegisterParents,
// every folder above a manual registration. On each build it keeps an
// automatic registration that one of the rules it applies keeps, the
// first one also while the folder holds at least half of RegisterMinObjects,
// and unregisters the others those rules made, leaving those of a rule
// it does not apply. It refuses to leave more than RegisterLimit
// automatic registrations, DefaultRegisterLimit when 0. With neither rule
// it registers and unregisters nothing.
type FiguresOptions struct {
	RegisterMinObjects int64
	RegisterParents    bool
	RegisterLimit      int64
	PatternCounts      PatternCounts
}

// automatic reports whether the options apply a rule of automatic
// registration.
func (options FiguresOptions) automatic() bool {
	return options.RegisterMinObjects > 0 || options.RegisterParents
}

func (options FiguresOptions) check() error {
	refuse := func(field, message string) error {
		return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": field})
	}
	switch {
	case options.RegisterMinObjects < 0:
		return refuse("register_min_objects", "register_min_objects is a number of objects of at least 1")
	case options.RegisterLimit < 0:
		return refuse("register_limit", "register_limit is a number of registrations of at least 1")
	case options.RegisterLimit > 0 && !options.automatic():
		return refuse("register_limit", "register_limit bounds what register_min_objects and register_parents register, and the request sets neither")
	case !slices.Contains([]PatternCounts{"", PatternCountsSampled, PatternCountsKnown, PatternCountsFresh}, options.PatternCounts):
		return refuse("pattern_counts", "pattern_counts is sampled, known or fresh")
	}
	return nil
}

func (options FiguresOptions) limit() int64 {
	if options.RegisterLimit > 0 {
		return options.RegisterLimit
	}
	return DefaultRegisterLimit
}

// AutomaticRegistrations is what a build that applies a rule of automatic
// registration did: the rules, MinObjects 0 for none by object count; the
// folders it registered and the automatic registrations it removed, each in
// path order; how many it kept; the folders of at least From objects that no path can name,
// being no UTF-8, which it left unregistered; and whether the listing was truncated, when the rule by object
// count registers and removes nothing: a lower bound shows no folder
// smaller than it was, nor gone.
type AutomaticRegistrations struct {
	MinObjects int64
	Parents    bool
	Registered []string
	Removed    []string
	Kept       int
	Unnamed    int
	Truncated  bool
}

// parentFolders are the folders above every manual registration of
// source: each key prefix ending in "/" above its path, but the root.
func parentFolders(source FiguresSource) map[string]bool {
	parents := map[string]bool{}
	for _, path := range source.Paths {
		if _, automatic := source.Automatic[path]; automatic {
			continue
		}
		for end := len(path) - 1; end > 0; end-- {
			if path[end-1] == '/' {
				parents[path[:end]] = true
			}
		}
	}
	return parents
}

// firstPaths are the paths a build counts by name in its one read:
// source's, and with RegisterParents the folders above its manual
// registrations; without a rule by object count, less the folders
// registered as parents that are no longer above a manual registration,
// which need no count to be removed. The folders the rule by object count
// finds are counted in the same read.
func firstPaths(source FiguresSource, options FiguresOptions) []string {
	if !options.automatic() {
		return source.Paths
	}
	parents := map[string]bool{}
	if options.RegisterParents {
		parents = parentFolders(source)
	}
	var paths []string
	for _, path := range source.Paths {
		gone := options.RegisterParents && options.RegisterMinObjects == 0 && source.Automatic[path] == RegisteredAsParent && !parents[path]
		if !gone {
			paths = append(paths, path)
		}
		delete(parents, path)
	}
	return append(paths, slices.Sorted(maps.Keys(parents))...)
}

// registerAutomatic applies the rules of automatic registration to the
// figures of publication, counted with every folder of at least
// options.RegisterMinObjects objects kept, and sets in it the registrations to
// write and the figures of the paths they leave: those of the paths no
// rule keeps, and of the folders no path can name, join the paths above
// them (usage.Figures.Fold). It refuses to leave more automatic
// registrations than options allow.
func (s *Service) registerAutomatic(source FiguresSource, options FiguresOptions, publication *FiguresPublication) (*AutomaticRegistrations, error) {
	id := publication.StorageID
	truncated := source.Coverage != InventoryCoverageFull
	plan := planAutomatic(id, source, publication.Figures, options, truncated)
	automatic := plan.AutomaticRegistrations
	// Each folder found and not kept is one more to register.
	if total := int64(plan.Kept+len(plan.Registered)) + publication.Figures.Unkept; total > options.limit() {
		return nil, registrationLimit(id, options, total)
	}
	publication.Register, publication.Unregister, publication.Remethod = plan.register, plan.unregister, plan.remethod
	publication.Planned = source.Automatic
	publication.RegisteredAt = Instant(s.now())

	leaves := make(map[string]bool, len(plan.paths))
	for _, path := range plan.paths {
		if _, ok := publication.Figures.Paths[path]; !ok {
			return nil, apierr.New(apierr.CodeInternal, fmt.Sprintf("the build counted no figures for %q, which it registers; nothing was stored", path), nil)
		}
		leaves[path] = true
	}
	var remove []string
	for path := range publication.Figures.Paths {
		if !leaves[path] {
			remove = append(remove, path)
		}
	}
	if err := publication.Figures.Fold(remove); err != nil {
		return nil, err
	}
	return &automatic, nil
}

// automaticPlan is the rules of automatic registration applied to what a
// build counted: the folders to register, each with its method, the
// automatic registrations to remove, in path order, those kept by another
// rule than they were made by, each with its new method, and the
// registered paths they leave.
type automaticPlan struct {
	AutomaticRegistrations
	register   map[string]RegistrationMethod
	unregister []string
	remethod   map[string]RegistrationMethod
	paths      []string
}

// planAutomatic applies the rules options enable to the figures counted
// with the folders of at least options.RegisterMinObjects objects found
// (usage.Figures.Folders), unless the listing is truncated. Every folder a
// rule names that is not registered is registered by it, by object count
// where both name it, unless no path can name it.
//
// Each rule keeps and removes the registrations it made alone: one made
// by a rule the build does not apply is left as it is. The rule by object
// count keeps an automatic registration while its subtree holds at least
// half of RegisterMinObjects objects, and its own whatever they hold in a
// truncated listing; the rule of parents one that lies above a manual
// registration. One is kept when a rule the build applies keeps it, its
// method moved to that rule, by object count where both do; one made by
// a rule the build applies is removed when none keeps it. A manual
// registration is never removed, whatever it holds.
func planAutomatic(id extid.StorageID, source FiguresSource, figures usage.Figures, options FiguresOptions, truncated bool) automaticPlan {
	plan := automaticPlan{
		AutomaticRegistrations: AutomaticRegistrations{MinObjects: options.RegisterMinObjects, Parents: options.RegisterParents, Truncated: truncated && options.RegisterMinObjects > 0},
		register:               map[string]RegistrationMethod{},
		remethod:               map[string]RegistrationMethod{},
	}
	registered := make(map[string]bool, len(source.Paths))
	for _, path := range source.Paths {
		registered[path] = true
	}
	parents := map[string]bool{}
	if options.RegisterParents {
		parents = parentFolders(source)
	}
	counting := options.RegisterMinObjects > 0 && !truncated
	found := map[string]bool{}
	if counting {
		plan.Unnamed = int(figures.Unnamed)
		for folder := range figures.Folders {
			if !storagepath.Valid(id, folder) {
				plan.Unnamed++
				continue
			}
			found[folder] = true
		}
	}

	for folder := range parents {
		if !registered[folder] {
			plan.register[folder] = RegisteredAsParent
		}
	}
	for folder := range found {
		if !registered[folder] {
			plan.register[folder] = RegisteredByObjectCount
		}
	}

	removed := map[string]bool{}
	for path, method := range source.Automatic {
		if method != RegisteredByObjectCount && method != RegisteredAsParent {
			continue // a method no rule here makes: left as it is
		}
		// A truncated listing shows no folder smaller: the rule by object
		// count keeps its own and takes no other.
		byCount := options.RegisterMinObjects > 0 && (truncated && method == RegisteredByObjectCount || !truncated && 2*figures.Paths[path].Profile.Total.Files >= options.RegisterMinObjects)
		byParent := options.RegisterParents && parents[path]
		ownRule := method == RegisteredByObjectCount && options.RegisterMinObjects > 0 || method == RegisteredAsParent && options.RegisterParents
		switch {
		case byCount:
			if method != RegisteredByObjectCount {
				plan.remethod[path] = RegisteredByObjectCount
			}
		case byParent:
			if method != RegisteredAsParent {
				plan.remethod[path] = RegisteredAsParent
			}
		case ownRule:
			plan.unregister = append(plan.unregister, path)
			removed[path] = true
		}
	}
	slices.Sort(plan.unregister)

	for _, path := range source.Paths {
		if !removed[path] {
			plan.paths = append(plan.paths, path)
		}
	}
	plan.Registered, plan.Removed = slices.Sorted(maps.Keys(plan.register)), plan.unregister
	plan.paths = append(plan.paths, plan.Registered...)
	plan.Kept = len(source.Automatic) - len(plan.Removed)
	return plan
}

// registrationLimit refuses a build that would leave more automatic
// registrations than its limit.
func registrationLimit(id extid.StorageID, options FiguresOptions, total int64) error {
	message := fmt.Sprintf("the build would leave %d automatic registrations, more than the limit of %d; nothing was stored", total, options.limit())
	var from any
	if options.RegisterMinObjects > 0 {
		from = options.RegisterMinObjects
	}
	return apierr.New(apierr.CodeRegistrationLimit, message, map[string]any{
		"storage_id":           id.String(),
		"register_min_objects": from,
		"register_parents":     options.RegisterParents,
		"register_limit":       options.limit(),
		"automatic_path_count": total,
	})
}
