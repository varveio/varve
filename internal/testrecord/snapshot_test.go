// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testrecord"
)

// storeMethods are the methods of testrecord.Store by class: a write, a read
// the suite's snapshot of a record makes, or why it leaves the read out. A
// binding is made of the storage's row, a lookup reads by another name a row
// the snapshot has, and a derived read answers from values it has.
var storeMethods = map[string]string{
	"write": `AddBucket AddCloudAccount AddFilesystem AddMachine ApplyRegistrations ApplyRegistrationsAtomically
		DeleteInventory EditCloudAccount InsertExternalInventory InsertPendingInventory
		MarkInventoryStarting PublishFigures PublishInventoryVersion PublishNamedRefresh
		PublishPassedOverObservation PublishPathRefresh PublishRegistrationFigures PublishRegistrationObservation
		PutInventoryInUse RecordInventoryUseRefusal RelinkPath RemoveCloudAccount RemoveStorage
		RequestListingCancel ResumeListing SettleListing StartInventoryAttempt UnregisterPath UpdateMachine
		UpdateRecordMachine UpdateStorage`,
	"snapshot": `ActiveInventory ClaimRegistrationObservation FiguresSource GetInventoryHandle GetInventoryRecord
		GetMetadataState GetRecordMachine GetRegisteredPath GetResource InventoryInUse ListBuckets ListCloudAccounts
		ListFilesystemLocators ListFilesystems ListInventoryRecords ListMachines ListResources ListTagKeyPage
		ListTagValuePage ListingAttemptState PatternRules QueryPaths ReadStatus RegisteredPathsUnder StoredFigures
		StoredPatterns UsableInventory`,
	"binding": `InventoryAttachmentBinding InventoryListingBinding`,
	"lookup": `FindExternalInventory GetBucketByID GetBucketBySlug GetCloudAccountByID
		GetCloudAccountBySlug GetFilesystemByID GetFilesystemByLocator GetFilesystemBySlug GetMachineByID GetMachineBySlug
		RegistrationPath`,
	"derived": `ActiveManagedInventories HolderFigures LevelFigures ListPaths ListRegistrationsForPaths ListTagsForPaths
		ListUsageRegistrations NearestRegisteredAncestor RelinkSources`,
}

// TestEveryStoreMethodHasAClass fails for a method of testrecord.Store that
// storeMethods leaves out or names twice, so that a new read is added to the
// snapshot (everything) or left out for a reason. It does not see whether the
// snapshot makes the reads named.
func TestEveryStoreMethodHasAClass(t *testing.T) {
	classes := map[string]int{}
	for _, names := range storeMethods {
		for _, name := range strings.Fields(names) {
			classes[name]++
		}
	}
	store := reflect.TypeFor[testrecord.Store]()
	for i := range store.NumMethod() {
		if name := store.Method(i).Name; classes[name] != 1 {
			t.Errorf("Store.%s is in %d classes of storeMethods, want 1", name, classes[name])
		}
		delete(classes, store.Method(i).Name)
	}
	for name := range classes {
		t.Errorf("storeMethods names %s, which Store has not", name)
	}
}
