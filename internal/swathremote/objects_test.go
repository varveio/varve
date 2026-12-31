// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathremote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/swath/objfile"
)

// fakeS3 serves one object under every key: HEAD, and ranged GETs that
// honor If-Match and versionId as S3 does.
type fakeS3 struct {
	mu      sync.Mutex
	data    []byte
	etag    string
	version string
}

func (store *fakeS3) serve(response http.ResponseWriter, request *http.Request) {
	store.mu.Lock()
	defer store.mu.Unlock()

	response.Header().Set("ETag", store.etag)
	response.Header().Set("x-amz-version-id", store.version)
	if request.Method == http.MethodHead {
		response.Header().Set("Content-Length", strconv.Itoa(len(store.data)))
		return
	}
	if match := request.Header.Get("If-Match"); match != "" && match != store.etag {
		http.Error(response, "changed", http.StatusPreconditionFailed)
		return
	}
	if version := request.URL.Query().Get("versionId"); version != "" && version != store.version {
		http.Error(response, "changed", http.StatusNotFound)
		return
	}

	var start, end int
	if _, err := fmt.Sscanf(request.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || end >= len(store.data) {
		http.Error(response, "bad range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	response.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(store.data)))
	response.Header().Set("Content-Length", strconv.Itoa(end-start+1))
	response.WriteHeader(http.StatusPartialContent)
	_, _ = response.Write(store.data[start : end+1])
}

// TestObjectSourcePinsAcrossSnapshots opens a file through the default
// credentials and the pins, reads a byte, restores the snapshot, and refuses
// a replaced object, a file the snapshot lacks, and a snapshot of another
// location.
func TestObjectSourcePinsAcrossSnapshots(t *testing.T) {
	store := &fakeS3{data: []byte("0123456789"), etag: `"first"`, version: "v1"}
	var unsigned bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unsigned && (r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "") {
			t.Error("unsigned dataset read sent credentials")
		}
		store.serve(w, r)
	}))
	defer server.Close()
	t.Setenv("AWS_ENDPOINT_URL_S3", server.URL)
	// The server is plain HTTP; a CA bundle from the environment would make the SDK refuse its client.
	t.Setenv("AWS_CA_BUNDLE", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	ctx := context.Background()

	source, err := OpenObjects(ctx, "s3://bucket/run/", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	file, err := source.Open(ctx, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 1)
	if n, err := file.ReadAt(buffer, 3); n != 1 || err != nil || buffer[0] != '3' {
		t.Fatalf("read = %d %q %v", n, buffer, err)
	}
	saved, err := source.Snapshot()
	if err != nil || strings.Contains(string(saved), "fake-secret") {
		t.Fatalf("snapshot = %s, %v", saved, err)
	}

	unsigned = true
	restored, err := OpenAnonymousObjects(ctx, "s3://bucket/run/", saved, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.Open(ctx, "manifest.json"); err != nil {
		t.Fatalf("restored open of the same version: %v", err)
	}
	if _, err := restored.Open(ctx, "data/part.parquet"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restored open of a file the snapshot lacks: %v", err)
	}
	if _, err := OpenObjects(ctx, "s3://bucket/other/", saved, nil); !errors.Is(err, objfile.ErrInvalidSnapshot) {
		t.Fatalf("snapshot of another location: %v", err)
	}

	store.mu.Lock()
	store.etag, store.version = `"second"`, "v2"
	store.mu.Unlock()
	if _, err := restored.Open(ctx, "manifest.json"); !errors.Is(err, objfile.ErrObjectChanged) {
		t.Fatalf("restored open of a replaced object: %v", err)
	}

	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Open(ctx, "manifest.json"); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("open after close: %v", err)
	}
}

func TestValidateLocation(t *testing.T) {
	for _, location := range []string{"s3://bucket/", "gs://bucket/a/b", "az://account/container/"} {
		if err := ValidateLocation(location); err != nil {
			t.Fatalf("%q: %v", location, err)
		}
	}
	for _, location := range []string{"root/", "https://bucket/root/", "az://account/", "s3://bucket/root/?x=1", "s3://bucket/a/../"} {
		if err := ValidateLocation(location); err == nil {
			t.Fatalf("invalid location accepted: %q", location)
		}
	}
}

func TestOpenObjectsFromPinsAndCloses(t *testing.T) {
	store := &fakeS3{data: []byte("0123456789"), etag: `"v1"`, version: "v1"}
	server := httptest.NewServer(http.HandlerFunc(store.serve))
	defer server.Close()
	t.Setenv("AWS_ENDPOINT_URL_S3", server.URL)
	t.Setenv("AWS_CA_BUNDLE", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	if _, err := OpenObjectsFrom(nil, "s3://bucket/run/", nil, nil, nil); err == nil {
		t.Fatal("OpenObjectsFrom(nil) = nil, want error")
	}

	ctx := t.Context()
	base, err := OpenObjects(ctx, "s3://bucket/run/", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()

	var closed int
	wrapped, err := OpenObjectsFrom(base.pinned, "s3://bucket/run/", func() error {
		closed++
		return nil
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	file, err := wrapped.Open(ctx, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 10)
	if n, err := file.ReadAt(buf, 0); n != 10 || err != nil || string(buf) != "0123456789" {
		t.Fatalf("ReadAt = %d %q %v", n, buf, err)
	}
	snap, err := wrapped.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := wrapped.Close(); err != nil {
		t.Fatal(err)
	}
	if err := wrapped.Close(); err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("closeStore called %d times, want 1", closed)
	}

	restored, err := OpenObjectsFrom(base.pinned, "s3://bucket/run/", nil, snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	rfile, err := restored.Open(ctx, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	buf2 := make([]byte, 10)
	if n, err := rfile.ReadAt(buf2, 0); n != 10 || err != nil || string(buf2) != "0123456789" {
		t.Fatalf("restored ReadAt = %d %q %v", n, buf2, err)
	}
	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}
}
