// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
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
