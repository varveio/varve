// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
)

// reserve asks for a drop-off of the storage and answers it.
func (record sendRecord) reserve(t testing.TB, storage, kind, origin string) map[string]any {
	t.Helper()
	status, answer := record.post(t, "/storage/"+storage+"/drop-offs", "application/json", `{"kind": "`+kind+`", "origin": "`+origin+`"}`)
	if status != http.StatusCreated {
		t.Fatalf("reserveDropOff = %d %v", status, answer)
	}
	return answer
}

// putFile sends body as file (fileAt), in the media type.
func (record sendRecord) putFile(t testing.TB, storage, file, media string, body io.Reader) (int, map[string]any) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, record.url+"/storage/"+storage+"/drop-offs/"+file, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", media)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer map[string]any
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, answer
}

// fileAt is the address of the file name in the drop-off handle, below the
// storage's drop-offs.
func fileAt(handle any, name string) string {
	return url.PathEscape(handle.(string)) + "/files?" + url.Values{"name": {name}}.Encode()
}

const octets = "application/octet-stream"

// wantFailure checks a refusal's status, code and details; its message is
// not the contract's.
func wantFailure(t *testing.T, status int, answer map[string]any, wantStatus int, wantCode string, wantDetails map[string]any) {
	t.Helper()
	code, details := refused(answer)
	if status != wantStatus || code != wantCode || len(details)+len(wantDetails) > 0 && !reflect.DeepEqual(details, wantDetails) {
		t.Fatalf("answer = %d %v, want %d %s %v", status, answer, wantStatus, wantCode, wantDetails)
	}
}

// smallDropOffs gives a record uploads of at most 10 bytes, and no other
// kind.
func smallDropOffs(backend *server.Backend) {
	backend.DropOffs = dropoff.New(dropoff.Options{
		Folder: filepath.Join(backend.Home, "drop-offs"),
		Offers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: 10}},
		Now:    time.Now,
		Over:   func(context.Context, extid.StorageID, string) (bool, error) { return false, nil },
	})
}

