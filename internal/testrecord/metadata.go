// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// metadataRules are the rules of what is written on registered paths:
// direct tags, descriptions and attributes, their reads, and the pages of
// tag keys and values (storage.PathRepository and the server's tag reads).
var metadataRules = []rule{
	{"Writes", testMetadataWrites, core},
	{"RegisterInput", testRegisterInput, core},
	{"RemovalsKeepTheRegistration", testRemovalsKeepTheRegistration, core},
	{"InheritedTags", testInheritedTags, core},
	{"TagsForPaths", testTagsForPaths, core},
	{"TagPages", testTagPages, core},
	{"UsageRegistrations", testUsageRegistrations, core},
	{"Machine", testMachineMetadata, core},
	{"AttributeLimit", testAttributeLimit, core},
	{"AttributeNUL", testAttributeNUL, core},
	{"AttributeStringSets", testAttributeStringSets, core},
}

// testMetadataWrites writes and removes each kind of metadata on a
// registered path and reads what it left: each write reports whether it
// changed anything, a write of what is there already changes nothing, and
// attribute values keep their JSON type.
//
// That the path's update time moves to now with a change and stays
// without one is current behavior, not stated in the contract.
func testMetadataWrites(t *testing.T, s *suite) {
	for _, test := range []struct {
		name  string
		input storage.RegisterPathInput
		// want is the path's direct metadata after the write, from
		// description "nightly", tag team=ops and attribute size=3.
		want    func(record *storage.PathRecord, tagRecords *[]storage.TagRecord)
		changed bool
	}{
		{
			name:  "TagsAddsAndReplaces",
			input: storage.RegisterPathInput{Tags: tags("team", "data", "site", "lab")},
			want: func(_ *storage.PathRecord, tagRecords *[]storage.TagRecord) {
				*tagRecords = []storage.TagRecord{{Path: "runs", Key: "site", Value: "lab"}, {Path: "runs", Key: "team", Value: "data"}}
			},
			changed: true,
		},
		{
			name:  "TagsUnchanged",
			input: storage.RegisterPathInput{Tags: tags("team", "ops")},
			want:  func(*storage.PathRecord, *[]storage.TagRecord) {},
		},
		{
			name:    "RemoveTag",
			input:   storage.RegisterPathInput{RemoveTags: []string{"team"}, OnlyIfRegistered: true},
			want:    func(_ *storage.PathRecord, tagRecords *[]storage.TagRecord) { *tagRecords = []storage.TagRecord{} },
			changed: true,
		},
		{
			name:  "RemoveAbsentTag",
			input: storage.RegisterPathInput{RemoveTags: []string{"site"}, OnlyIfRegistered: true},
			want:  func(*storage.PathRecord, *[]storage.TagRecord) {},
		},
		{
			name:    "SetDescription",
			input:   storage.RegisterPathInput{Description: new("weekly")},
			want:    func(record *storage.PathRecord, _ *[]storage.TagRecord) { record.Description = new("weekly") },
			changed: true,
		},
		{
			name:    "SetUTF8Description",
			input:   storage.RegisterPathInput{Description: new("café 茶\uFFFD")},
			want:    func(record *storage.PathRecord, _ *[]storage.TagRecord) { record.Description = new("café 茶\uFFFD") },
			changed: true,
		},
		{
			name:  "SetSameDescription",
			input: storage.RegisterPathInput{Description: new("nightly")},
			want:  func(*storage.PathRecord, *[]storage.TagRecord) {},
		},
		{
			name:    "ClearDescription",
			input:   storage.RegisterPathInput{ClearDescription: true, OnlyIfRegistered: true},
			want:    func(record *storage.PathRecord, _ *[]storage.TagRecord) { record.Description = nil },
			changed: true,
		},
		{
			name: "AttributesMerge",
			input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{
				"owner": "ana", "kept": true, "ratio": 0.5,
			}},
			want: func(record *storage.PathRecord, _ *[]storage.TagRecord) {
				record.Attributes = map[string]storage.AttributeValue{"size": json.Number("3"), "owner": "ana", "kept": true, "ratio": json.Number("0.5")}
			},
			changed: true,
		},
		{
			name:  "SetSameAttributes",
			input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"size": 3.0}},
			want:  func(*storage.PathRecord, *[]storage.TagRecord) {},
		},
		{
			name:  "RemoveAttributes",
			input: storage.RegisterPathInput{RemoveAttributes: []string{"size", "absent"}, OnlyIfRegistered: true},
			want: func(record *storage.PathRecord, _ *[]storage.TagRecord) {
				record.Attributes = map[string]storage.AttributeValue{}
			},
			changed: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			key := r.register(id, "runs", storage.RegisterPathInput{
				Description: new("nightly"),
				Tags:        tags("team", "ops"),
				Attributes:  map[string]storage.AttributeValue{"size": 3.0},
			}, at(1)).RegistrationKey

			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: test.input}}, at(2))
			if err != nil || len(results) != 1 || results[0].MetadataChanged != test.changed {
				t.Fatalf("write = (%s, %v), want changed %t", format(results), err, test.changed)
			}

			want := storage.PathRecord{
				StorageID:          id.Owner(),
				Path:               "runs",
				RegisteredAt:       at(1),
				UpdatedAt:          at(1),
				Description:        new("nightly"),
				Attributes:         map[string]storage.AttributeValue{"size": json.Number("3")},
				RegistrationMethod: storage.RegisteredManually,
			}
			wantTags := []storage.TagRecord{{Path: "runs", Key: "team", Value: "ops"}}
			test.want(&want, &wantTags)
			if test.changed {
				want.UpdatedAt = at(2)
			}
			after := r.state(id, "runs")
			wantSame(t, "registration", after.Registration, &want)
			wantSameSet(t, "tags", after.Tags, wantTags, tagKey)
			if after.RegistrationKey != key {
				t.Errorf("key = %d after the write, want %d", after.RegistrationKey, key)
			}
		})
	}
}

