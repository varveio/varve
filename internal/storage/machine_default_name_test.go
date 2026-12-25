// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestMachineReadGivesTheDefaultNameUntilTheMachineExists(t *testing.T) {
	ctx := context.Background()
	service := testServiceWith(t, storage.Machine{
		Locate:   everyFolderIsATop,
		Markers:  &aliasDisk{},
		Hostname: func() (string, error) { return "Dev Box.Local", nil },
	}, storage.Readers{})

	before, err := service.DefaultMachineSlug(ctx)
	if err != nil || before == nil || *before != "dev-box.local" {
		t.Fatalf("DefaultMachineSlug() before = (%v, %v), want dev-box.local", before, err)
	}

	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	after, err := service.DefaultMachineSlug(ctx)
	if err != nil || after != nil {
		t.Fatalf("DefaultMachineSlug() after = (%v, %v), want none once the machine exists", after, err)
	}
}

func TestMachineReadOmitsADefaultNameThatIsNotUsable(t *testing.T) {
	ctx := context.Background()

	unusable := machineService(t, "---")
	got, err := unusable.DefaultMachineSlug(ctx)
	if err != nil || got != nil {
		t.Fatalf("DefaultMachineSlug() for an unusable host name = (%v, %v), want none", got, err)
	}

	taken := machineService(t, "archive")
	addTestBucket(t, taken, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": "region"}})
	got, err = taken.DefaultMachineSlug(ctx)
	if err != nil || got != nil {
		t.Fatalf("DefaultMachineSlug() for a host name a Bucket holds = (%v, %v), want none", got, err)
	}
}
