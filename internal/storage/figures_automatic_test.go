// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/usage"
)

// subtreeFigures are figures of paths, each holding the objects given and
// owning as many, with folders as the folders found.
func subtreeFigures(paths map[string]int64, folders map[string]int64) usage.Figures {
	figures := usage.Figures{Paths: map[string]usage.PathFigures{}, Folders: folders}
	for path, objects := range paths {
		figures.Paths[path] = usage.PathFigures{
			Own:     usage.OwnFigures{Measure: usage.Measure{Objects: objects}},
			Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: objects}}},
		}
	}
	return figures
}

// methods are paths, each registered by method.
func methods(method RegistrationMethod, paths ...string) map[string]RegistrationMethod {
	methods := make(map[string]RegistrationMethod, len(paths))
	for _, path := range paths {
		methods[path] = method
	}
	return methods
}

// The rule registers every folder found that is not registered, but one
// no path can name; removes an automatic registration of fewer than half
// the threshold, none when it is gone; and keeps one of at least half,
// every manual one, and every one registered as a parent.
func TestPlanAutomatic(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	source := FiguresSource{
		Paths:     []string{"", "manual/", "kept/", "half/", "under/", "gone/", "big/", "parent/"},
		Automatic: methods(RegisteredByObjectCount, "kept/", "half/", "under/", "gone/", "big/"),
	}
	source.Automatic["parent/"] = RegisteredAsParent
	figures := subtreeFigures(
		map[string]int64{"": 900, "manual/": 1, "kept/": 70, "half/": 50, "under/": 49, "gone/": 0, "big/": 300, "parent/": 1},
		map[string]int64{"big/": 300, "big/new/": 120, "new/": 100, "manual/x/": 100, "bad/\xff/": 100},
	)

	plan := planAutomatic(id, source, figures, FiguresOptions{RegisterMinObjects: 100}, false)
	if !maps.Equal(plan.register, methods(RegisteredByObjectCount, "big/new/", "manual/x/", "new/")) || !slices.Equal(plan.unregister, []string{"gone/", "under/"}) || len(plan.remethod) != 0 {
		t.Errorf("register %q, unregister %q, remethod %q", plan.register, plan.unregister, plan.remethod)
	}
	if !slices.Equal(plan.Registered, []string{"big/new/", "manual/x/", "new/"}) || !slices.Equal(plan.Removed, plan.unregister) || plan.Kept != 4 || plan.Unnamed != 1 {
		t.Errorf("plan = %+v", plan.AutomaticRegistrations)
	}
	want := []string{"", "manual/", "kept/", "half/", "big/", "parent/", "big/new/", "manual/x/", "new/"}
	if !slices.Equal(plan.paths, want) {
		t.Errorf("paths = %q, want %q", plan.paths, want)
	}
}

// With both rules a registration either rule keeps stays, by object count
// where both keep it: one registered as a parent that the count now finds
// moves to it, and one by object count that holds too few but lies above
// a manual registration becomes a parent. One neither keeps goes.
func TestPlanAutomaticMovesBetweenRules(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	source := FiguresSource{
		Paths:     []string{"", "a/", "a/b/", "a/b/c/", "lone/", "few/"},
		Automatic: map[string]RegistrationMethod{"a/": RegisteredAsParent, "a/b/": RegisteredByObjectCount, "lone/": RegisteredAsParent, "few/": RegisteredByObjectCount},
	}
	figures := subtreeFigures(
		map[string]int64{"": 900, "a/": 300, "a/b/": 10, "a/b/c/": 10, "lone/": 0, "few/": 1},
		map[string]int64{"a/": 300},
	)

	plan := planAutomatic(id, source, figures, FiguresOptions{RegisterMinObjects: 100, RegisterParents: true}, false)
	if len(plan.register) != 0 || !slices.Equal(plan.unregister, []string{"few/", "lone/"}) {
		t.Errorf("register %q, unregister %q", plan.register, plan.unregister)
	}
	if want := map[string]RegistrationMethod{"a/": RegisteredByObjectCount, "a/b/": RegisteredAsParent}; !maps.Equal(plan.remethod, want) {
		t.Errorf("remethod %q, want %q", plan.remethod, want)
	}
	if !slices.Equal(plan.Removed, plan.unregister) || plan.Kept != 2 {
		t.Errorf("plan = %+v", plan.AutomaticRegistrations)
	}
}

