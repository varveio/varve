// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"testing"
)

func TestCheckInventoryOnce(t *testing.T) {
	handle := InventoryHandleRecord{Location: "s3://listings/run/", ManifestSHA256: "a1", Snapshot: []byte("pins")}
	later := handle
	later.ManifestSHA256 = "b2"
	runs := 0
	pass := func() error { runs++; return nil }
	failure := errors.New("the manifest is gone")
	request, end := WithInventoryRequest(t.Context())
	other, endOther := WithInventoryRequest(t.Context())
	defer endOther()

	if err := CheckInventoryOnce(request, handle, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("failed check = %v", err)
	}
	for _, step := range []struct {
		name   string
		ctx    context.Context
		handle InventoryHandleRecord
		runs   int
	}{
		{"after a failed check", request, handle, 1},
		{"after a passed check", request, handle, 0},
		{"another version", request, later, 1},
		{"without credentials", context.WithValue(request, unsignedInventoryKey{}, true), handle, 1},
		{"another request", other, handle, 1},
		{"no request", t.Context(), handle, 1},
		{"no request again", t.Context(), handle, 1},
	} {
		runs = 0
		if err := CheckInventoryOnce(step.ctx, step.handle, pass); err != nil || runs != step.runs {
			t.Errorf("%s: %d checks, %v; want %d", step.name, runs, err, step.runs)
		}
	}

	end()
	for range 2 {
		runs = 0
		if err := CheckInventoryOnce(context.WithoutCancel(request), handle, pass); err != nil || runs != 1 {
			t.Errorf("after the request ended: %d checks, %v; want 1", runs, err)
		}
	}
}