func TestServerListsItsDropOffs(t *testing.T) {
	record := newSendRecord(t)
	response, err := http.Get(record.url + "/record")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var answer struct {
		Server struct {
			DropOffs any `json:"drop_offs"`
		} `json:"server"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	want := []any{
		map[string]any{"kind": "upload", "max_bytes": float64(1_073_741_824)},
		map[string]any{"kind": "server_folder", "max_bytes": float64(68_719_476_736)},
	}
	if !reflect.DeepEqual(answer.Server.DropOffs, want) {
		t.Fatalf("drop_offs = %v, want %v", answer.Server.DropOffs, want)
	}
}

func TestReserveDropOffAnswers(t *testing.T) {
	record := newSendRecord(t)
	home, err := filepath.EvalSymlinks(string(record.home))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		kind, origin string
		maxBytes     float64
	}{
		{"upload", "client", 1_073_741_824},
		{"server_folder", "imported", 68_719_476_736},
	} {
		before := time.Now()
		answer := record.reserve(t, "scratch", test.kind, test.origin)
		handle, _ := answer["handle"].(string)
		putAt, _ := answer["put_at"].(string)
		expires, err := time.Parse(time.RFC3339Nano, answer["expires_at"].(string))
		if err != nil || expires.Before(before.Add(24*time.Hour-time.Second)) || expires.After(time.Now().Add(24*time.Hour)) {
			t.Errorf("%s: expires_at = %v, want in 24 hours", test.kind, answer["expires_at"])
		}
		if handle == "" || (test.kind == "upload") != (answer["put_at"] == nil) || putAt != "" && !strings.HasPrefix(putAt, home) {
			t.Errorf("%s: handle %q, put_at %v", test.kind, handle, answer["put_at"])
		}
		if answer["storage_id"] != record.id || answer["origin"] != test.origin || answer["kind"] != test.kind || answer["max_bytes"] != test.maxBytes {
			t.Errorf("%s: answer = %v", test.kind, answer)
		}
	}
}

// TestReserveDropOffRefusals is in the order of the operation's checks: each
// request also breaks a later one.
func TestReserveDropOffRefusals(t *testing.T) {
	record := openSendRecord(t, nil, smallDropOffs)
	if status, added := record.post(t, "/storage", "application/json", `{"slug": "lake", "uri": "s3://example-lake", "reader": "server", "options": {"region": "eu-west-1"}}`); status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, added)
	}
	for _, test := range []struct {
		name, storage, body string
		status              int
		code                string
		details             map[string]any
	}{
		{"an unknown member", "absent", `{"kind": "upload", "origin": "client", "use": true}`, 400, "INVALID_REQUEST", map[string]any{"field": "use"}},
		{"no kind", "absent", `{"origin": "server"}`, 400, "INVALID_REQUEST", map[string]any{"field": "kind"}},
		{"a null origin", "absent", `{"kind": "upload", "origin": null}`, 400, "INVALID_REQUEST", map[string]any{"field": "origin"}},
		{"a kind that is no string", "absent", `{"kind": 1, "origin": "client"}`, 400, "INVALID_REQUEST", map[string]any{"field": "kind"}},
		{"an unknown kind", "absent", `{"kind": "bucket", "origin": "client"}`, 400, "INVALID_REQUEST", map[string]any{"field": "kind"}},
		{"an unknown origin", "absent", `{"kind": "upload", "origin": "server"}`, 400, "INVALID_REQUEST", map[string]any{"field": "origin"}},
		{"no storage", "absent", `{"kind": "server_folder", "origin": "client"}`, 404, "STORAGE_NOT_FOUND", map[string]any{"storage": "absent"}},
		{"no storage of an ID", "bk_d6jc2vgfctc5g3p2m7jg", `{"kind": "server_folder", "origin": "client"}`, 404, "STORAGE_NOT_FOUND", map[string]any{"storage": "bk_d6jc2vgfctc5g3p2m7jg"}},
		{"a storage the server reads", "lake", `{"kind": "server_folder", "origin": "client"}`, 400, "INVALID_REQUEST", map[string]any{"field": "storage"}},
		{"a kind not offered", "lake", `{"kind": "server_folder", "origin": "imported"}`, 400, "INVALID_REQUEST", map[string]any{"field": "kind", "reason": "kind_not_offered"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, answer := record.post(t, "/storage/"+test.storage+"/drop-offs", "application/json", test.body)
			wantFailure(t, status, answer, test.status, test.code, test.details)
		})
	}
	record.reserve(t, "lake", "upload", "imported")
}

func TestUploadDropOffFileAnswers(t *testing.T) {
	record := newSendRecord(t)
	handle := record.reserve(t, "scratch", "upload", "client")["handle"]
	want := map[string]any{"name": "data/part-00000.parquet", "size_bytes": float64(3), "sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	for range 2 {
		status, answer := record.putFile(t, "scratch", fileAt(handle, "data/part-00000.parquet"), octets, strings.NewReader("abc"))
		if status != http.StatusOK || !reflect.DeepEqual(answer, want) {
			t.Fatalf("uploadDropOffFile = %d %v, want %v", status, answer, want)
		}
	}
}

// TestUploadDropOffFileRefusals is in the order of the operation's checks:
// each request also breaks a later one.
func TestUploadDropOffFileRefusals(t *testing.T) {
	record := openSendRecord(t, nil, smallDropOffs)
	handle := record.reserve(t, "scratch", "upload", "client")["handle"]
	if status, answer := record.putFile(t, "scratch", fileAt(handle, "a"), octets, strings.NewReader("12345")); status != http.StatusOK {
		t.Fatalf("uploadDropOffFile = %d %v", status, answer)
	}
	for _, test := range []struct {
		name, storage, file, media, body string
		status                           int
		code                             string
		details                          map[string]any
	}{
		{"the media type", "absent", "x/files?bogus=1", "application/json", "", 400, "INVALID_REQUEST", nil},
		{"an unknown parameter", "absent", "x/files?bogus=1", octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "bogus"}},
		{"no name", "absent", "x/files", octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "name"}},
		{"a handle too long", "absent", fileAt(strings.Repeat("h", 513), "a"), octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "handle"}},
		{"a name that climbs", "absent", fileAt("x", "../a"), octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "name"}},
		{"a name Windows does not take", "absent", fileAt("x", "data/a:b"), octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "name"}},
		{"no storage", "absent", fileAt("x", "a"), octets, "", 404, "STORAGE_NOT_FOUND", map[string]any{"storage": "absent"}},
		{"a handle not issued", "scratch", fileAt("x", "a/b"), octets, "", 400, "INVALID_REQUEST", map[string]any{"field": "handle", "reason": "handle_not_valid"}},
		{"a name that clashes", "scratch", fileAt(handle, "a/b"), octets, "12345678901", 400, "INVALID_REQUEST", map[string]any{"field": "name", "reason": "file_exists"}},
		{"too many bytes", "scratch", fileAt(handle, "b"), octets, "123456", 413, "INVALID_REQUEST", map[string]any{"limit_bytes": float64(10)}},
		{"other bytes", "scratch", fileAt(handle, "a"), octets, "54321", 400, "INVALID_REQUEST", map[string]any{"field": "name", "reason": "file_exists"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, answer := record.putFile(t, test.storage, test.file, test.media, strings.NewReader(test.body))
			wantFailure(t, status, answer, test.status, test.code, test.details)
		})
	}
}

func TestUploadsAreRefusedWhileTwoAreReceived(t *testing.T) {
	record := newSendRecord(t)
	handle := record.reserve(t, "scratch", "upload", "client")["handle"]
	for range 2 {
		release, err := record.backend.DropOffs.(*dropoff.DropOffs).TakeTurn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	status, answer := record.putFile(t, "scratch", fileAt(handle, "a"), octets, strings.NewReader("a"))
	wantFailure(t, status, answer, 503, "UNAVAILABLE", nil)
}

// TestAnUploadEndsAtItsAllowance sends the start of a file and then nothing
// more.
func TestAnUploadEndsAtItsAllowance(t *testing.T) {
	record := newSendRecord(t)
	handle := record.reserve(t, "scratch", "upload", "client")["handle"]
	limited := record.limited(t, server.HandlerLimits{SendAllowance: 200 * time.Millisecond})
	body, writer := io.Pipe()
	defer writer.Close()
	go func() { _, _ = io.WriteString(writer, "abc") }()
	status, answer := limited.putFile(t, "scratch", fileAt(handle, "a"), octets, body)
	wantFailure(t, status, answer, 408, "INVALID_REQUEST", nil)
	if status, answer := record.putFile(t, "scratch", fileAt(handle, "a"), octets, strings.NewReader("whole")); status != http.StatusOK {
		t.Fatalf("the file sent again = %d %v", status, answer)
	}
}

func TestRemoveStorageRemovesItsDropOffs(t *testing.T) {
	record := newSendRecord(t)
	putAt := record.reserve(t, "scratch", "server_folder", "client")["put_at"].(string)
	handle := record.reserve(t, "scratch", "upload", "client")["handle"]
	request, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, record.url+"/storage/scratch", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("removeStorage = %d", response.StatusCode)
	}
	storageFolder := filepath.Dir(filepath.Dir(filepath.Dir(putAt)))
	if entries, err := os.ReadDir(filepath.Dir(storageFolder)); err != nil || strings.Contains(entryNames(entries), record.id) {
		t.Fatalf("the drop-offs hold %s, %v, want none of the storage", entryNames(entries), err)
	}
	status, answer := record.putFile(t, record.id, fileAt(handle, "a"), octets, strings.NewReader("a"))
	wantFailure(t, status, answer, 404, "STORAGE_NOT_FOUND", map[string]any{"storage": record.id})
}

func entryNames(entries []os.DirEntry) string {
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

// TestDropOffsAreLogged also holds that no line tells the handle or a name
// the listing holds.
func TestDropOffsAreLogged(t *testing.T) {
	var log bytes.Buffer
	record := newLoggedSendRecord(t, slog.New(slog.NewJSONHandler(&log, nil)))
	handle := record.reserve(t, "scratch", "upload", "client")["handle"].(string)
	record.putFile(t, "scratch", fileAt(handle, "secret-name"), octets, strings.NewReader("abc"))
	record.putFile(t, "scratch", fileAt(handle, "secret-name"), octets, strings.NewReader("abcd"))

	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(entry["msg"].(string), "drop-off") {
			delete(entry, "time")
			delete(entry, "expires_at")
			lines = append(lines, entry)
		}
	}
	want := []map[string]any{
		{"level": "INFO", "msg": "drop-off reserved", "storage_id": record.id, "kind": "upload", "origin": "client"},
		{"level": "INFO", "msg": "drop-off file received", "storage_id": record.id, "bytes_received": float64(3)},
		{"level": "INFO", "msg": "drop-off file refused", "storage_id": record.id, "bytes_received": float64(4), "code": "INVALID_REQUEST"},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("log lines = %v, want %v", lines, want)
	}
	if strings.Contains(log.String(), handle) || strings.Contains(log.String(), "secret-name") {
		t.Errorf("log = %s, which tells the handle or a name", log.String())
	}
}