// automaticRepository is figuresRepository that keeps what it was asked
// to publish, and answers with the automatic registrations it leaves.
type automaticRepository struct {
	figuresRepository
	publications []FiguresPublication
}

func (repository *automaticRepository) PublishFigures(_ context.Context, publication FiguresPublication) (int, error) {
	repository.publications = append(repository.publications, publication)
	return len(repository.source.Automatic) - len(publication.Unregister) + len(publication.Register), repository.published
}

// automaticListing answers each read with the next of reads, or fails
// the read numbered failAt, from 1.
type automaticListing struct {
	FiguresCounter
	reads    []usage.Figures
	requests []usage.FiguresRequest
	failAt   int
}

func (listing *automaticListing) ReadFigures(_ context.Context, _ extid.StorageID, _ FiguresSource, request usage.FiguresRequest) (usage.Figures, error) {
	listing.requests = append(listing.requests, request)
	if len(listing.requests) == listing.failAt {
		return usage.Figures{}, context.Canceled
	}
	return listing.reads[len(listing.requests)-1], nil
}

func (*automaticListing) ReadFiguresWindows(context.Context, extid.StorageID, FiguresSource, map[string]observation.Kind, *time.Time, *time.Time) (map[string]ObservationWindow, error) {
	return nil, nil
}

func automaticService(t *testing.T, failAt int) (*Service, *automaticRepository, *automaticListing, extid.StorageID) {
	t.Helper()
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{3}
	source := FiguresSource{
		Handle:    InventoryHandleRecord{InventoryID: &inventory, Location: "/listings/a", ManifestSHA256: "m"},
		Coverage:  InventoryCoverageFull,
		Paths:     []string{"", "old/"},
		Automatic: methods(RegisteredByObjectCount, "old/"),
	}
	read := subtreeFigures(map[string]int64{"": 300, "old/": 10, "new/": 200}, map[string]int64{"new/": 200})
	repository := &automaticRepository{figuresRepository: figuresRepository{source: source}}
	listing := &automaticListing{reads: []usage.Figures{read}, failAt: failAt}
	return newTestService(repository, Machine{}, Readers{Figures: listing}, nil, nil), repository, listing, id
}

