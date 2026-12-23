// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/fakegcsserver"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testdocker"
)

// TestMain makes this test binary a listing child when it is started as
// one, as an inventory's lister is (runListingChild).
func TestMain(m *testing.M) {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(runListingChild())
	}

	// Tests name Buckets at hosts that exist nowhere, such as Azure
	// storage accounts of their own, and take each folder as the top of
	// a Filesystem of its own.
	swathtest.Setup()
	if home := os.Getenv(listingHelperVariable); home != "" {
		os.Exit(carryListingUntilKilled(Home(home)))
	}

	os.Exit(responsecheck.Main(m, true))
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
	added, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: bucketName})})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, added.Storage)
	started, err := record.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{})
	if err != nil || !started.Created {
		t.Fatalf("create = (%+v, %v)", started, err)
	}
	settled := record.WaitInventory(t, started.Inventory.ID)
	if settled.Status != apiv1.InventoryStatusCompleted || settled.Result == nil || !settled.InUse {
		t.Fatalf("settled inventory = %+v", settled)
	}
	result := settled.Result
	if result.Coverage != apiv1.CoverageFull || result.FileCount != 3 || result.SizeBytes == nil || *result.SizeBytes != 6 {
		t.Fatalf("result = %+v", result)
	}

	files := swathlist.NewInventoryFiles(record.home.InventoriesDirectory(), id.String(), settled.ID)
	handle, attached, err := record.store.GetInventoryHandle(ctx, id)
	if err != nil || !attached || handle.Location != files.Folder() || storage.ManifestDigest(handle.ManifestSHA256) != result.ManifestDigest {
		t.Fatalf("attached handle = (%+v, %v, %v), want %s", handle, attached, err, files.Folder())
	}
	held, err := swathlist.ProbeLock(files.OwnerPath())
	if err != nil || held {
		t.Fatalf("owner lock held after settlement = (%v, %v), want free", held, err)
	}
}
