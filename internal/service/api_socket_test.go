// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// socketRecord is a home whose record holds the Filesystem work, at a
// folder holding atlas/notes.txt, with atlas registered, served by the
// v1 handler on an owner-only socket.
type socketRecord struct {
	home       Home
	root       string
	id         extid.StorageID
	socketPath string
	selected   *Server
}

func serveSocketRecord(t *testing.T) socketRecord {
	t.Helper()
	home := Home(t.TempDir())
	selected, err := OpenServer(t.Context(), home, "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Errorf("close the record: %v", err)
		}
	})

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "atlas"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "atlas", "notes.txt"), []byte("atlas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	slug := "work"
	created, err := selected.backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Resource.ID()

	socketPath := testtemp.SocketPath(t, filepath.Join("service", "varve.sock"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, socketPath, selected.Handler()) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	waitForSocket(t, socketPath)

	record := socketRecord{home: home, root: root, id: id, socketPath: socketPath, selected: selected}
	registered, err := record.v1(t).RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || registered.JSON201 == nil {
		t.Fatalf("register atlas = (%v, %v)", registered, err)
	}

	return record
}

// httpClient dials the record's socket for every request.
func (record socketRecord) httpClient(t *testing.T) *http.Client {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", record.socketPath)
	}}
	t.Cleanup(transport.CloseIdleConnections)

	return &http.Client{Transport: transport}
}

// v1 is the generated client over the socket.
func (record socketRecord) v1(t *testing.T) *apiv1.ClientWithResponses {
	t.Helper()
	v1, err := apiclient.Remote("http://varve.sock/api/v1", record.httpClient(t))
	if err != nil {
		t.Fatal(err)
	}

	return v1
}

// TestSocketServesV1 reads a registered path through the v1 route
// on the socket.
func TestSocketServesV1(t *testing.T) {
	record := serveSocketRecord(t)

	shown, err := record.v1(t).GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"})
	if err != nil {
		t.Fatal(err)
	}
	path := shown.JSON200
	if path == nil || path.Path != "atlas" || path.StorageID != record.id.String() || path.Observation == nil || path.Observation.Subtree == nil || path.Observation.Subtree.FileCount != 1 {
		t.Fatalf("GET path = %s", shown.Body)
	}

}

// TestSocketRequestIsNeverLocal serves a handler that reads the local
// mark on the socket: a request through the listener does not carry it,
// while the in-process transport's does.
func TestSocketRequestIsNeverLocal(t *testing.T) {
	marks := make(chan bool, 2)
	probe := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		marks <- apiclient.IsLocal(request.Context())
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(response, `{}`)
	})
	socketPath := testtemp.SocketPath(t, filepath.Join("service", "varve.sock"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, socketPath, probe) }()
	waitForSocket(t, socketPath)

	record := socketRecord{socketPath: socketPath}
	if _, err := record.v1(t).GetPath(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"}); err != nil {
		t.Fatal(err)
	}
	inProcess, err := apiclient.Local(probe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inProcess.GetPath(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if throughSocket, inProcess := <-marks, <-marks; throughSocket || !inProcess {
		t.Fatalf("local mark through the socket = %t, in process = %t", throughSocket, inProcess)
	}
}

// TestHEADIsRefusedByRoute covers a v1 route, which answers 405 with
// the methods it takes, and a path outside v1, which is no route.
func TestHEADIsRefusedByRoute(t *testing.T) {
	record := serveSocketRecord(t)
	handler := record.selected.Handler()

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/storage/work/path?path=atlas", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", get.Code, get.Body)
	}
	for _, want := range []struct {
		target, allow string
		status        int
		code          apiv1.ErrorCode
	}{
		{"/api/v1/storage/work/path?path=atlas", "DELETE, GET, PATCH", http.StatusMethodNotAllowed, "INVALID_REQUEST"},
		{"/api/capabilities", "", http.StatusNotFound, "NOT_FOUND"},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodHead, want.target, nil))
		body := decodeError(t, response.Code, response.Body.Bytes())
		if response.Code != want.status || body.Code != want.code || response.Header().Get("Allow") != want.allow {
			t.Fatalf("HEAD %s = %d Allow %q %s", want.target, response.Code, response.Header().Get("Allow"), response.Body)
		}
	}

	head, err := http.NewRequestWithContext(t.Context(), http.MethodHead, "http://varve.sock/api/v1/storage/work/path?path=atlas", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := record.httpClient(t).Do(head)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD through the socket = %d", response.StatusCode)
	}
}