// A build that changes the registered paths finds the folders in its one
// read, as paths of its figures, folds the figures of those it
// unregisters into the paths above them, and publishes them with the
// registrations; one that fails or is canceled publishes nothing, and so
// registers nothing.
func TestAnalyzeInventoryRegistersInOneRead(t *testing.T) {
	service, repository, listing, id := automaticService(t, 0)
	build, err := service.AnalyzeInventory(t.Context(), id, FiguresOptions{RegisterMinObjects: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.requests) != 1 || listing.requests[0].FolderMinimum != 100 || !slices.Equal(listing.requests[0].Paths, []string{"", "old/"}) {
		t.Fatalf("requests = %+v", listing.requests)
	}
	published := repository.publications[0]
	paths := published.Figures.Paths
	if len(repository.publications) != 1 || !maps.Equal(published.Register, methods(RegisteredByObjectCount, "new/")) || !slices.Equal(published.Unregister, []string{"old/"}) || paths["new/"].Profile.Total.Files != 200 {
		t.Fatalf("published %+v", repository.publications)
	}
	if _, kept := paths["old/"]; kept || paths[""].Own.Objects != 310 {
		t.Errorf("old/ kept %t, the root owns %d; want old/'s 10 objects folded into the root's 300", kept, paths[""].Own.Objects)
	}
	if automatic := build.Automatic; automatic == nil || !reflect.DeepEqual(*automatic, AutomaticRegistrations{MinObjects: 100, Registered: []string{"new/"}, Removed: []string{"old/"}}) || build.Paths != 2 {
		t.Errorf("build = %+v, automatic %+v", build, automatic)
	}

	service, repository, _, id = automaticService(t, 1)
	if _, err := service.AnalyzeInventory(t.Context(), id, FiguresOptions{RegisterMinObjects: 100}); err == nil || len(repository.publications) != 0 {
		t.Errorf("a failed read: %v, published %d", err, len(repository.publications))
	}
}

// A build that would leave more automatic registrations than its limit
// refuses after its first read, and publishes nothing.
func TestAnalyzeInventoryRefusesPastItsLimit(t *testing.T) {
	service, repository, listing, id := automaticService(t, 0)
	_, err := service.AnalyzeInventory(t.Context(), id, FiguresOptions{RegisterMinObjects: 5, RegisterLimit: 1})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeRegistrationLimit || refusal.Details()["automatic_path_count"] != int64(2) {
		t.Fatalf("AnalyzeInventory = %v, want REGISTRATION_LIMIT of 2", err)
	}
	if len(listing.requests) != 1 || len(repository.publications) != 0 {
		t.Errorf("%d reads, %d publications", len(listing.requests), len(repository.publications))
	}
}

// A build keeps the figures of no more folders it finds than its limit,
// and those of none it could not name; a read that found more refuses
// with how many it found, those it did not keep among them.
func TestAnalyzeInventoryRefusesFoldersItDidNotKeep(t *testing.T) {
	service, repository, listing, id := automaticService(t, 0)
	listing.reads[0].Unkept, listing.reads[0].Unnamed = 7, 2
	_, err := service.AnalyzeInventory(t.Context(), id, FiguresOptions{RegisterMinObjects: 5, RegisterLimit: 3})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeRegistrationLimit || refusal.Details()["automatic_path_count"] != int64(9) {
		t.Fatalf("AnalyzeInventory = %v, want REGISTRATION_LIMIT of 9", err)
	}
	request := listing.requests[0]
	if request.FoundLimit != 3 || request.Nameable == nil || request.Nameable("\xff/") || !request.Nameable("new/") || len(repository.publications) != 0 {
		t.Errorf("request %+v, %d publications", request, len(repository.publications))
	}
}

// On a truncated listing a build registers and unregisters nothing, and
// looks for no folders: a lower bound shows no folder smaller, nor gone.
// The figures it stores of each path are truncated too.
func TestAnalyzeInventoryRegistersNothingFromATruncatedListing(t *testing.T) {
	_, repository, listing, id := automaticService(t, 0)
	repository.source.Coverage = InventoryCoverageTruncated
	service := newTestService(repository, Machine{}, Readers{Figures: listing}, nil, nil)
	build, err := service.AnalyzeInventory(t.Context(), id, FiguresOptions{RegisterMinObjects: 100})
	if err != nil {
		t.Fatal(err)
	}
	published := repository.publications[0]
	if len(listing.requests) != 1 || listing.requests[0].FolderMinimum != 0 || len(published.Register) != 0 || len(published.Unregister) != 0 {
		t.Fatalf("requests %+v, published %+v", listing.requests, published)
	}
	if automatic := build.Automatic; automatic == nil || !reflect.DeepEqual(*automatic, AutomaticRegistrations{MinObjects: 100, Kept: 1, Truncated: true}) {
		t.Errorf("automatic = %+v", automatic)
	}
	if len(published.Read.Found) == 0 {
		t.Fatal("the build stored the figures of no path")
	}
	for path, found := range published.Read.Found {
		if found.Coverage != observation.CoverageTruncated {
			t.Errorf("stored coverage of %q = %s, want truncated", path, found.Coverage)
		}
	}
}

// The folders above manual registrations are every key prefix ending in
// "/" above each, the root and the automatic registrations' left out,
// shared ancestors once: an object's key has its folder chain.
func TestParentFolders(t *testing.T) {
	source := FiguresSource{
		Paths:     []string{"", "acct/prod/", "acct/other/x.txt", "a//b", "auto/deep/", "/lead"},
		Automatic: methods(RegisteredByObjectCount, "auto/deep/"),
	}
	got := slices.Sorted(maps.Keys(parentFolders(source)))
	if want := []string{"/", "a/", "a//", "acct/", "acct/other/"}; !slices.Equal(got, want) {
		t.Errorf("parents = %q, want %q", got, want)
	}
}

// With the rule of parents alone a build reads once, with the paths it
// leaves: the parents it registers, less the registrations as parents it
// no longer keeps, and leaves those by object count alone; with both
// rules an automatic registration either keeps stays, and the build
// still reads once.
func TestAnalyzeInventoryRegistersParents(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{3}
	source := FiguresSource{
		Handle:    InventoryHandleRecord{InventoryID: &inventory, Location: "/listings/a", ManifestSHA256: "m"},
		Coverage:  InventoryCoverageFull,
		Paths:     []string{"", "acct/", "acct/prod/a/", "acct/prod/b/", "old/", "big/"},
		Automatic: map[string]RegistrationMethod{"acct/": RegisteredAsParent, "old/": RegisteredAsParent, "big/": RegisteredByObjectCount},
	}
	run := func(options FiguresOptions, reads ...usage.Figures) (InventoryAnalysis, *automaticRepository, *automaticListing) {
		t.Helper()
		repository := &automaticRepository{figuresRepository: figuresRepository{source: source}}
		listing := &automaticListing{reads: reads}
		build, err := newTestService(repository, Machine{}, Readers{Figures: listing}, nil, nil).AnalyzeInventory(t.Context(), id, options)
		if err != nil {
			t.Fatal(err)
		}
		return build, repository, listing
	}

	parentsOnly := subtreeFigures(map[string]int64{"": 900, "acct/": 300, "acct/prod/": 300, "acct/prod/a/": 100, "acct/prod/b/": 200, "big/": 300}, nil)
	build, repository, listing := run(FiguresOptions{RegisterParents: true}, parentsOnly)
	published := repository.publications[0]
	if len(listing.requests) != 1 || listing.requests[0].FolderMinimum != 0 || !slices.Equal(slices.Sorted(slices.Values(listing.requests[0].Paths)), []string{"", "acct/", "acct/prod/", "acct/prod/a/", "acct/prod/b/", "big/"}) {
		t.Fatalf("requests = %+v", listing.requests)
	}
	if !maps.Equal(published.Register, methods(RegisteredAsParent, "acct/prod/")) || !slices.Equal(published.Unregister, []string{"old/"}) {
		t.Errorf("register %q, unregister %q", published.Register, published.Unregister)
	}
	if !reflect.DeepEqual(*build.Automatic, AutomaticRegistrations{Parents: true, Registered: []string{"acct/prod/"}, Removed: []string{"old/"}, Kept: 2}) {
		t.Errorf("automatic = %+v", *build.Automatic)
	}

	// big/ holds 300, at least half of 500; old/ 10, and no longer a
	// parent: removed.
	read := subtreeFigures(map[string]int64{"": 900, "acct/": 300, "acct/prod/": 300, "acct/prod/a/": 100, "acct/prod/b/": 200, "old/": 10, "big/": 300}, map[string]int64{})
	build, repository, listing = run(FiguresOptions{RegisterMinObjects: 500, RegisterParents: true}, read)
	published = repository.publications[0]
	if len(listing.requests) != 1 || !maps.Equal(published.Register, methods(RegisteredAsParent, "acct/prod/")) || !slices.Equal(published.Unregister, []string{"old/"}) {
		t.Errorf("%d reads, register %q, unregister %q", len(listing.requests), published.Register, published.Unregister)
	}
	if _, kept := published.Figures.Paths["old/"]; kept {
		t.Error("old/ kept its figures")
	}
	if !reflect.DeepEqual(*build.Automatic, AutomaticRegistrations{MinObjects: 500, Parents: true, Registered: []string{"acct/prod/"}, Removed: []string{"old/"}, Kept: 2}) {
		t.Errorf("automatic = %+v", *build.Automatic)
	}
}
