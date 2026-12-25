// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestCheckUsableGivesTheReasonOfTheFirstCheckFailed refuses putting an
// inventory in use with INVENTORY_NOT_USABLE and the reason of the first
// check it fails. The contract orders two of them (StoragePatch.md,
// inventory_id): another storage's (other_storage) before not completed
// (not_completed). Between them, a managed listing of one prefix is
// refused with the reason scoped: that is current behavior, not the
// contract's, which lists scoped only under INVALID_INVENTORY. An
// inventory that passes every check is accepted.
func TestCheckUsableGivesTheReasonOfTheFirstCheckFailed(t *testing.T) {
	work := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	other := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}}
	prefix := "runs/"
	completed := &storage.InventoryResult{Coverage: storage.InventoryCoverageFull}

	for _, test := range []struct {
		name      string
		inventory storage.InventoryRecord
		reason    string
	}{
		{"usable", storage.InventoryRecord{StorageID: work, Ownership: storage.InventoryManaged, Status: storage.InventoryCompleted, Result: completed}, ""},
		{"imported of one prefix", storage.InventoryRecord{StorageID: work, Origin: storage.OriginImported, ScopePrefix: &prefix, Status: storage.InventoryCompleted, Result: completed}, ""},
		{"another storage's", storage.InventoryRecord{StorageID: other, Ownership: storage.InventoryManaged, Status: storage.InventoryCompleted, Result: completed}, "other_storage"},
		{"another storage's, not completed", storage.InventoryRecord{StorageID: other, Ownership: storage.InventoryManaged, Status: storage.InventoryFailed}, "other_storage"},
		{"not completed", storage.InventoryRecord{StorageID: work, Ownership: storage.InventoryManaged, Status: storage.InventoryFailed}, "not_completed"},
		// Current behavior that the contract does not state.
		{"managed of one prefix", storage.InventoryRecord{StorageID: work, Ownership: storage.InventoryManaged, ScopePrefix: &prefix, Status: storage.InventoryCompleted, Result: completed}, "scoped"},
		{"another storage's, managed of one prefix", storage.InventoryRecord{StorageID: other, Ownership: storage.InventoryManaged, ScopePrefix: &prefix, Status: storage.InventoryCompleted, Result: completed}, "other_storage"},
		{"managed of one prefix, not completed", storage.InventoryRecord{StorageID: work, Ownership: storage.InventoryManaged, ScopePrefix: &prefix, Status: storage.InventoryFailed}, "scoped"},
	} {
		err := storage.CheckUsable(work, test.inventory)
		refusal, refused := storage.UseRefusal(err)
		if test.reason == "" {
			if err != nil {
				t.Errorf("%s: %v, want it usable", test.name, err)
			}
			continue
		}
		if !refused || refusal.Details["reason"] != test.reason {
			t.Errorf("%s: %v, want INVENTORY_NOT_USABLE with the reason %s", test.name, err, test.reason)
		}
	}
}

// cancelingResolver is a listing whose read is canceled: it cancels and
// fails as an open of a listing that stopped does.
type cancelingResolver struct {
	inventoryStubResolver
	cancel context.CancelFunc
}

func (resolver cancelingResolver) ResolveInventory(context.Context, extid.StorageID, storage.RefreshBinding, storage.InventoryHandleRecord) (observation.MultiSource, error) {
	resolver.cancel()
	return nil, errors.New("the listing read stopped")
}

// TestCanceledInventoryUseIsNotARefusal cancels putting an inventory in
// use while its listing is read: the answer is the cancellation, not
// INVENTORY_NOT_USABLE, which an automatic use would record on the
// inventory.
func TestCanceledInventoryUseIsNotARefusal(t *testing.T) {
	fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{})
	listed := fixture.now.Add(-time.Hour)
	inventoryID := extid.Payload{1}
	row := storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  fixture.id,
		Location:   "/listings/whole",
		ImportedAt: listed,
		Result:     storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &listed, ListingFinishedAt: listed, ManifestSHA256: strings.Repeat("c", 64)},
	}
	if _, _, err := fixture.store.InsertExternalInventory(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	record, err := fixture.store.GetInventoryRecord(t.Context(), inventoryID)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = fixture.refresher(cancelingResolver{cancel: cancel}).PrepareInventoryUse(ctx, storage.UsableInventory{Record: record}, row.Location)
	if _, refused := storage.UseRefusal(err); refused || !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled inventory use = %v, want it canceled", err)
	}
}

// TestUseNotFinishedNeedsItsReason asks an inventory with no use error, and
// a use error with no details.
func TestUseNotFinishedNeedsItsReason(t *testing.T) {
	for _, useError := range []*storage.InventoryError{nil, {}} {
		if useError.UseNotFinished() {
			t.Errorf("UseNotFinished of %+v = true, want false", useError)
		}
	}
}

func TestKeepWholeInUse(t *testing.T) {
	for _, test := range []struct {
		name  string
		scope storage.InventoryUseScope
		want  bool
	}{
		{"automatic prefix over whole", storage.InventoryUseScope{Automatic: true, CandidateScoped: true, HasInUse: true, InUseScoped: false}, true},
		{"manual prefix over whole", storage.InventoryUseScope{Automatic: false, CandidateScoped: true, HasInUse: true, InUseScoped: false}, false},
		{"automatic whole over whole", storage.InventoryUseScope{Automatic: true, CandidateScoped: false, HasInUse: true, InUseScoped: false}, false},
		{"automatic prefix with none in use", storage.InventoryUseScope{Automatic: true, CandidateScoped: true, HasInUse: false, InUseScoped: false}, false},
		{"automatic prefix over prefix", storage.InventoryUseScope{Automatic: true, CandidateScoped: true, HasInUse: true, InUseScoped: true}, false},
	} {
		if got := storage.KeepWholeInUse(test.scope); got != test.want {
			t.Errorf("%s: KeepWholeInUse(%+v) = %t, want %t", test.name, test.scope, got, test.want)
		}
	}
}

func TestCheckPreparedManifest(t *testing.T) {
	first := strings.Repeat("a", 64)
	second := strings.Repeat("b", 64)
	for _, test := range []struct {
		name      string
		prepared  string
		inventory storage.InventoryRecord
		wantErr   error
	}{
		{"same manifest", first, storage.InventoryRecord{Result: &storage.InventoryResult{ManifestSHA256: first}}, nil},
		{"newer manifest", first, storage.InventoryRecord{Result: &storage.InventoryResult{ManifestSHA256: second}}, storage.ErrSelectionChanged},
		{"prepared empty against recorded", "", storage.InventoryRecord{Result: &storage.InventoryResult{ManifestSHA256: first}}, storage.ErrSelectionChanged},
		{"recorded empty against prepared", first, storage.InventoryRecord{Result: &storage.InventoryResult{ManifestSHA256: ""}}, storage.ErrSelectionChanged},
		{"nil result", first, storage.InventoryRecord{}, storage.ErrSelectionChanged},
	} {
		use := storage.InventoryUse{Handle: storage.InventoryHandleRecord{ManifestSHA256: test.prepared}}
		if err := use.CheckPreparedManifest(test.inventory); !errors.Is(err, test.wantErr) {
			t.Errorf("%s: CheckPreparedManifest = %v, want %v", test.name, err, test.wantErr)
		}
	}
}
