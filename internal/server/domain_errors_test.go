// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// A code of the domain that the contract names otherwise reaches a client
// under the contract's name, with the domain's message and details.
func TestDomainErrorRenamesAFilesystemOnAnotherMachine(t *testing.T) {
	details := map[string]any{"machine_id": "mch_d6jc2s8fctc5g3p2m7g0"}
	mapped := domainError(apierr.New(apierr.CodeFilesystemOnOtherMachine, "the Filesystem is on another machine", details), "work")

	var failure *apierr.Error
	if !errors.As(mapped, &failure) {
		t.Fatalf("mapped to %v, want an API error", mapped)
	}
	if failure.Code() != apierr.CodeOnOtherMachine || failure.Message() != "the Filesystem is on another machine" || failure.Details()["machine_id"] != details["machine_id"] {
		t.Errorf("mapped to %s %q %v, want %s with the domain's message and details", failure.Code(), failure.Message(), failure.Details(), apierr.CodeOnOtherMachine)
	}
}

// A storage or an inventory that nothing is called, given as an address, is not
// named with the credential of that address, in the message or the details.
func TestNotFoundHidesACredential(t *testing.T) {
	storageNamed := func(name string) error { return domainError(storage.ErrStorageNotFound, name) }
	for _, kind := range []struct {
		notFound          func(name string) error
		sentence, details string
	}{
		{storageNamed, "no Filesystem or Bucket is called ", "storage"},
		{inventoryNotFound, "no inventory is called ", "inventory"},
	} {
		for named, want := range map[string]string{
			"absent":                 "absent",
			"s3://lake":              "s3://lake",
			"s3://minio:SECRET@lake": "s3://[redacted]@lake",
			"s3:/minio:SECRET@lake":  "s3:/[redacted]@lake",
			"s3:minio:SECRET@lake":   "s3:[redacted]@lake",
		} {
			var failure *apierr.Error
			if err := kind.notFound(named); !errors.As(err, &failure) {
				t.Fatalf("%s: mapped to %v, want an API error", named, err)
			}
			if message := kind.sentence + `"` + want + `"`; failure.Message() != message || failure.Details()[kind.details] != want {
				t.Errorf("%s: %q %v, want %q and the %s %s", named, failure.Message(), failure.Details(), message, kind.details, want)
			}
		}
	}
}