// testRegisterInput applies a registration's optional metadata
// (storage.RegisterPathInput): nil members leave what is written, removals
// apply before values so a key removed and set ends set, and ClearTags and
// ClearAttributes leave every key in Varve's namespace. The tags read back
// are the path's, in no stated order.
func testRegisterInput(t *testing.T, s *suite) {
	for _, test := range []struct {
		name  string
		input storage.RegisterPathInput
		// wantDescription, wantTags and wantAttributes are what the path
		// holds after the input, from description "nightly", tags team=ops,
		// site=lab, varve.x=1, and attributes size=3, varve.y=2.
		wantDescription *string
		wantTags        map[string]string
		wantAttributes  map[string]storage.AttributeValue
	}{
		{
			name:            "Nothing",
			wantDescription: new("nightly"),
			wantTags:        tags("team", "ops", "site", "lab", "varve.x", "1"),
			wantAttributes:  map[string]storage.AttributeValue{"size": json.Number("3"), "varve.y": json.Number("2")},
		},
		{
			name:            "ClearAll",
			input:           storage.RegisterPathInput{ClearTags: true, ClearDescription: true, ClearAttributes: true},
			wantTags:        tags("varve.x", "1"),
			wantAttributes:  map[string]storage.AttributeValue{"varve.y": json.Number("2")},
			wantDescription: nil,
		},
		{
			name:            "ClearThenSet",
			input:           storage.RegisterPathInput{ClearTags: true, Tags: tags("team", "data"), ClearAttributes: true, Attributes: map[string]storage.AttributeValue{"size": 4.0}},
			wantDescription: new("nightly"),
			wantTags:        tags("team", "data", "varve.x", "1"),
			wantAttributes:  map[string]storage.AttributeValue{"size": json.Number("4"), "varve.y": json.Number("2")},
		},
		{
			name:            "RemoveThenSet",
			input:           storage.RegisterPathInput{RemoveTags: []string{"team", "site"}, Tags: tags("team", "data"), RemoveAttributes: []string{"size"}, Description: new("weekly")},
			wantDescription: new("weekly"),
			wantTags:        tags("team", "data", "varve.x", "1"),
			wantAttributes:  map[string]storage.AttributeValue{"varve.y": json.Number("2")},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			r.register(id, "runs", storage.RegisterPathInput{
				Description: new("nightly"),
				Tags:        tags("team", "ops", "site", "lab", "varve.x", "1"),
				Attributes:  map[string]storage.AttributeValue{"size": 3.0, "varve.y": 2.0},
			}, at(1))

			state := r.register(id, "runs", test.input, at(2))
			var wantTags []storage.TagRecord
			for key, value := range test.wantTags {
				wantTags = append(wantTags, storage.TagRecord{Path: "runs", Key: key, Value: value})
			}
			wantSame(t, "description", state.Registration.Description, test.wantDescription)
			wantSameSet(t, "tags", state.Tags, wantTags, tagKey)
			wantSame(t, "attributes", state.Registration.Attributes, test.wantAttributes)
			wantSame(t, "GetMetadataState", r.state(id, "runs"), state)
		})
	}
}

