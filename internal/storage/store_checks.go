// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "errors"

// Check refuses a settlement no store may write: one with both a use and a use
// refusal, or a completed one without a result.
func (settlement ListingSettlement) Check() error {
	if settlement.Use != nil && settlement.UseRefusal != nil {
		return errors.New("inventory settlement: a use and a use refusal are both stated")
	}
	if settlement.Status == InventoryCompleted && settlement.Result == nil {
		return errors.New("inventory settlement: a completed listing has no result")
	}
	return nil
}

// Check refuses a commit no store may record: one that names its listing by both
// a commit key and a location or by neither, or a manifest digest that
// CheckManifestSHA256 refuses.
func (row PendingCommit) Check() error {
	if (row.CommitKey == "") == (row.Location == "") {
		return errors.New("inventory commit: a commit key and a location are both given, or neither is")
	}
	if row.ManifestSHA256 == "" {
		return nil
	}
	return CheckManifestSHA256(row.ManifestSHA256)
}

// Check refuses a settlement no store may write: one with both a use and a use
// refusal, or whose listing does not go with its status.
func (settlement CommitSettlement) Check() error {
	if settlement.Use != nil && settlement.UseRefusal != nil {
		return errors.New("commit settlement: a use and a use refusal are both stated")
	}
	if (settlement.Status == InventoryCompleted) != (settlement.Listing != nil) {
		return errors.New("commit settlement: a completed inventory has no listing, or another has one")
	}
	if settlement.Listing == nil {
		return nil
	}
	return settlement.Listing.Check()
}

// Check refuses an external inventory no store may record
// (CheckManifestSHA256).
func (row ExternalInventory) Check() error {
	return CheckManifestSHA256(row.Result.ManifestSHA256)
}

// CheckManifestSHA256 refuses a manifest's SHA-256 that is not 64
// lowercase hexadecimal digits, the form every store holds and looks up.
func CheckManifestSHA256(value string) error {
	if !ValidSHA256(value) {
		return errors.New("inventory: the manifest's SHA-256 is not 64 lowercase hexadecimal digits")
	}
	return nil
}
