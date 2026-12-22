// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"strings"
	"testing"
)

// TestContractNamesNoRemovedMember finds none of the removed filter and
// sort members of queryPaths in the contract's prose: what they meant
// is written as a query now.
func TestContractNamesNoRemovedMember(t *testing.T) {
	contract, err := os.ReadFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{"observation_status", "missing_tags", "sort_attribute"} {
		if strings.Contains(string(contract), member) {
			t.Errorf("api/v1/openapi.yaml names %s, which queryPaths no longer has", member)
		}
	}
}
