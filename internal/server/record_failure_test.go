// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// failingStore is the record's store, but for the reads and writes that
// fail returns a failure for: the metadata of a path, an atomic or an
// independent batch's writes, a query, and adding a cloud account. A nil
// fail, or a nil failure, leaves the call to the store.
type failingStore struct {
	*sqlite.Store
	fail func(call, path string) error
}

func (store *failingStore) failure(call, path string) error {
	if store.fail == nil {
		return nil
	}
	return store.fail(call, path)
}

func (store *failingStore) GetMetadataState(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.MetadataState, error) {
	if err := store.failure("metadata", path); err != nil {
		return storage.MetadataState{}, err
	}
	return store.Store.GetMetadataState(ctx, id, path)
}

func (store *failingStore) ApplyRegistrationsAtomically(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	for index, write := range writes {
		if err := store.failure("atomic", write.Path); err != nil {
			return nil, &storage.RegistrationWriteError{Index: index, Err: err}
		}
		// The store marks the whole transaction's failure, outside the
		// write it attributes it to.
		if store.failure("atomic_outer", write.Path) != nil {
			return nil, recordFailure(&storage.RegistrationWriteError{Index: index, Err: errors.New("connection reset by peer")})
		}
	}
	return store.Store.ApplyRegistrationsAtomically(ctx, id, writes, now)
}

// ApplyRegistrations writes each write in a transaction of its own, as the
// record's store does, but a write that fails is not written at all.
func (store *failingStore) ApplyRegistrations(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	results := make([]storage.RegistrationWriteResult, len(writes))
	for index, write := range writes {
		if failure := store.failure("independent", write.Path); failure != nil {
			results[index].Err = failure
			continue
		}
		written, err := store.Store.ApplyRegistrations(ctx, id, writes[index:index+1], now)
		if err != nil {
			return nil, err
		}
		results[index] = written[0]
	}
	return results, nil
}

func (store *failingStore) QueryPaths(ctx context.Context, request storage.PathQuery) (storage.PathQueryResult, error) {
	if err := store.failure("query", ""); err != nil {
		return storage.PathQueryResult{}, err
	}
	return store.Store.QueryPaths(ctx, request)
}

func (store *failingStore) ClaimRegistrationObservation(ctx context.Context, id extid.StorageID, path string, key storage.RegistrationKey, replace bool) (storage.FirstObservationClaim, error) {
	if err := store.failure("claim", path); err != nil {
		return storage.FirstObservationClaim{}, err
	}
	return store.Store.ClaimRegistrationObservation(ctx, id, path, key, replace)
}

func (store *failingStore) AddCloudAccount(ctx context.Context, decide func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error)) (storage.CloudAccountRecord, bool, error) {
	if err := store.failure("add_account", ""); err != nil {
		return storage.CloudAccountRecord{}, false, err
	}
	return store.Store.AddCloudAccount(ctx, decide)
}

// recordFailure is a failure of the record as a store classifies it:
// UNAVAILABLE, marked, with cause.
func recordFailure(cause error) error {
	return apierr.Wrap(apierr.CodeUnavailable, "the record's database is not reachable", nil, apierr.RecordFailure(cause))
}

// failingRecord is a test record whose store fails as fail says, served by
// a handler that logs to the returned buffer.
func failingRecord(t *testing.T, fail func(call, path string) error) (http.Handler, *bytes.Buffer) {
	t.Helper()
	record := newTestRecord(t)
	store := &failingStore{Store: record.store, fail: fail}
	record.backend.Store = store
	record.backend.Service = teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	record.backend.Observer = storage.NewRefresher(store, liveFilesystem{source: localfs.NewSource("test")}, record.backend.Service, nil)
	var log bytes.Buffer
	return NewLoggedHandler(record.backend, slog.New(slog.NewTextHandler(&log, nil))), &log
}