// testRemovalsKeepTheRegistration removes the last tag, the description
// and the last attribute of registered paths, the root among them: each
// stays registered, also one whose tag was all that was written on it.
func testRemovalsKeepTheRegistration(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	every := storage.RegisterPathInput{
		Description: new("nightly"),
		Tags:        tags("team", "ops"),
		Attributes:  map[string]storage.AttributeValue{"size": 3.0},
	}
	for _, test := range []struct {
		path  string
		input storage.RegisterPathInput
	}{
		{"", every},
		{"runs", every},
		{"tagged", storage.RegisterPathInput{Tags: tags("team", "ops")}},
	} {
		path := test.path
		r.register(id, path, test.input, at(1))
		r.register(id, path, storage.RegisterPathInput{
			RemoveTags:       []string{"team"},
			ClearDescription: true,
			RemoveAttributes: []string{"size"},
			OnlyIfRegistered: true,
		}, at(2))
		if got := r.registered(id, path); len(got) != 1 {
			t.Errorf("%q after its metadata was removed is not registered", path)
		}
	}
}

// testInheritedTags reads a path's metadata state (GetMetadataState): the
// direct tags of the path and of every path above it, registered or not,
// in no stated order, and nothing of a path beside it.
func testInheritedTags(t *testing.T, s *suite) {
	for _, test := range []struct {
		kind extid.Type
		set  map[string]map[string]string
		path string
		want []storage.TagRecord
	}{
		{
			kind: extid.Filesystem,
			set:  map[string]map[string]string{"": tags("site", "lab"), "a": tags("team", "ops", "cost", "low"), "a/b/c": tags("x", "1"), "ab": tags("y", "2")},
			path: "a/b",
			want: []storage.TagRecord{{Path: "", Key: "site", Value: "lab"}, {Path: "a", Key: "cost", Value: "low"}, {Path: "a", Key: "team", Value: "ops"}},
		},
		{
			kind: extid.Bucket,
			set:  map[string]map[string]string{"a/": tags("team", "ops"), "a": tags("x", "1"), "a/b": tags("y", "2")},
			path: "a/b",
			want: []storage.TagRecord{{Path: "a/", Key: "team", Value: "ops"}, {Path: "a/b", Key: "y", Value: "2"}},
		},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			if test.kind == extid.Bucket {
				id = r.addBucket(r.gcsBucket("lake", "lake"))
			}
			for path, set := range test.set {
				r.register(id, path, storage.RegisterPathInput{Tags: set}, at(1))
			}
			wantSameSet(t, "GetMetadataState tags", r.state(id, test.path).Tags, test.want, tagKey)
		})
	}
}

