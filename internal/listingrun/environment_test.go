// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestAnAllowedEnvironmentKeepsOnlyWhatItNames builds a child's command
// with AllowedEnvironment in a process that holds a secret of its own and
// a provider's credentials: the child gets the variable named and those an
// anonymous listing needs, and neither the secret, the credentials nor
// HOME. That swathlist starts the child in that environment alone is its
// TestAChildsCommandHasItsEnvironmentAlone and
// TestAChildGivenNoEnvironmentHasNoneOfThisProcesss.
func TestAnAllowedEnvironmentKeepsOnlyWhatItNames(t *testing.T) {
	t.Setenv("CLOUD_SERVER_CELL_DSN", "postgres://user:secret@db/cell")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("HOME", "/home/server")
	t.Setenv("TMPDIR", "/var/tmp/listings")
	t.Setenv("STORAGE_EMULATOR_HOST", "localhost:4443")

	runner := newRunner(t, Options{Program: func() (string, error) { return "/bin/server", nil }, Arguments: []string{"child"}, Environment: AllowedEnvironment("STORAGE_EMULATOR_HOST"), StopAllowance: time.Second})
	start := runner.start
	command, err := start.resolve(start.command())
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"TMPDIR=/var/tmp/listings", "STORAGE_EMULATOR_HOST=localhost:4443"} {
		if !slices.Contains(command.Env, kept) {
			t.Errorf("the child's environment %q lacks %s", command.Env, kept)
		}
	}
	for _, name := range []string{"CLOUD_SERVER_CELL_DSN", "AWS_SECRET_ACCESS_KEY", "HOME"} {
		if lookupVariable(command.Env, name) != "" {
			t.Errorf("the child's environment %q has %s", command.Env, name)
		}
	}
	if command.Path != "/bin/server" || !slices.Equal(command.Args, []string{"child"}) {
		t.Errorf("the child's command = %s %q, want /bin/server [child]", command.Path, command.Args)
	}
}

// TestAGCSListingIsSentToTheChildsEmulator builds the listing of a GCS
// Bucket: it goes to the emulator the child's environment names, and to
// Google's service when that environment names none, whatever this
// process's names.
func TestAGCSListingIsSentToTheChildsEmulator(t *testing.T) {
	t.Setenv("STORAGE_EMULATOR_HOST", "parent.invalid:4443")
	target := storage.ListingTarget{Bucket: &storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Name: "bucket"}, Anonymous: true}

	listing, err := (&listingProcess{}).listingDocument(target, 1, []string{"STORAGE_EMULATOR_HOST=child.invalid:4443"})
	if err != nil || listing.EndpointURL != "http://child.invalid:4443/storage/v1/" {
		t.Fatalf("the listing in the child's environment = %+v, %v, want the child's emulator", listing, err)
	}
	listing, err = (&listingProcess{}).listingDocument(target, 1, nil)
	if err != nil || listing.EndpointURL != "" {
		t.Fatalf("the listing in an environment with no emulator = %+v, %v, want Google's service", listing, err)
	}
}
