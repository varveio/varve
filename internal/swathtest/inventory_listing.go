// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// OpenLive opens a Bucket's live lister, as listingread.Options.OpenLive.
type OpenLive = func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)

// ChildRow is what a contents row says about the objects beneath its scope:
// its path, type, whether it is navigable, and its exact object facts.
func ChildRow(item explore.BucketChild) string {
	row := fmt.Sprintf("%s %v %v", item.Path, item.Type, item.Navigable)
	if item.ExactBytes != nil {
		row += fmt.Sprintf(" %d", *item.ExactBytes)
		if item.ExactModifiedAt != nil {
			row += " " + item.ExactModifiedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return row
}

// Deref is what value points to, nil for nil.
func Deref[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// ExpectedChildren lists the rows directly beneath scope from a dataset's
// objects, independently of the reader's delimited listing: every object
// one level down, and every deeper prefix once, an object row when an object
// has exactly its key, all in key order.
func ExpectedChildren(t *testing.T, directory, scope string) []string {
	t.Helper()
	type row struct {
		object   bool
		bytes    int64
		modified *time.Time
	}
	rows := map[string]*row{}
	var order []string
	for _, object := range Objects(t, directory) {
		key := string(object.Key)
		if !strings.HasPrefix(key, scope) || key == scope {
			continue
		}
		path, marker := key, true
		if slash := strings.IndexByte(key[len(scope):], '/'); slash >= 0 {
			path = key[:len(scope)+slash+1]
			marker = key == path
		}
		current, seen := rows[path]
		if !seen {
			current = &row{}
			rows[path] = current
			order = append(order, path)
		}
		if marker {
			current.object, current.bytes, current.modified = true, object.Size, object.Modified
		}
	}

	slices.Sort(order)
	expected := make([]string, 0, len(order))
	for _, path := range order {
		current := rows[path]
		child := explore.BucketChild{Path: path, Type: explore.EntryKindPrefix, Navigable: true}
		if current.object {
			child.Type = explore.EntryKindObject
			child.Navigable = strings.HasSuffix(path, "/")
			child.ExactBytes = &current.bytes
			child.ExactModifiedAt = current.modified
		}
		expected = append(expected, ChildRow(child))
	}
	return expected
}

// AssertRefusedHandle requires the refusal of an attached inventory, with the
// recovery.
func AssertRefusedHandle(t *testing.T, err error) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || !strings.HasSuffix(portable.Error(), "; re-attach a Swath dataset") {
		t.Fatalf("error = %v, want an INVALID_REQUEST refusal with the recovery", err)
	}
}

// AssertUnusableInventory checks that err is INVENTORY_NOT_USABLE with the
// reason unreadable, which a read of one inventory in use answers when the
// listing cannot be read.
func AssertUnusableInventory(t *testing.T, err error) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != storage.UseRefusedUnreadable {
		t.Fatalf("got %v, want INVENTORY_NOT_USABLE with reason %q", err, storage.UseRefusedUnreadable)
	}
}
