// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestNearestRegisteredChildrenLiteralAncestry(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   extid.Type
		paths  []string
		scopes map[string][]string
	}{
		{
			name:  "filesystem",
			kind:  extid.Filesystem,
			paths: []string{"a", "a-b", "a.", "a0", "ab", "a/b", "a/b/c", "a/x", "q/r/s"},
			scopes: map[string][]string{
				"":  {"a", "a-b", "a.", "a0", "ab", "q/r/s"},
				"a": {"a/b", "a/x"},
				"q": {"q/r/s"},
			},
		},
		{
			name:  "bucket",
			kind:  extid.Bucket,
			paths: []string{"a", "a/", "a-", "a0", "a/b", "a/b/", "a/b/c", "a//c", "q//r/s"},
			scopes: map[string][]string{
				"":    {"a", "a-", "a/", "a0", "q//r/s"},
				"a/":  {"a//c", "a/b", "a/b/"},
				"a":   {},
				"q//": {"q//r/s"},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, id := childrenFixture(t, test.kind, test.paths)
			for scope, want := range test.scopes {
				got, err := store.ListNearestRegisteredChildren(context.Background(), id, scope)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("scope %q = (%v, %v), want %v", scope, got, err, want)
				}
			}
		})
	}
}

func TestNearestRegisteredChildrenMatchesBruteForce(t *testing.T) {
	for _, kind := range []extid.Type{extid.Filesystem, extid.Bucket} {
		for seed := 0; seed < 3; seed++ {
			candidates := []string{""}
			frontier := []string{""}
			for depth := 0; depth < 3; depth++ {
				next := make([]string, 0)
				for _, prefix := range frontier {
					for _, char := range "ab-./0" {
						path := prefix + string(char)
						next = append(next, path)
						if kind == extid.Bucket || canonicalTestFilesystemPath(path) {
							candidates = append(candidates, path)
						}
					}
				}
				frontier = next
			}
			registered := []string{""}
			for index, path := range candidates[1:] {
				if (index+seed)%3 == 0 {
					registered = append(registered, path)
				}
			}
			store, id := childrenFixture(t, kind, registered)
			for _, scope := range candidates {
				want := nearestChildrenOracle(kind, registered, scope)
				got, err := store.ListNearestRegisteredChildren(context.Background(), id, scope)
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("kind=%v seed=%d scope=%q: (%v, %v), want %v", kind, seed, scope, got, err, want)
				}
			}
		}
	}
}

func canonicalTestFilesystemPath(path string) bool {
	for _, component := range strings.Split(path, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}

	return true
}

func nearestChildrenOracle(kind extid.Type, registered []string, scope string) []string {
	descendant := func(parent, child string) bool {
		if parent == child {
			return false
		}
		if parent == "" {
			return true
		}
		if kind == extid.Filesystem {
			return strings.HasPrefix(child, parent+"/")
		}
		return strings.HasSuffix(parent, "/") && strings.HasPrefix(child, parent)
	}

	result := make([]string, 0)
	for _, path := range registered {
		if !descendant(scope, path) {
			continue
		}
		hidden := false
		for _, intermediate := range registered {
			if descendant(scope, intermediate) && descendant(intermediate, path) {
				hidden = true
				break
			}
		}
		if !hidden {
			result = append(result, path)
		}
	}
	slices.Sort(result)

	return result
}

func childrenFixture(t testing.TB, kind extid.Type, paths []string) (*Store, extid.StorageID) {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	id := extid.StorageID{ID: extid.ID{Type: kind, Payload: extid.Payload{1}}}
	if kind == extid.Filesystem {
		disk := testtemp.NewDisk(t)
		locator := disk.Address.String()
		if _, _, err := store.CreateFilesystem(ctx, storage.FilesystemRecord{ID: id.Payload, Slug: new("work"), DeclaredLocator: locator, CurrentLocator: locator, CreatedAt: now, UpdatedAt: now}, testOwnMachine); err != nil {
			t.Fatal(err)
		}
	} else {
		addTestBucket(t, store, storage.BucketRecord{ID: id.Payload, Slug: "archive", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now})
	}
	writes := make([]storage.RegistrationWrite, len(paths))
	for index, path := range paths {
		writes[index] = storage.RegistrationWrite{Path: path}
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, now); err != nil {
		t.Fatal(err)
	}

	return store, id
}