// testTagsForPaths reads the direct tags of a set of paths
// (ListTagsForPaths): of exactly the paths named, taken literally, the
// root among them and "a" apart from "a/", each once however often it is
// named, in no stated order.
func testTagsForPaths(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addBucket(r.gcsBucket("lake", "lake"))
	for path, set := range map[string]map[string]string{
		"":      tags("v", "0"),
		"a":     tags("team", "ops", "cost", "low"),
		"a/":    tags("u", "5"),
		"a/b":   tags("x", "1"),
		"a%":    tags("y", "2"),
		"a_c":   tags("z", "3"),
		"other": tags("w", "4"),
	} {
		r.register(id, path, storage.RegisterPathInput{Tags: set}, at(1))
	}

	for _, test := range []struct {
		paths []string
		want  []storage.TagRecord
	}{
		{nil, []storage.TagRecord{}},
		{[]string{"a/b", "a", "a/b"}, []storage.TagRecord{{Path: "a", Key: "cost", Value: "low"}, {Path: "a", Key: "team", Value: "ops"}, {Path: "a/b", Key: "x", Value: "1"}}},
		{[]string{"a%"}, []storage.TagRecord{{Path: "a%", Key: "y", Value: "2"}}},
		{[]string{"abc", "a_"}, []storage.TagRecord{}},
		{[]string{"", "a/"}, []storage.TagRecord{{Path: "", Key: "v", Value: "0"}, {Path: "a/", Key: "u", Value: "5"}}},
	} {
		got, err := r.store.ListTagsForPaths(r.ctx(), id.Owner(), test.paths)
		if err != nil {
			t.Fatalf("ListTagsForPaths(%q) = %v", test.paths, err)
		}
		wantSameSet(t, fmt.Sprintf("ListTagsForPaths(%q)", test.paths), got, test.want, tagKey)
	}
}

