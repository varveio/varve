// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// TestInspectCanceledBindingRead inspects a Bucket's inventory whose
// stored binding cannot be read: Inspect returns the read's error.
func TestInspectCanceledBindingRead(t *testing.T) {
	home := t.TempDir()
	lister := newRunner(t, Options{Home: home, Bindings: contextBindings{}, StopAllowance: time.Second})
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	if err := os.MkdirAll(filepath.Join(home, inventoriesFolder, bucket.String()), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	inspection, err := lister.Inspect(ctx, bucket, extid.Payload{})
	if inspection != nil {
		defer inspection.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Inspect error = %v, want %v", err, context.Canceled)
	}
}

// contextBindings reads a binding as a store does whose read ends with its
// context.
type contextBindings struct{}

func (contextBindings) InventoryAttachmentBinding(ctx context.Context, _ extid.StorageID) (storage.RefreshBinding, error) {
	return storage.RefreshBinding{}, ctx.Err()
}

// TestARunnerListsInItsChildWithTheEnvironmentItIsGiven builds a runner
// from its options alone, as a host does, with this test binary as its
// child and this process's environment, and lists a folder of one file: the
// child lists it into the inventory's folder under the home, the attempt
// has completed, and the listing reads back that file, while another
// process would see the listing carried only until it is released.
func TestARunnerListsInItsChildWithTheEnvironmentItIsGiven(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := newRunner(t, Options{Home: home, Bindings: contextBindings{}, Program: os.Executable, Arguments: []string{swathlist.ChildArgument}, Environment: os.Environ, StopAllowance: time.Second})
	storageID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}

	process, err := runner.Hold(storageID, extid.Payload{})
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Run(t.Context(), storage.ListingTarget{Root: root}, 1); err != nil {
		t.Fatal(err)
	}
	if outcome := process.Outcome(1); outcome == nil || *outcome != (storage.ListingOutcome{}) {
		t.Fatalf("the attempt's outcome = %+v, want completed", outcome)
	}
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	read, err := process.ReadListing(t.Context(), binding, nil)
	if err != nil || !read.Full || read.FileCount != 1 {
		t.Fatalf("the listing = %+v, %v, want one file, full", read, err)
	}

	inspection, err := runner.Inspect(t.Context(), storageID, extid.Payload{})
	if err != nil {
		t.Fatal(err)
	}
	defer inspection.Close()
	if carried, err := inspection.Carried(); err != nil || !carried {
		t.Fatalf("a held listing carried = %t, %v, want true", carried, err)
	}
	if err := process.Release(); err != nil {
		t.Fatal(err)
	}
	if carried, err := inspection.Carried(); err != nil || carried {
		t.Fatalf("a released listing carried = %t, %v, want false", carried, err)
	}
}

// TestARunnerResolvesItsProgramForEachAttempt runs three attempts of one
// listing with a program whose first resolution fails and whose third
// fails otherwise: the first attempt is not started, with the resolver's
// error, the second resolves the program again and lists, so one failure
// disables nothing, and the third resolves it again and is not started,
// with the third error, so one success is not kept either.
func TestARunnerResolvesItsProgramForEachAttempt(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, root := t.TempDir(), t.TempDir()
	missing := &fs.PathError{Op: "readlink", Path: "/proc/self/exe", Err: fs.ErrNotExist}
	replaced := &fs.PathError{Op: "readlink", Path: "/proc/self/exe", Err: fs.ErrPermission}
	resolved := 0
	program := func() (string, error) {
		resolved++
		switch resolved {
		case 1:
			return "", fmt.Errorf("locate this executable: %w", missing)
		case 3:
			return "", fmt.Errorf("locate this executable: %w", replaced)
		}
		return executable, nil
	}
	runner := newRunner(t, Options{Home: home, Bindings: contextBindings{}, Program: program, Arguments: []string{swathlist.ChildArgument}, Environment: os.Environ, StopAllowance: time.Second})

	process, err := runner.Hold(extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, extid.Payload{})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	err = process.Run(t.Context(), storage.ListingTarget{Root: root}, 1)
	if !errors.Is(err, storage.ErrListerNotStarted) || !errors.Is(err, missing) {
		t.Fatalf("the first attempt = %v, want it not started for %v", err, missing)
	}
	if err := process.Run(t.Context(), storage.ListingTarget{Root: root}, 2); err != nil {
		t.Fatalf("the second attempt = %v, want it run", err)
	}
	if outcome := process.Outcome(2); outcome == nil || *outcome != (storage.ListingOutcome{}) {
		t.Fatalf("the second attempt's outcome = %+v, want completed", outcome)
	}
	err = process.Run(t.Context(), storage.ListingTarget{Root: root}, 3)
	if !errors.Is(err, storage.ErrListerNotStarted) || !errors.Is(err, replaced) {
		t.Fatalf("the third attempt = %v, want it not started for %v", err, replaced)
	}
	if resolved != 3 {
		t.Fatalf("the program was resolved %d times, want once for each attempt", resolved)
	}
}

