// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// Two acknowledged writes of different tags to one path both survive
// (api/v1/openapi.yaml, updatePath: "two writers of different keys never
// overwrite each other"). The service's clock is read after a write has
// read the path's state and before its transaction begins; there it
// holds each write until both have arrived, so each has read a state
// without the other's tag before either is applied.
func TestConcurrentTagWritesOfOnePathBothSurvive(t *testing.T) {
	record, _, _ := inventoryInUseRecord(t, "dir")

	arrived := make(chan struct{})
	release := make(chan struct{})
	clock := func() time.Time {
		select {
		case arrived <- struct{}{}:
			<-release
		case <-release:
		}
		return time.Now()
	}
	interleaved := record
	interleaved.backend.Service = teststorage.New(record.store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, clock, nil)
	interleaved.Handler = NewAPIHandler(interleaved.backend)

	bodies := []string{`{"tags": {"owner": "dana"}}`, `{"tags": {"stage": "raw"}}`}
	statuses := make([]int, len(bodies))
	answers := make([]map[string]any, len(bodies))
	var writes sync.WaitGroup
	for i, body := range bodies {
		writes.Go(func() {
			statuses[i], answers[i] = patchPath(interleaved, "dir", body)
		})
	}

	timeout := time.After(10 * time.Second)
	for range bodies {
		select {
		case <-arrived:
		case <-timeout:
			close(release)
			writes.Wait()
			t.Fatalf("the two writes were never both held before their transactions: %v %v", statuses, answers)
		}
	}
	close(release)
	writes.Wait()

	for i, status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("updatePath %s = %d %v", bodies[i], status, answers[i])
		}
	}

	status, answer := record.Call(t, http.MethodGet, "/api/v1/storage/work/path?path=dir", "")
	if status != http.StatusOK {
		t.Fatalf("getPath = %d %v", status, answer)
	}
	tags, _ := answer["tags"].(map[string]any)
	if len(tags) != 2 || tags["owner"] != "dana" || tags["stage"] != "raw" {
		t.Fatalf("tags = %v, want owner=dana and stage=raw", answer["tags"])
	}
}

// patchPath sends one updatePath of path of work and returns its status and
// decoded answer. It reports a failure in its answer, not on a testing.T,
// since it runs outside the test's goroutine.
func patchPath(record wiredRecord, path, body string) (int, map[string]any) {
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/storage/work/path?path="+url.QueryEscape(path), strings.NewReader(body))
	request.Header.Set("Content-Type", "application/merge-patch+json")
	response := httptest.NewRecorder()
	record.Handler.ServeHTTP(response, request)

	var answer map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		return response.Code, map[string]any{"undecoded": response.Body.String()}
	}
	return response.Code, answer
}