// testTagPages pages through the tag keys in use and one key's values
// (ListTagKeyPage, ListTagValuePage): in byte order, after the cursor,
// pages of at most the limit's number, as wantPage has them, the total of
// every page, a key's paths counted apart from its distinct values, and
// the tags of Varve's own paths left out when asked. Those are read twice:
// before the record has such a path (NothingOwn), and with one.
func testTagPages(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	for path, set := range map[string]map[string]string{
		"a":        tags("team", "ops", "site", "lab"),
		"b":        tags("team", "data", "Zone", "1"),
		"c":        tags("team", "Ops"),
		"d":        tags("team", "ops"),
		"home/x/y": tags("own", "1"),
	} {
		r.register(id, path, storage.RegisterPathInput{Tags: set}, at(1))
	}

	// No row carries storage.OwnContentsTag yet, so no path is Varve's own.
	t.Run("ListTagKeyPage/NothingOwn", func(t *testing.T) {
		wantNothingLeftOut(t, "ListTagKeyPage", []storage.TagKeyCount{
			{Key: "Zone", PathCount: 1, ValueCount: 1},
			{Key: "own", PathCount: 1, ValueCount: 1},
			{Key: "site", PathCount: 1, ValueCount: 1},
			{Key: "team", PathCount: 4, ValueCount: 3},
		}, func(query storage.TagListQuery) (tagPage[storage.TagKeyCount], error) {
			page, err := r.store.ListTagKeyPage(t.Context(), query)
			return tagPage[storage.TagKeyCount](page), err
		}, func(item storage.TagKeyCount) string { return item.Key })
	})
	t.Run("ListTagValuePage/NothingOwn", func(t *testing.T) {
		wantNothingLeftOut(t, "ListTagValuePage", []storage.TagValueCount{
			{Value: "Ops", PathCount: 1},
			{Value: "data", PathCount: 1},
			{Value: "ops", PathCount: 2},
		}, func(query storage.TagListQuery) (tagPage[storage.TagValueCount], error) {
			page, err := r.store.ListTagValuePage(t.Context(), "team", query)
			return tagPage[storage.TagValueCount](page), err
		}, func(item storage.TagValueCount) string { return item.Value })
	})

	// Its folder, home, is now Varve's own, and so is every path under it.
	r.register(id, "home/inventory", storage.RegisterPathInput{Tags: tags(storage.OwnContentsTag, "inventories", "team", "varve")}, at(1))

	for _, test := range []struct {
		name  string
		query storage.TagListQuery
		want  []storage.TagKeyCount
	}{
		{"Every", storage.TagListQuery{Limit: 2}, []storage.TagKeyCount{
			{Key: "Zone", PathCount: 1, ValueCount: 1},
			{Key: "own", PathCount: 1, ValueCount: 1},
			{Key: "site", PathCount: 1, ValueCount: 1},
			{Key: "team", PathCount: 5, ValueCount: 4},
			{Key: storage.OwnContentsTag, PathCount: 1, ValueCount: 1},
		}},
		{"LeaveOutOwn", storage.TagListQuery{Limit: 2, LeaveOutOwn: true}, []storage.TagKeyCount{
			{Key: "Zone", PathCount: 1, ValueCount: 1},
			{Key: "site", PathCount: 1, ValueCount: 1},
			{Key: "team", PathCount: 4, ValueCount: 3},
		}},
	} {
		query := test.query
		got := readPages(t, len(test.want), func(int) ([]storage.TagKeyCount, bool) {
			page, err := r.store.ListTagKeyPage(r.ctx(), query)
			if err != nil {
				t.Fatalf("ListTagKeyPage = %v", err)
			}
			wantPage(t, "ListTagKeyPage "+test.name, len(test.want), query.Limit, len(page.Items), page.Total, page.HasMore)
			if page.HasMore {
				query.After = new(page.Items[len(page.Items)-1].Key)
			}
			return page.Items, page.HasMore
		})
		wantSame(t, "ListTagKeyPage "+test.name, got, test.want)
	}

	for _, test := range []struct {
		name  string
		query storage.TagListQuery
		want  []storage.TagValueCount
	}{
		{"Every", storage.TagListQuery{Limit: 1}, []storage.TagValueCount{{Value: "Ops", PathCount: 1}, {Value: "data", PathCount: 1}, {Value: "ops", PathCount: 2}, {Value: "varve", PathCount: 1}}},
		{"LeaveOutOwn", storage.TagListQuery{Limit: 2, LeaveOutOwn: true}, []storage.TagValueCount{{Value: "Ops", PathCount: 1}, {Value: "data", PathCount: 1}, {Value: "ops", PathCount: 2}}},
	} {
		query := test.query
		got := readPages(t, len(test.want), func(int) ([]storage.TagValueCount, bool) {
			page, err := r.store.ListTagValuePage(r.ctx(), "team", query)
			if err != nil {
				t.Fatalf("ListTagValuePage = %v", err)
			}
			wantPage(t, "ListTagValuePage "+test.name, len(test.want), query.Limit, len(page.Items), page.Total, page.HasMore)
			if page.HasMore {
				query.After = new(page.Items[len(page.Items)-1].Value)
			}
			return page.Items, page.HasMore
		})
		wantSame(t, "ListTagValuePage "+test.name, got, test.want)
	}
	page, err := r.store.ListTagValuePage(r.ctx(), "team", storage.TagListQuery{Limit: 5, After: new("zzz")})
	if err != nil || len(page.Items) != 0 || page.HasMore || page.Total != 4 {
		t.Errorf("ListTagValuePage past the last value = (%s, %v), want no items of 4", format(page), err)
	}
}

// tagPage is a storage.TagKeyPage or a storage.TagValuePage.
type tagPage[T any] struct {
	Items   []T
	Total   int64
	HasMore bool
}

