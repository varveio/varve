// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/fakegcsserver"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testdocker"
	"github.com/varveio/varve/internal/testtemp"
)

// TestMain makes this test binary a listing child when it is started as
// one, as an inventory's lister is (runListingChild).
func TestMain(m *testing.M) {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(runListingChild())
	}

	// Every test folder is a temporary folder, never the top of a mount:
	// tests that add Filesystems take each folder as the top of its own.
	localfs.UseMountLocator(everyFolderIsAMount)
	// Tests name Buckets at hosts that exist nowhere, such as Azure
	// storage accounts of their own: every host resolves but those of
	// .invalid, which never do.
	swathsource.UseHostLookup(fixtureHosts)
	// Fixtures serve S3 over plain HTTP; a CA bundle from the machine's
	// environment would make the SDK refuse their client.
	os.Unsetenv("AWS_CA_BUNDLE")
	testtemp.Resolve()
	if home := os.Getenv(listingHelperVariable); home != "" {
		os.Exit(carryListingUntilKilled(Home(home)))
	}

	os.Exit(responsecheck.Main(m, true))
}

// fixtureHosts answers a host of the reserved domain .invalid as one that
// does not exist, and any other with an address, asking no resolver.
func fixtureHosts(_ context.Context, host string) ([]string, error) {
	if strings.HasSuffix(host, ".invalid") {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}

	return []string{"192.0.2.1"}, nil
}

// runListingChild is the listing child, prepared and with its document
// read as swathlist.RunChild does, in the role the test's variables give,
// or, with none, as varve runs it.
func runListingChild() int {
	ctx, stop, err := swathlist.PrepareChild()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer stop()
	listing, err := swathlist.ReadListing(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	switch {
	case os.Getenv(progressListerVariable) != "":
		reportProgressAndHang(ctx, listing)
	case os.Getenv(hangingListerVariable) != "":
		hangUntilTerminated(ctx)
	case os.Getenv(deafListerVariable) != "":
		ignoreTermination()
	case os.Getenv(listThenHangVariable) != "":
		listThenHang(ctx, listing)
	case os.Getenv(stopReasonVariable) != "":
		return listAndStopAt(ctx, listing, os.Getenv(stopReasonVariable))
	case os.Getenv(recordArgumentsVariable) != "":
		return recordListing(os.Getenv(recordArgumentsVariable), listing)
	case os.Getenv(endLineVariable) != "":
		return writeEndLine(listing)
	}
	waitUntilReleased()
	return swathlist.RunListing(ctx, listing, os.Stdout, os.Stderr)
}

// writeEndLine writes endLineVariable's value as the child's one line,
// and, with endReportVariable set, that variable's value as the attempt's
// report, listing nothing.
func writeEndLine(listing swathlist.Listing) int {
	if report := os.Getenv(endReportVariable); report != "" {
		if err := os.WriteFile(listing.Report, []byte(report), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	fmt.Println(os.Getenv(endLineVariable))
	return 0
}

// everyFolderIsAMount answers a mount lookup as if each folder were the top
// of a mount.
func everyFolderIsAMount(_ context.Context, directory string) (mounts.Location, error) {
	return mounts.Location{Point: directory}, nil
}

func TestBucketInventoryAgainstFakeGCSServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	testdocker.RequireLinux(ctx, t, os.Getenv("VARVE_REQUIRE_FAKE_GCS") == "1")

	container, err := fakegcsserver.Run(ctx, fakeGCSServerImage)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start fake GCS server: %v", err)
	}
	emulatorHost, err := container.StorageURL(ctx)
	if err != nil {
		t.Fatalf("resolve fake GCS server URL: %v", err)
	}
	t.Setenv("STORAGE_EMULATOR_HOST", emulatorHost)

	provider, err := cloudstorage.NewClient(ctx)
	if err != nil {
		t.Fatalf("configure fixture GCS client: %v", err)
	}
	defer provider.Close()
	bucketName := "varve-inventory-workspace"
	if err := provider.Bucket(bucketName).Create(ctx, "", nil); err != nil {
		t.Fatalf("create fixture Bucket: %v", err)
	}
	writeGCSObject(t, ctx, provider, bucketName, "runs/a.txt", []byte("aa"))
	writeGCSObject(t, ctx, provider, bucketName, "runs/b.txt", []byte("bbb"))
	writeGCSObject(t, ctx, provider, bucketName, "top.txt", []byte("t"))

	record := openV1Record(t)
	added, err := record.addStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: newStorageSettings(apiv1.NewGCSBucket{Bucket: bucketName})})
	if err != nil {
		t.Fatal(err)
	}
	id := storageIDOf(t, added.Storage)
	started, err := record.createInventory(ctx, id.String(), apiv1.CreateInventoryRequest{})
	if err != nil || !started.Created {
		t.Fatalf("create = (%+v, %v)", started, err)
	}
	settled := record.waitInventory(t, started.Inventory.ID)
	if settled.Status != apiv1.InventoryStatusCompleted || settled.Result == nil || !settled.InUse {
		t.Fatalf("settled inventory = %+v", settled)
	}
	result := settled.Result
	if result.Coverage != apiv1.CoverageFull || result.FileCount != 3 || result.SizeBytes == nil || *result.SizeBytes != 6 {
		t.Fatalf("result = %+v", result)
	}

	files := swathlist.NewInventoryFiles(record.home.InventoriesDirectory(), id.String(), settled.ID)
	handle, attached, err := record.backend.Store.GetInventoryHandle(ctx, id)
	if err != nil || !attached || handle.Location != files.Folder() || storage.ManifestDigest(handle.ManifestSHA256) != result.ManifestDigest {
		t.Fatalf("attached handle = (%+v, %v, %v), want %s", handle, attached, err, files.Folder())
	}
	held, err := swathlist.ProbeLock(files.OwnerPath())
	if err != nil || held {
		t.Fatalf("owner lock held after settlement = (%v, %v), want free", held, err)
	}
}