// wantRecordFailure checks that a request was answered UNAVAILABLE with
// the store's message, and that the handler logged one record failure.
func wantRecordFailure(t *testing.T, response *httptest.ResponseRecorder, log *bytes.Buffer) {
	t.Helper()
	var envelope apiv1.Error
	if response.Code != http.StatusServiceUnavailable || json.Unmarshal(response.Body.Bytes(), &envelope) != nil ||
		envelope.Error.Code != apiv1.ErrorCodeUNAVAILABLE || envelope.Error.Message != "the record's database is not reachable" {
		t.Fatalf("answer = %d %s", response.Code, response.Body)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("log = %q", log.String())
	}
}

func serve(t *testing.T, handler http.Handler, ctx context.Context, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

// TestARecordFailureInABatchFailsTheBatch fails the record while a batch
// checks its second item, and while an atomic batch writes it, the store
// marking the write or the whole transaction. Nothing was written, and the
// batch is answered UNAVAILABLE and logged as a record failure, not
// answered with a failed item.
func TestARecordFailureInABatchFailsTheBatch(t *testing.T) {
	for _, test := range []struct {
		name   string
		call   string
		atomic string
	}{
		{"check_atomic", "metadata", "true"},
		{"check_independent", "metadata", "false"},
		{"write_atomic", "atomic", "true"},
		{"write_atomic_outer", "atomic_outer", "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler, log := failingRecord(t, func(call, path string) error {
				if call == test.call && path == "notes" {
					return recordFailure(errors.New("connection reset by peer"))
				}
				return nil
			})
			body := `{"items":[{"path":"atlas","tags":{"team":"blue"}},{"path":"notes","tags":{"team":"blue"}}],"atomic":` + test.atomic + `}`
			wantRecordFailure(t, serve(t, handler, t.Context(), http.MethodPost, "/api/v1/storage/work/paths/batch", body), log)
		})
	}
}

// TestARecordFailureOfOneIndependentWriteFailsThatItem fails the record
// while an independent batch writes its middle item, which is not written.
// That item alone fails, UNAVAILABLE with the store's message and logged
// once as a record failure; the items around it are written in their own
// transactions and observed. The same batch again registers the middle
// item and leaves the others as they are.
func TestARecordFailureOfOneIndependentWriteFailsThatItem(t *testing.T) {
	failures := 1
	handler, log := failingRecord(t, func(call, path string) error {
		if call == "independent" && path == "notes" && failures > 0 {
			failures--
			return recordFailure(errors.New("connection reset by peer"))
		}
		return nil
	})
	body := `{"items":[{"path":"atlas","tags":{"team":"blue"},"refresh":true},{"path":"notes","tags":{"team":"blue"}},{"path":"atlas/runs","tags":{"team":"blue"},"refresh":true}]}`

	response := serve(t, handler, t.Context(), http.MethodPost, "/api/v1/storage/work/paths/batch", body)
	var first apiv1.PathBatchResult
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &first) != nil {
		t.Fatalf("batch = %d %s", response.Code, response.Body)
	}
	failed := first.Items[1]
	if failed.Status != apiv1.PathBatchItemResultStatusFailed || failed.Error == nil || failed.Error.Code != apiv1.ErrorCodeUNAVAILABLE ||
		failed.Error.Message != "the record's database is not reachable" || failed.Result != nil {
		t.Fatalf("the failed item = %+v", failed)
	}
	for _, index := range []int{0, 2} {
		item := first.Items[index]
		if item.Status != apiv1.PathBatchItemResultStatusCreated || item.Result == nil || item.Result.Registration == nil ||
			item.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || item.Result.Registration.Observation == nil {
			t.Fatalf("item %d = %s", index, response.Body)
		}
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("log = %q", log.String())
	}

	retry := serve(t, handler, t.Context(), http.MethodPost, "/api/v1/storage/work/paths/batch", body)
	var again apiv1.PathBatchResult
	if retry.Code != http.StatusOK || json.Unmarshal(retry.Body.Bytes(), &again) != nil {
		t.Fatalf("retry = %d %s", retry.Code, retry.Body)
	}
	for index, want := range []apiv1.PathBatchItemResultStatus{apiv1.PathBatchItemResultStatusUnchanged, apiv1.PathBatchItemResultStatusCreated, apiv1.PathBatchItemResultStatusUnchanged} {
		if item := again.Items[index]; item.Status != want || item.Result == nil || item.Result.Registration == nil {
			t.Fatalf("retried item %d = %s", index, retry.Body)
		}
	}
}