// wantNothingLeftOut pages through a tag list of a record without a path of
// Varve's own, not asked to leave out the tags of such paths and then asked
// to, each from its own last item, and fails t unless the pages of each
// together are want. The two may end their pages at different items, as
// wantPage has them. No interface states that both list the same: it is the
// plain consequence of storage.TagListQuery, whose LeaveOutOwn leaves out
// Varve's own paths and nothing else.
func wantNothingLeftOut[T any](t *testing.T, what string, want []T, read func(storage.TagListQuery) (tagPage[T], error), cursor func(T) string) {
	t.Helper()
	for _, leaveOutOwn := range []bool{false, true} {
		what := what
		if leaveOutOwn {
			what += " with LeaveOutOwn and nothing of Varve's own"
		}
		query := storage.TagListQuery{Limit: 2, LeaveOutOwn: leaveOutOwn}
		got := readPages(t, len(want), func(int) ([]T, bool) {
			page, err := read(query)
			if err != nil {
				t.Fatalf("%s = %v", what, err)
			}
			wantPage(t, what, len(want), query.Limit, len(page.Items), page.Total, page.HasMore)
			if page.HasMore {
				query.After = new(cursor(page.Items[len(page.Items)-1]))
			}
			return page.Items, page.HasMore
		})
		wantSame(t, what, got, want)
	}
}

// testUsageRegistrations reads the registered paths whose bytes begin with
// a prefix, every one for "", with their descriptions, "" for none, and
// every direct tag (ListUsageRegistrations), in no stated order: not a path
// whose bytes sort right after the prefix ("runs0/" after "runs/"), nor
// the path the prefix names without its "/" ("runs"), and none for a
// prefix no path begins with.
func testUsageRegistrations(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(id, "runs", storage.RegisterPathInput{}, at(1))
	r.register(id, "runs/", storage.RegisterPathInput{Description: new("nightly"), Tags: tags("team", "ops", "cost", "low")}, at(1))
	r.register(id, "runs/a/", storage.RegisterPathInput{}, at(1))
	r.register(id, "runsx/", storage.RegisterPathInput{Tags: tags("site", "lab")}, at(1))
	r.register(id, "runs0/", storage.RegisterPathInput{}, at(1))
	r.register(id, "logs/", storage.RegisterPathInput{}, at(1))

	for _, test := range []struct {
		prefix string
		want   []storage.Registration
	}{
		{"runs/", []storage.Registration{
			{Path: "runs/", Description: "nightly", Tags: tags("team", "ops", "cost", "low")},
			{Path: "runs/a/"},
		}},
		{"runs", []storage.Registration{
			{Path: "runs"},
			{Path: "runs/", Description: "nightly", Tags: tags("team", "ops", "cost", "low")},
			{Path: "runs/a/"},
			{Path: "runs0/"},
			{Path: "runsx/", Tags: tags("site", "lab")},
		}},
		{"", []storage.Registration{
			{Path: ""},
			{Path: "logs/"},
			{Path: "runs"},
			{Path: "runs/", Description: "nightly", Tags: tags("team", "ops", "cost", "low")},
			{Path: "runs/a/"},
			{Path: "runs0/"},
			{Path: "runsx/", Tags: tags("site", "lab")},
		}},
		{"tmp/", nil},
	} {
		got, err := r.store.ListUsageRegistrations(r.ctx(), id, test.prefix)
		if err != nil {
			t.Fatalf("ListUsageRegistrations(%q) = %v", test.prefix, err)
		}
		wantSameSet(t, fmt.Sprintf("ListUsageRegistrations(%q)", test.prefix), got, test.want, func(registration storage.Registration) string { return registration.Path })
	}
}