// TestARunnerChecksTheHostTheChildWouldReach runs an attempt for a Bucket
// on a machine whose resolver knows no host under .invalid
// (swathtest.FixtureHosts, which TestMain installs), with a program that
// stops the attempt where its child would start: the host is checked
// where the child's environment sends the listing, the GCS emulator and
// the proxy it names, by Go's rules for the proxy variables (the
// uppercase name over the lowercase one, NO_PROXY), whatever this
// process's environment names.
func TestARunnerChecksTheHostTheChildWouldReach(t *testing.T) {
	gcs := &storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "research"}
	s3 := &storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "archive", Options: map[string]string{"region": "us-east-1", "endpoint_url": "https://objects.invalid", "path_style": "true"}}
	for _, test := range []struct {
		name        string
		parent      string
		parentProxy string
		child       []string
		bucket      *storage.BucketRefreshBinding
		unresolved  string
		twoCases    bool // it sets one name in two cases
	}{
		{name: "the child's emulator, which does not resolve", child: []string{"STORAGE_EMULATOR_HOST=child.invalid:4443"}, bucket: gcs, unresolved: "child.invalid"},
		{name: "Google's service, when only this process names an emulator", parent: "parent.invalid:4443", bucket: gcs},
		{name: "a host the child reaches through its proxy", child: []string{"HTTPS_PROXY=http://192.0.2.2:3128"}, bucket: s3},
		{name: "a host only this process reaches through a proxy", parentProxy: "http://192.0.2.2:3128", bucket: s3, unresolved: "objects.invalid"},
		{name: "a host the child's NO_PROXY sends past its proxy", child: []string{"HTTPS_PROXY=http://192.0.2.2:3128", "NO_PROXY=objects.invalid"}, bucket: s3, unresolved: "objects.invalid"},
		{name: "the child's uppercase NO_PROXY over its lowercase one", child: []string{"https_proxy=http://192.0.2.2:3128", "NO_PROXY=other.invalid", "no_proxy=objects.invalid"}, bucket: s3, twoCases: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.twoCases && runtime.GOOS == "windows" {
				t.Skip("Windows gives one variable to both cases of a name")
			}
			t.Setenv("STORAGE_EMULATOR_HOST", test.parent)
			for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
				t.Setenv(name, test.parentProxy)
			}
			stop := errors.New("the child would start here")
			program := func() (string, error) { return "", stop }
			environment := func() []string { return test.child }
			runner := newRunner(t, Options{Home: t.TempDir(), Bindings: contextBindings{}, Program: program, Environment: environment, StopAllowance: time.Second})
			process, err := runner.Hold(extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, extid.Payload{})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Release()

			err = process.Run(t.Context(), storage.ListingTarget{Bucket: test.bucket, Anonymous: true}, 1)
			if test.unresolved != "" {
				outcome := process.Outcome(1)
				if err != nil || outcome == nil || outcome.Reason != "host_not_found" || outcome.Host != test.unresolved {
					t.Fatalf("the attempt = %v with %+v, want host_not_found for %s", err, outcome, test.unresolved)
				}
				return
			}
			if !errors.Is(err, stop) {
				t.Fatalf("the attempt = %v with %+v, want it to reach its child's start", err, process.Outcome(1))
			}
		})
	}
}

// TestAListingWithoutItsSettingNamesIt starts no child for an HDFS Filesystem
// whose NameNodes the child's environment does not give, whatever this
// process's has: the attempt fails, naming the setting.
func TestAListingWithoutItsSettingNamesIt(t *testing.T) {
	t.Setenv(swathlist.HDFSNameNodesVariable, "http://127.0.0.1:9870")
	program := func() (string, error) { t.Error("a child was started"); return "", errors.New("no child") }
	environment := func() []string { return nil }
	runner := newRunner(t, Options{Home: t.TempDir(), Bindings: contextBindings{}, Program: program, Environment: environment, StopAllowance: time.Second})
	process, err := runner.Hold(extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, extid.Payload{})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()

	target := storage.ListingTarget{RemoteFilesystem: &storage.RemoteFilesystemBinding{Protocol: "hdfs", URI: "hdfs://analytics", Reader: storage.ReaderServer}}
	err = process.Run(t.Context(), target, 1)
	want := storage.ListingOutcome{Failed: true, Reason: "configuration", Setting: "VARVE_HDFS_NAMENODES"}
	if outcome := process.Outcome(1); err != nil || outcome == nil || *outcome != want {
		t.Fatalf("the attempt = %v with %+v, want %+v", err, outcome, want)
	}
}

// newRunner is New of options, which must take them.
func newRunner(t *testing.T, options Options) Runner {
	t.Helper()
	runner, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

// TestARunnerNeedsAStopAllowance builds runners with no stop allowance and
// with a negative one: New refuses both, so that no runner starts a child
// that does not follow its parent, and takes a positive one.
func TestARunnerNeedsAStopAllowance(t *testing.T) {
	for _, allowance := range []time.Duration{0, -time.Second} {
		if _, err := New(Options{Home: t.TempDir(), StopAllowance: allowance}); err == nil {
			t.Errorf("New with a stop allowance of %v = nil, want an error", allowance)
		}
	}
	if _, err := New(Options{Home: t.TempDir(), StopAllowance: time.Nanosecond}); err != nil {
		t.Errorf("New with a positive stop allowance = %v, want a runner", err)
	}
}

// TestARunnerKeepsTheArgumentsItWasGiven changes the arguments a runner was
// built with: its children start with those it was given.
func TestARunnerKeepsTheArgumentsItWasGiven(t *testing.T) {
	arguments := []string{swathlist.ChildArgument}
	runner := newRunner(t, Options{Home: t.TempDir(), Arguments: arguments, StopAllowance: time.Second})
	arguments[0] = "changed"
	if got := runner.start.command().Args; !slices.Equal(got, []string{swathlist.ChildArgument}) {
		t.Fatalf("the child's arguments = %q, want %q", got, swathlist.ChildArgument)
	}
}
