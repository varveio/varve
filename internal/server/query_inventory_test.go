// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

// countedGroupReader counts the reads of an inventory for grouped figures.
// It reads no Bucket's children.
type countedGroupReader struct{ reads *int }

func (reader countedGroupReader) ListBucketChildren(context.Context, storage.BucketRecord, storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	return storage.BucketChildrenResult{}, errors.New("no Bucket is listed here")
}

func (reader countedGroupReader) ReadGroupOwn(context.Context, extid.StorageID, storage.GroupInventory) (map[string]*storage.GroupOwn, error) {
	*reader.reads++
	return map[string]*storage.GroupOwn{}, nil
}

// TestItemsReadNoInventory asks for the matching paths, in every order,
// by a tag and with the attribute keys, of a record with an inventory in
// use, and finds that none of those reads reads the inventory: only groups
// and a summary of every figure do.
func TestItemsReadNoInventory(t *testing.T) {
	var reads int
	base := newTestRecord(t)
	base.backend.Service = storage.New(base.backend.Store, storage.Machine{}, storage.Readers{Buckets: countedGroupReader{reads: &reads}}, nil, nil)
	record := queryRecord{testRecord: base, handler: responsecheck.Handler(t, NewHandler(base.backend))}
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas"},"attributes":{"seed":7}`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)
	record.useInventory(t, record.id)

	for _, body := range []string{
		`{}`,
		`{"filter":{"query":"project:atlas -size:>1GiB @seed:>1 atlas"}}`,
		`{"sort":"path","direction":"desc"}`,
		`{"sort":"registered"}`,
		`{"sort":"refreshed"}`,
		`{"sort":"file_size"}`,
		`{"sort":"on_disk"}`,
		`{"sort":"size"}`,
		`{"sort":"files"}`,
		`{"sort":"modified"}`,
		`{"sort":"@seed"}`,
		`{"sort":"project","direction":"desc"}`,
		`{"include":["items","attribute_keys"]}`,
		`{"include":["attribute_keys"],"filter":{"query":"project:atlas"}}`,
	} {
		if got := record.query(t, body); got.Total == 0 {
			t.Errorf("%s matches nothing", body)
		}
		if reads != 0 {
			t.Fatalf("%s read the inventory in use", body)
		}
	}

	// A group of every figure reads it, so the reads above could have.
	record.query(t, `{"include":["groups"],"group_by":["project"]}`)
	if reads == 0 {
		t.Fatal("a group of every figure did not read the inventory in use")
	}
}