// testMachineMetadata reads a machine's description and tags through the
// path reads at its root, "", whose attributes are an empty object, not
// null: GetMetadataState, GetRegisteredPath and ListTagsForPaths, and the
// root is the nearest registered path above any other
// (NearestRegisteredAncestor), since a machine has no other. Each read is
// checked whatever the others answer.
func testMachineMetadata(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", nil)
	machine := extid.NewMachineID(host.ID).Owner()

	if _, err := r.store.UpdateMachine(r.ctx(), host.ID, storage.MachineUpdate{
		SetDescription: true,
		Description:    new("rack 4"),
		Tags:           map[string]*string{"team": new("ops")},
	}, at(1)); err != nil {
		t.Fatalf("UpdateMachine = %v", err)
	}
	if state, err := r.store.GetMetadataState(r.ctx(), machine, ""); err != nil || state.Registration == nil || !same(state.Registration.Description, new("rack 4")) || state.Registration.Attributes == nil || !same(state.Tags, []storage.TagRecord{{Key: "team", Value: "ops"}}) {
		t.Errorf("GetMetadataState of the machine's root = (%s, %v), want its registration with rack 4, team=ops and no attributes", format(state), err)
	}
	if root, err := r.store.GetRegisteredPath(r.ctx(), machine, ""); err != nil || root.StorageID != machine || root.Path != "" || !same(root.Description, new("rack 4")) || root.Attributes == nil || len(root.Attributes) != 0 {
		t.Errorf("GetRegisteredPath of the machine's root = (%s, %v), want it registered with rack 4 and no attributes", format(root), err)
	}
	if nearest, err := r.store.NearestRegisteredAncestor(r.ctx(), machine, "mnt/a"); err != nil || nearest != "" {
		t.Errorf("NearestRegisteredAncestor on the machine = (%q, %v), want its root", nearest, err)
	}
	if set, err := r.store.ListTagsForPaths(r.ctx(), machine, []string{"", "mnt"}); err != nil || !same(set, []storage.TagRecord{{Key: "team", Value: "ops"}}) {
		t.Errorf("ListTagsForPaths of the machine's root = (%s, %v), want team=ops", format(set), err)
	}
}

// testAttributeLimit checks the per-path 64 KiB attribute budget as well as
// the per-value limits:
//   - two writes of ~36 KiB each (18 scalar strings of 2,000 raw UTF-8 bytes)
//     pass alone and fail together past 64 KiB, keeping the first write alone;
//   - a scalar string over MaxAttributeStringBytes (2,048 B) is refused;
//   - a string-set member over MaxAttributeMemberBytes (1,024 B) is refused;
//   - a value whose raw strings fit those caps but whose canonical JSON
//     exceeds MaxAttributeValueBytes (4 KiB) is refused (tested with both a
//     5-member string set and an escaped scalar string).
func testAttributeLimit(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	value := strings.Repeat("x", 2000)
	write := func(prefix string) map[string]storage.AttributeValue {
		attributes := map[string]storage.AttributeValue{}
		for index := range 18 {
			attributes[fmt.Sprintf("%s%02d", prefix, index)] = value
		}
		return attributes
	}

	if _, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "run", Input: storage.RegisterPathInput{Attributes: write("first")}}}, at(1)); err != nil {
		t.Fatalf("ApplyRegistrationsAtomically within the limit = %v", err)
	}
	run, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), "run")
	if err != nil {
		t.Fatalf("GetRegisteredPath(run) = %v", err)
	}
	wantSame(t, "attributes of run", run.Attributes, write("first"))
	held := r.everything()
	_, err = r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "run", Input: storage.RegisterPathInput{Attributes: write("second")}}}, at(2))
	wantCode(t, "ApplyRegistrationsAtomically past 64 KiB", err, apierr.CodeInvalidRequest)

	state := r.state(id, "run")
	if state.Registration == nil {
		t.Fatalf("GetMetadataState(run) = %s, want it registered", format(state))
	}
	wantSame(t, "attributes of run", state.Registration.Attributes, write("first"))
	wantHeld(t, "after the refusal", r.everything(), held)

	for _, tc := range []struct {
		name  string
		value storage.AttributeValue
	}{
		{"ScalarOver2048RawBytes", strings.Repeat("x", storage.MaxAttributeStringBytes+1)},
		{"SetMemberOver1024RawBytes", []string{strings.Repeat("y", storage.MaxAttributeMemberBytes+1)}},
		{"StringSetOver4KiBJSON", []string{
			"a" + strings.Repeat("z", 900),
			"b" + strings.Repeat("z", 900),
			"c" + strings.Repeat("z", 900),
			"d" + strings.Repeat("z", 900),
			"e" + strings.Repeat("z", 900),
		}},
		{"EscapedScalarOver4KiBJSON", strings.Repeat(`"`, storage.MaxAttributeStringBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{
				Path:  "single",
				Input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"big": tc.value}},
			}}, at(3))
			wantCode(t, tc.name, err, apierr.CodeInvalidRequest)
		})
	}
}

