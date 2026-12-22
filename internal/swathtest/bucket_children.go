// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/swathsource"
)

// BucketKeyLookupCase is one answer of a provider's lookup of a key: Name
// names the case, Present is whether the key is there, Budget, when not
// zero, bounds the read, and Lookup answers.
type BucketKeyLookupCase struct {
	Name    string
	Present bool
	Budget  time.Duration
	Lookup  func(context.Context, []byte) (listing.LookupResult, error)
}

// BucketKeyLookupCases are the lookups of a key that a live read of a
// Bucket's entries meets: present, absent, failed, refused and slower than
// the read's budget.
var BucketKeyLookupCases = []BucketKeyLookupCase{
	{Name: "present", Present: true, Lookup: func(_ context.Context, key []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
	}},
	{Name: "absent", Lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupAbsent}, nil
	}},
	{Name: "failed", Lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{}, errors.New("private provider failure")
	}},
	{Name: "refused", Lookup: func(context.Context, []byte) (listing.LookupResult, error) {
		return listing.LookupResult{State: listing.LookupUnknown, Reason: listing.ErrAuth}, nil
	}},
	{Name: "expired", Budget: 200 * time.Millisecond, Lookup: func(ctx context.Context, key []byte) (listing.LookupResult, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
		}
		<-ctx.Done()
		// Even a successful answer after the deadline supplies no reason.
		return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: key, Kind: listing.KindObject}}, nil
	}},
}

// AssertBucketKeyRefusal fails the test unless err refuses the key as
// INVALID_PATH, saying whether the key is present and whether the
// inventory lacks it.
func AssertBucketKeyRefusal(t *testing.T, err error, key string, present, absentFromInventory bool) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
		t.Fatalf("refusal = %v, want INVALID_PATH", err)
	}
	details := map[string]any{"path": key}
	message := "the path is not a folder or key prefix that can be listed"
	if present {
		details["reason"] = "not_a_folder"
		message = "selected path is not a container"
	} else if absentFromInventory {
		details["reason"] = "not_in_inventory"
	}
	if !reflect.DeepEqual(failure.Details(), details) || failure.Message() != message {
		t.Errorf("refusal = %v, %q, want %v, %q", failure.Details(), failure.Message(), details, message)
	}
}

// PageLister answers Page through Answer. A test that uses it asks no other
// question but Close.
type PageLister struct {
	swathsource.Lister
	Answer func(listing.PageRequest) (listing.Page, error)
}

// Page answers request through Answer.
func (lister PageLister) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	return lister.Answer(request)
}

// Close closes nothing.
func (PageLister) Close() error {
	return nil
}

// RecordingLister pages "one" and then "two", and records each page's
// token, nil for the first.
func RecordingLister(cursors *[]*string) PageLister {
	return PageLister{Answer: func(request listing.PageRequest) (listing.Page, error) {
		if request.Token == "" {
			*cursors = append(*cursors, nil)
			return CompletedPage("inner", listing.Entry{Key: []byte("one"), Kind: listing.KindObject}), nil
		}
		token := request.Token
		*cursors = append(*cursors, &token)
		return CompletedPage("", listing.Entry{Key: []byte("two"), Kind: listing.KindObject}), nil
	}}
}

// CompletedPage is a page of entries whose next page starts at next.
func CompletedPage(next string, entries ...listing.Entry) listing.Page {
	return listing.Page{Entries: entries, Next: next}
}

// AssertBucketChildrenCode fails the test unless err is a refusal of code
// want.
func AssertBucketChildrenCode(t *testing.T, err error, want apierr.Code) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}