// TestHostileSegmentsReachNoRecordOrFile sends a dot-dot or slash in a
// route's segment, and the same values as a path to read and to register,
// through the socket. Each refusal is checked for the contract's error and disclosure.
// The persistent record and folder state sampled by the test must match.
func TestHostileSegmentsReachNoRecordOrFile(t *testing.T) {
	record := serveSocketRecord(t)
	before := record.state(t)

	segments := []struct {
		route, value string
		status       int
		code         string
	}{
		// The v1 handler takes a path whose escaped form is not clean for
		// no route, and ServeMux gives a wildcard no segment that is a
		// slash alone. Any other escaped segment is a slug the record's
		// lookup finds nothing under.
		{"/api/v1/storage/%s/path?path=atlas", "%2e%2e", http.StatusNotFound, "STORAGE_NOT_FOUND"},
		{"/api/v1/storage/%s/path?path=atlas", "..%2f", http.StatusNotFound, "STORAGE_NOT_FOUND"},
		{"/api/v1/storage/%s/path?path=atlas", "%2f", http.StatusNotFound, "NOT_FOUND"},
		{"/api/v1/storage/%s/path?path=atlas", "..", http.StatusNotFound, "NOT_FOUND"},
		{"/api/v1/machines/%s", "%2e%2e", http.StatusNotFound, "MACHINE_NOT_FOUND"},
		{"/api/v1/machines/%s", "..%2f", http.StatusNotFound, "MACHINE_NOT_FOUND"},
		{"/api/v1/machines/%s", "%2f", http.StatusNotFound, "NOT_FOUND"},
		{"/api/v1/machines/%s", "..", http.StatusNotFound, "NOT_FOUND"},
	}
	for _, segment := range segments {
		target := fmt.Sprintf(segment.route, segment.value)
		status, body := record.sendRaw(t, http.MethodGet, target, "")
		expectRefusal(t, "GET "+target, status, body, segment.status, segment.code)
		for _, named := range []string{record.id.String(), "work", "notes.txt", record.root, string(record.home)} {
			if strings.Contains(string(body), named) {
				t.Errorf("GET %s names %q of the record: %s", target, named, body)
			}
		}
	}

	// storagepath.Valid refuses each for a Filesystem
	// (storagepath.ValidFilesystemBytes): a component that is empty or "..",
	// or a leading or trailing slash.
	for _, path := range []string{"..", "../", "/", "atlas/../.."} {
		status, body := record.sendRaw(t, http.MethodGet, "/api/v1/storage/work/path?path="+url.QueryEscape(path), "")
		expectRefusal(t, fmt.Sprintf("getPath %q", path), status, body, http.StatusBadRequest, "INVALID_PATH")

		request, err := json.Marshal(apiv1.CreatePathRequest{Path: path})
		if err != nil {
			t.Fatal(err)
		}
		status, body = record.sendRaw(t, http.MethodPost, "/api/v1/storage/work/paths", string(request))
		expectRefusal(t, fmt.Sprintf("createPath %q", path), status, body, http.StatusBadRequest, "INVALID_PATH")
	}

	if after := record.state(t); !slices.Equal(after, before) {
		t.Fatalf("the record or a folder changed:\nbefore %q\nafter  %q", before, after)
	}
}

// sendRaw writes one request line to the socket exactly as given, so no
// client cleans or escapes the target, and returns the status and body.
func (record socketRecord) sendRaw(t *testing.T, method, target, body string) (int, []byte) {
	t.Helper()
	connection, err := net.Dial("unix", record.socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	request := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: varve.sock\r\nConnection: close\r\n", method, target)
	if body != "" {
		request += fmt.Sprintf("Content-Type: application/json\r\nContent-Length: %d\r\n", len(body))
	}
	if _, err := io.WriteString(connection, request+"\r\n"+body); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	return response.StatusCode, data
}

// expectRefusal checks one answer is the contract's error with status and
// code.
func expectRefusal(t *testing.T, what string, status int, data []byte, wantStatus int, wantCode string) {
	t.Helper()
	body := decodeError(t, status, data)
	if status != wantStatus || string(body.Code) != wantCode {
		t.Errorf("%s = %d %s, want %d %s", what, status, data, wantStatus, wantCode)
	}
}

// decodeError reads the contract's error body.
func decodeError(t *testing.T, status int, data []byte) apiv1.ErrorBody {
	t.Helper()
	var envelope apiv1.Error
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Error.Code == "" || envelope.Error.Details == nil {
		t.Fatalf("answer %d is not the contract's error body: %s", status, data)
	}

	return envelope.Error
}

// state lists the record's storages and registered paths and the names
// in the home and under the registered folder.
func (record socketRecord) state(t *testing.T) []string {
	t.Helper()
	var state []string
	store := record.selected.backend.Store
	filesystems, err := store.ListFilesystems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, filesystem := range filesystems {
		state = append(state, fmt.Sprintf("filesystem %v", filesystem.ID))
	}
	buckets, err := store.ListBuckets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, bucket := range buckets {
		state = append(state, fmt.Sprintf("bucket %v", bucket.ID))
	}
	registrations, err := store.ListUsageRegistrations(t.Context(), record.id, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, registration := range registrations {
		state = append(state, fmt.Sprintf("registered %q", registration.Path))
	}

	for _, folder := range []string{string(record.home), record.root} {
		err := filepath.WalkDir(folder, func(name string, _ fs.DirEntry, err error) error {
			state = append(state, name)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return state
}
