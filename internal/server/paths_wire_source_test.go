// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
)

// TestInventoryObservationWithoutItsInventory reads a path whose
// observation came from an inventory the record does not link to. The
// schema admits that row and the store writes it; no v1 operation does,
// since every inventory handle it attaches carries its inventory ID.
// getPath answers INTERNAL today. Correction 13 decides the final answer.
func TestInventoryObservationWithoutItsInventory(t *testing.T) {
	ctx := t.Context()
	backend := openTestBackend(t)
	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}

	slug, region := "archive", "us-east-1"
	added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	if err != nil {
		t.Fatal(err)
	}
	id := added.ID()
	registered, err := client.RegisterPathWithResponse(ctx, "archive", apiv1.CreatePathRequest{Path: "runs/"})
	if err != nil || registered.JSON201 == nil {
		t.Fatalf("registration = %v %s", err, registered.Body)
	}

	claim, err := recordStore(t, backend).ClaimRegistrationObservation(ctx, id, "runs/", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	record := storage.ObservationRecord{
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{Count: 1, Bytes: 7, SizeBytes: new(int64(7))},
		ObservedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		Source:     storage.ObservationSourceInventory,
		Run:        strings.Repeat("a", 64),
	}
	published, err := recordStore(t, backend).PublishRegistrationObservation(ctx, id, "runs/", claim, record, false)
	if err != nil || !published {
		t.Fatalf("publish = %v, %v", published, err)
	}

	shown, err := client.GetPathWithResponse(ctx, "archive", &apiv1.GetPathParams{Path: "runs/"})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal || failure.HTTPStatus() != http.StatusInternalServerError || !strings.Contains(failure.Message(), "observation.inventory_id") {
		t.Fatalf("getPath = %v %v, want INTERNAL", shown, err)
	}
}