// testAttributeNUL registers a path with an attribute whose string holds
// U+0000, which no attribute may (AttributeValue in the HTTP contract). The
// store refuses the write and registers nothing.
func testAttributeNUL(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	input := storage.RegisterPathInput{Tags: tags("team", "ops"), Attributes: map[string]storage.AttributeValue{"owner": "a\x00b"}}
	held := r.everything()
	results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "run", Input: input}}, at(1))
	if err == nil || len(results) != 0 {
		t.Errorf("ApplyRegistrationsAtomically = (%s, %v), want refused", format(results), err)
	}
	if got := r.registered(id, "run"); len(got) != 0 {
		t.Errorf("after the refusal, registered %q", got)
	}
	wantHeld(t, "after the refusal", r.everything(), held)
}

// testAttributeStringSets covers string-set (string[]) attribute persistence
// and mutations: sorted deduplicated storage, AddAttributes promoting a
// non-empty scalar string (while refusing "" and non-strings),
// RemoveAttributeValues preserving a 1-element set and deleting on last
// member removal, and empty-array deletion.
func testAttributeStringSets(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "run", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"formats": []string{"fastq", "bam", "bam"},
			"empty":   "",
			"scalar":  "alpha",
			"count":   7.0,
		},
	}, at(1))

	state := r.state(id, "run")
	wantSame(t, "initial attributes", state.Registration.Attributes, map[string]storage.AttributeValue{
		"formats": []string{"bam", "fastq"},
		"empty":   "",
		"scalar":  "alpha",
		"count":   json.Number("7"),
	})

	// Promote non-empty scalar string and union into existing set.
	r.register(id, "run", storage.RegisterPathInput{
		AddAttributes: map[string][]string{
			"scalar":  {"beta"},
			"formats": {"vcf", "bam"},
			"added":   {"only"},
		},
	}, at(2))
	state = r.state(id, "run")
	wantSame(t, "after AddAttributes", state.Registration.Attributes, map[string]storage.AttributeValue{
		"formats": []string{"bam", "fastq", "vcf"},
		"empty":   "",
		"scalar":  []string{"alpha", "beta"},
		"count":   json.Number("7"),
		"added":   []string{"only"},
	})

	// Removing one member of a 2-element set preserves a singleton []string;
	// removing the last member of a 1-element set deletes the key.
	r.register(id, "run", storage.RegisterPathInput{
		RemoveAttributeValues: map[string][]string{
			"scalar": {"beta"},
			"added":  {"only"},
		},
	}, at(3))
	state = r.state(id, "run")
	wantSame(t, "after RemoveAttributeValues", state.Registration.Attributes, map[string]storage.AttributeValue{
		"formats": []string{"bam", "fastq", "vcf"},
		"empty":   "",
		"scalar":  []string{"alpha"},
		"count":   json.Number("7"),
	})

	// Refusals: promoting empty-string scalar "" or numeric scalar, or removing
	// a member from a scalar string, must fail without modifying stored state.
	held := r.everything()
	for _, tc := range []struct {
		name  string
		input storage.RegisterPathInput
	}{
		{"PromoteEmptyString", storage.RegisterPathInput{AddAttributes: map[string][]string{"empty": {"x"}}}},
		{"PromoteNumber", storage.RegisterPathInput{AddAttributes: map[string][]string{"count": {"x"}}}},
		{"RemoveFromScalar", storage.RegisterPathInput{RemoveAttributeValues: map[string][]string{"empty": {"x"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "run", Input: tc.input}}, at(4))
			wantCode(t, tc.name, err, apierr.CodeInvalidRequest)
			wantHeld(t, tc.name, r.everything(), held)
		})
	}
}