// TestARecordFailureOfAFirstObservationIsLogged fails the record when a
// registration's first observation claims it. The registration stands and
// the call answers it, with the refresh failed UNAVAILABLE, and the
// failure is logged once as a record failure.
func TestARecordFailureOfAFirstObservationIsLogged(t *testing.T) {
	handler, log := failingRecord(t, func(call, _ string) error {
		if call == "claim" {
			return recordFailure(errors.New("connection reset by peer"))
		}
		return nil
	})
	response := serve(t, handler, t.Context(), http.MethodPost, "/api/v1/storage/work/paths", `{"path":"atlas"}`)
	var answer apiv1.PathWriteResult
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &answer) != nil || answer.Registration == nil ||
		answer.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || answer.Refresh.Error == nil || answer.Refresh.Error.Code != apiv1.ErrorCodeUNAVAILABLE {
		t.Fatalf("register = %d %s", response.Code, response.Body)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("log = %q", log.String())
	}
}

// TestAStoresOwnTimeoutIsNotACancellation answers a query whose store
// timed out on its own, and classified that as a failure of the record,
// UNAVAILABLE while its caller waits, and CANCELED once the caller has
// gone, logging no record failure then.
func TestAStoresOwnTimeoutIsNotACancellation(t *testing.T) {
	handler, log := failingRecord(t, func(call, _ string) error {
		if call == "query" {
			return recordFailure(context.DeadlineExceeded)
		}
		return nil
	})
	wantRecordFailure(t, serve(t, handler, t.Context(), http.MethodPost, "/api/v1/paths/query", `{}`), log)

	log.Reset()
	gone, cancel := context.WithCancel(t.Context())
	handler, log = failingRecord(t, func(call, _ string) error {
		if call == "query" {
			cancel()
			return recordFailure(context.Canceled)
		}
		return nil
	})
	response := serve(t, handler, gone, http.MethodPost, "/api/v1/paths/query", `{}`)
	if response.Code != 499 || !strings.Contains(response.Body.String(), `"CANCELED"`) || log.Len() != 0 {
		t.Fatalf("answer after the caller went = %d %s, log %q", response.Code, response.Body, log.String())
	}
}

// TestAProvidersOwnTimeoutIsNotACancellation answers a read whose provider
// timed out on its own, classified as the storage unreachable over the
// network, STORAGE_UNREACHABLE while its caller waits.
func TestAProvidersOwnTimeoutIsNotACancellation(t *testing.T) {
	handler, log := failingRecord(t, func(call, _ string) error {
		if call == "query" {
			return apierr.Wrap(apierr.CodeStorageUnreachable, "the Bucket could not be reached", map[string]any{"storage_id": "bk_d6jc2s8fctc5g3p2m7g0", "reason": "network"}, context.DeadlineExceeded)
		}
		return nil
	})
	response := serve(t, handler, t.Context(), http.MethodPost, "/api/v1/paths/query", `{}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"STORAGE_UNREACHABLE"`) || log.Len() != 0 {
		t.Fatalf("answer = %d %s, log %q", response.Code, response.Body, log.String())
	}
}

// TestACanceledQueryOfTheRecordIsCanceled cancels a query before the
// record's own store reads it: the store returns the context's error, and
// the query is answered CANCELED.
func TestACanceledQueryOfTheRecordIsCanceled(t *testing.T) {
	handler, log := failingRecord(t, nil)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	response := serve(t, handler, gone, http.MethodPost, "/api/v1/paths/query", `{}`)
	if response.Code != 499 || !strings.Contains(response.Body.String(), `"CANCELED"`) || log.Len() != 0 {
		t.Fatalf("answer = %d %s, log %q", response.Code, response.Body, log.String())
	}
}
