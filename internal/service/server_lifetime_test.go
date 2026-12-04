// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// TestRunReturnsOnceTheOwnFolderRegistrationHasReturned holds the
// registration of Varve's own folders under way when serving ends: Run
// cancels it, though the server's context has not ended, and returns only
// after it has returned, so Close never closes the record under it.
func TestRunReturnsOnceTheOwnFolderRegistrationHasReturned(t *testing.T) {
	selected, err := OpenServer(t.Context(), Home(filepath.Join(t.TempDir(), "home")), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	})

	started := make(chan struct{})
	var returned atomic.Bool
	selected.registerOwnFolders = func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		returned.Store(true)
	}
	served := errors.New("served")

	err = selected.Run(t.Context(), func(context.Context, http.Handler) error {
		<-started
		return served
	})
	if !errors.Is(err, served) {
		t.Fatalf("run = %v, want what serving returned", err)
	}
	if !returned.Load() {
		t.Fatal("run returned while the registration of varve's own folders still ran")
	}
}
