// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/cli/clicontract"
	"github.com/varveio/varve/internal/storage"
)

// TestOptionFlagsAreThoseOfStorageAdd holds the flags the browser writes in a
// command to those the command line gives the same options.
func TestOptionFlagsAreThoseOfStorageAdd(t *testing.T) {
	spec, err := clicontract.Load("../../../api/v1/cli.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{}
	for _, protocol := range storage.Protocols() {
		want[protocol.Scheme] = map[string]string{}
		for _, option := range protocol.Options {
			want[protocol.Scheme][option.Name] = storage.OptionFlagOf(protocol.Name, option.Name)
		}
	}
	if got := optionFlags(spec); !reflect.DeepEqual(got, want) {
		t.Errorf("optionFlags = %v, want %v", got, want)
	}
}
