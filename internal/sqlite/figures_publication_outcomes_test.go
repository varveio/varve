// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// A publication that registers a folder registered already, by hand or
// automatically, is refused and writes nothing: the automatic registration
// it moved to another rule and the one it removed first are as they were,
// with the figures. It names no change of the record, as its count was of
// the paths registered now.
func TestPublishFiguresRefusesToRegisterARegisteredFolder(t *testing.T) {
	for _, folder := range []string{"x/", "y/"} {
		t.Run(folder, func(t *testing.T) {
			record := newFiguresRecord(t)
			if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"w/", "y/", "z/"}, nil)); err != nil {
				t.Fatal(err)
			}
			publication := record.automaticPublication(t, nil, []string{"w/"})
			publication.Register = map[string]storage.RegistrationMethod{folder: storage.RegisteredByObjectCount}
			publication.Remethod = map[string]storage.RegistrationMethod{"z/": storage.RegisteredAsParent}
			rows := versionRecord{store: record.store}
			before, own, source := rows.state(t), record.ownTotals(t), record.source(t)

			automatic, err := record.store.PublishFigures(t.Context(), publication)
			var changed *storage.FiguresChangedError
			wantErr := fmt.Sprintf("sqlite: registering %q automatically: ", folder)
			if automatic != 0 || err == nil || !strings.HasPrefix(err.Error(), wantErr) || !strings.Contains(err.Error(), "path already registered") || errors.As(err, &changed) {
				t.Fatalf("PublishFigures = (%d, %v), want %q, already registered and no change error", automatic, err, wantErr)
			}
			if after := rows.state(t); after != before {
				t.Errorf("record after a refused publication:\n%s\nwant as before:\n%s", after, before)
			}
			wantLines(t, "own totals", record.ownTotals(t), own)
			if after := record.source(t); !after.Complete || !reflect.DeepEqual(after, source) {
				t.Errorf("source after a refused publication = %+v, want as before, %+v", after, source)
			}
		})
	}
}

// Pricing given to the other containers of an Azure storage account keeps
// their stored totals as they were counted, complete.
func TestAzurePricingCopiedToAContainerKeepsItsFigures(t *testing.T) {
	record := newFiguresRecord(t)
	container := func(value byte, name string) extid.StorageID {
		id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{value}}}
		addTestBucket(t, record.store, storage.BucketRecord{
			ID: id.Payload, Slug: name, Provider: storage.BucketProviderAzure, Namespace: "mediastore", Name: name,
			Pricing: storage.BucketPricing{Region: new("eastus"), AccountKind: new("StorageV2"), Redundancy: new("LRS")}, CreatedAt: record.listed, UpdatedAt: record.listed,
		})
		return id
	}
	videos := container(0xb2, "videos")
	docs := figuresRecord{store: record.store, id: container(0xb3, "docs"), inventory: extid.Payload{0xa3}, listed: record.listed}
	docs.register(t, "d/")
	putExternalInUse(t, docs.store, docs.id, docs.inventory, thirdManifest, docs.listed)
	if _, err := docs.store.PublishFigures(t.Context(), docs.publication(docs.source(t))); err != nil {
		t.Fatal(err)
	}
	before, err := docs.store.StoredFigures(t.Context(), docs.id, "", false)
	if err != nil || !before.Complete || len(before.Own) != 2 {
		t.Fatalf("stored figures = (%+v, %v), want them complete, of the root and d/", before, err)
	}

	_, err = record.store.UpdateStorage(t.Context(), storage.StorageRef{ID: &videos}, record.listed, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Bucket.Pricing.Redundancy = new("ZRS")
		return current, nil
	}, storage.UpdateStorageOptions{CopyAzurePricing: func(named, sibling storage.BucketRecord) (storage.BucketRecord, error) {
		sibling.Pricing.Redundancy = named.Pricing.Redundancy
		return sibling, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if resource, err := docs.store.GetResource(t.Context(), docs.id); err != nil || resource.Bucket.Pricing.Redundancy == nil || *resource.Bucket.Pricing.Redundancy != "ZRS" {
		t.Fatalf("docs = (%+v, %v), want the pricing copied", resource.Bucket, err)
	}
	if after, err := docs.store.StoredFigures(t.Context(), docs.id, "", false); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("stored figures = (%+v, %v), want as before, %+v", after, err, before)
	}
}
