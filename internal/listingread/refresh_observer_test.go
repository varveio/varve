// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
)

func TestRefreshObserverResolverRejectsInvalidUnsupportedAndCanceledBindings(t *testing.T) {
	locator := testtemp.NewDisk(t).Address
	resolver := newRefreshObserverResolver("test", nil, resolverOptions{})
	if _, err := resolver.Resolve(context.Background(), extid.StorageID{}, storage.RefreshBinding{}); err == nil {
		t.Fatal("zero binding resolved")
	}
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "region-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	resolver.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return nil, errors.New("secret test lister failure")
	}
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	_, err = resolver.Resolve(context.Background(), bucketID, bucket)
	assertBucketRefreshCode(t, err, apierr.CodeUnavailable)
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("Bucket observer error = %v", err)
	}
	filesystem, err := storage.NewFilesystemRefreshBinding(locator.String())
	if err != nil {
		t.Fatal(err)
	}
	filesystemID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{3}}}
	if _, err := resolver.Resolve(context.Background(), filesystemID, bucket); err == nil {
		t.Fatal("Filesystem ID resolved a Bucket binding")
	}
	if _, err := resolver.Resolve(context.Background(), bucketID, filesystem); err == nil {
		t.Fatal("Bucket ID resolved a Filesystem binding")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := resolver.Resolve(ctx, filesystemID, filesystem); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled resolve error = %v", err)
	}
}

func TestRefreshObserverResolverBindsBucketListerWithoutNetwork(t *testing.T) {
	endpoint := "http://127.0.0.1:4566"
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: endpoint, Name: "archive", Options: map[string]string{"region": "us-east-1", "endpoint_url": endpoint, "path_style": "true"}})
	if err != nil {
		t.Fatal(err)
	}
	resolver := newRefreshObserverResolver("test", nil, resolverOptions{})
	var got storage.BucketRecord
	lister := &walkLister{}
	resolver.openLive = func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		got = bucket
		return lister, nil
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{7}}}
	observer, err := resolver.Resolve(context.Background(), id, binding)
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != storage.BucketProviderS3 || got.Name != "archive" || got.Region() != "us-east-1" || got.Endpoint() != endpoint || got.Options["path_style"] != "true" {
		t.Fatalf("Bucket record = %+v", got)
	}
	if _, err := observation.ObserveMany(context.Background(), observer, observation.Target{Path: ""}, []string{""}, observation.Limits{}); err != nil {
		t.Fatal(err)
	}
	closer, ok := observer.(interface{ Close() error })
	if !ok {
		t.Fatal("Bucket observer does not close its lister")
	}
	if err := closer.Close(); err != nil || !lister.closed {
		t.Fatalf("observer close = (%v, closed=%t)", err, lister.closed)
	}
}

func TestRefreshObserverResolverReadsTheBucketThroughItsProfile(t *testing.T) {
	profile := "prod-read"
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "us-east-1", "path_style": "false", "profile": profile}})
	if err != nil {
		t.Fatal(err)
	}
	resolver := newRefreshObserverResolver("test", nil, resolverOptions{})
	var got string
	resolver.openLive = func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		got = bucket.ReadOptions()["profile"]
		return &walkLister{}, nil
	}

	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{7}}}
	if _, err := resolver.Resolve(context.Background(), id, binding); err != nil {
		t.Fatal(err)
	}
	if got != profile {
		t.Fatalf("live lister profile = %q, want %q", got, profile)
	}
}

func boolPointer(value bool) *bool {
	return &value
}

func stringPointer(value string) *string { return &value }

// TestTheReadsResolverRunsNothingBeforeTheWalk builds the resolver every
// composition builds (Reads.Resolver), with and without options, and
// binds a Filesystem with it: neither the resolver nor the observer it
// binds has a step to run before a walk, which only a test sets.
func TestTheReadsResolverRunsNothingBeforeTheWalk(t *testing.T) {
	for name, options := range map[string]Options{"no options": {}, "local only": {LocalOnly: true}} {
		reads := New(nil, options)
		t.Cleanup(func() { _ = reads.Close() })
		resolver := reads.Resolver("test").(*refreshObserverResolver)
		if resolver.liveResolver.beforeWalk != nil {
			t.Errorf("%s: the resolver has a step before the walk", name)
		}

		binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(t.TempDir()))
		if err != nil {
			t.Fatal(err)
		}
		source, err := resolver.Resolve(t.Context(), extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, binding)
		if err != nil {
			t.Fatal(err)
		}
		if observer, ok := source.(*versionObserver); !ok || observer.beforeWalk != nil {
			t.Errorf("%s: the observer bound = %T with a step before the walk %t, want a version observer with none", name, source, ok && observer.beforeWalk != nil)
		}
		if closer, ok := source.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
}
