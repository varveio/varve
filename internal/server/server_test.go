// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// Exercise the contract's examples so that each route reaches its operation.
// listProtocols alone answers without a record.
func TestContractRoutes(t *testing.T) {
	handler := responsecheck.Handler(t, NewHandler(Backend{}))
	forEachOperation(t, func(string) string { return "work" }, func(t *testing.T, r *http.Request) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if r.URL.Path == "/api/v1/protocols" || r.URL.Path == "/api/v1/report-formats" {
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			return
		}
		var envelope struct{ Error map[string]json.RawMessage }
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		fields := envelope.Error
		if w.Code != 501 || string(fields["code"]) != `"NOT_IMPLEMENTED"` || string(fields["details"]) != "{}" || string(fields["request_id"]) != "null" || len(fields["message"]) <= 2 {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	})
}

// forEachOperation runs check, in a subtest named by its operationId, on a
// request to each operation of the contract: each path parameter is
// pathValue of its name, each required query parameter is empty, and a
// body is the operation's first example, or else its schema's example.
func forEachOperation(t *testing.T, pathValue func(name string) string, check func(t *testing.T, r *http.Request)) {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			t.Run(op.OperationID, func(t *testing.T) {
				target := path
				query := url.Values{}
				for _, param := range append(append(openapi3.Parameters{}, item.Parameters...), op.Parameters...) {
					p := param.Value
					if p.In == "path" {
						target = strings.ReplaceAll(target, "{"+p.Name+"}", pathValue(p.Name))
					}
					if p.In == "query" && p.Required {
						query.Set(p.Name, "")
					}
				}
				var body io.Reader
				var media string
				if op.RequestBody != nil {
					for contentType, content := range op.RequestBody.Value.Content {
						media = contentType
						for _, example := range content.Examples {
							data, err := json.Marshal(example.Value.Value)
							if err != nil {
								t.Fatal(err)
							}
							body = strings.NewReader(string(data))
							break
						}
						// A body with no example of its own is sent as its
						// schema's example.
						if body == nil && content.Schema != nil && content.Schema.Value.Example != nil {
							data, err := json.Marshal(content.Schema.Value.Example)
							if err != nil {
								t.Fatal(err)
							}
							body = strings.NewReader(string(data))
						}
					}
				}
				r := httptest.NewRequest(method, "/api/v1"+target+"?"+query.Encode(), body)
				if media != "" {
					r.Header.Set("Content-Type", media)
				}
				check(t, r)
			})
		}
	}
}

type statusProbe struct {
	http.ResponseWriter
	status int
}

func (probe *statusProbe) WriteHeader(status int) {
	probe.status = status
	probe.ResponseWriter.WriteHeader(status)
}

func TestClientTransports(t *testing.T) {
	for _, local := range []bool{true, false} {
		name := "http"
		if local {
			name = "local"
		}
		t.Run(name, func(t *testing.T) {
			handler := responsecheck.Handler(t, NewHandler(Backend{}))
			observed := make(chan int, 1)
			probe := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if seen := apiclient.IsLocal(r.Context()); seen != local {
					t.Errorf("IsLocal = %t, want %t", seen, local)
				}
				response := &statusProbe{ResponseWriter: w, status: http.StatusOK}
				handler.ServeHTTP(response, r)
				observed <- response.status
			})
			baseURL := "http://varve.invalid/api/v1"
			httpClient := &http.Client{Transport: apiclient.Transport{Handler: probe}}
			var cli *apiv1.ClientWithResponses
			var err error
			if local {
				cli, err = apiclient.Local(probe)
			} else {
				listener := httptest.NewServer(probe)
				defer listener.Close()
				baseURL = listener.URL + "/api/v1"
				httpClient = listener.Client()
				cli, err = apiclient.Remote(baseURL, httpClient)
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(err error, status int, code apierr.Code) {
				t.Helper()
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != code || failure.HTTPStatus() != status || failure.Message() == "" {
					t.Fatalf("want %d %s, got %v", status, code, err)
				}
				if seen := <-observed; seen != status {
					t.Fatalf("wire status = %d, want %d", seen, status)
				}
			}
			ctx := t.Context()
			_, err = cli.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{}, func(_ context.Context, r *http.Request) error {
				r.Header.Set("X-Varve-Local", "true")
				r.Header.Set("Forwarded", "for=127.0.0.1")
				return nil
			})
			check(err, 501, apierr.CodeNotImplemented)
			_, err = cli.ListTagKeysWithResponse(ctx, nil, func(_ context.Context, r *http.Request) error {
				r.URL.Path = "/api/v1/missing"
				return nil
			})
			check(err, 404, apierr.CodeNotFound)
			for _, input := range []struct {
				media, body string
				status      int
			}{
				{"application/json", `{"path":`, 400},
				{"text/plain", `{"path":"x"}`, 400},
				{"application/json", `{"path":"x"}` + strings.Repeat(" ", maxBodyBytes), 413},
			} {
				_, err = cli.RegisterPathWithBodyWithResponse(ctx, "work", input.media, strings.NewReader(input.body))
				check(err, input.status, apierr.CodeInvalidRequest)
			}
			httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			for _, path := range []string{"//tag-keys", "/storage/./path"} {
				t.Run(path, func(t *testing.T) {
					resp, err := httpClient.Get(baseURL + path)
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					if status := <-observed; status != http.StatusNotFound {
						t.Fatalf("wire status = %d, want 404", status)
					}
					var envelope apiv1.Error
					if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
						t.Fatal(err)
					}
					if envelope.Error.Code != "NOT_FOUND" {
						t.Fatalf("error code = %q, want NOT_FOUND", envelope.Error.Code)
					}
				})
			}
		})
	}
}

func TestCreatePathRequiresPath(t *testing.T) {
	handler := responsecheck.Handler(t, NewHandler(Backend{}))
	// The root, "", is a path: the request reaches Backend{}, which
	// implements no operation. A body without path is refused first.
	for _, tc := range []struct {
		body   string
		status int
		code   apiv1.ErrorCode
		field  any
	}{
		{`{"path":""}`, http.StatusNotImplemented, "NOT_IMPLEMENTED", nil},
		{`{}`, http.StatusBadRequest, "INVALID_REQUEST", "path"},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/storage/work/paths", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)

		var envelope apiv1.Error
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || envelope.Error.Code != tc.code || envelope.Error.Details["field"] != tc.field {
			t.Errorf("body %s: got %d %s, want %d %s", tc.body, w.Code, w.Body, tc.status, tc.code)
		}
	}
}

// TestRecordFailureIsLogged answers a request that meets a failure of the
// record and checks that the server log has one line for it.
func TestRecordFailureIsLogged(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "varve.db")
	store, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	testtemp.Unreadable(t, path)
	opened, failed := sqlite.OpenExisting(ctx, path)
	if failed == nil {
		_ = opened.Close()
		t.Fatal("record opened despite the verified read denial")
	}

	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	w := httptest.NewRecorder()
	operationError(w, httptest.NewRequest(http.MethodGet, "/api/v1/record", nil), failed)

	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if w.Code != http.StatusServiceUnavailable || len(lines) != 1 ||
		!strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], "record failure") {
		t.Fatalf("status %d, log %q", w.Code, log.String())
	}
}

// TestARecordFailureOfAnyStoreIsLogged answers a request that meets a
// failure any store marked as the record's own (apierr.RecordFailure), not
// only the local record's, and checks that the server logs it.
func TestARecordFailureOfAnyStoreIsLogged(t *testing.T) {
	var log bytes.Buffer
	request := httptest.NewRequest(http.MethodGet, "/api/v1/record", nil)
	request = request.WithContext(context.WithValue(request.Context(), loggerKey{}, slog.New(slog.NewTextHandler(&log, nil))))

	failed := apierr.Wrap(apierr.CodeUnavailable, "check the record's disk", nil, apierr.RecordFailure(errors.New("disk I/O error")))
	w := httptest.NewRecorder()
	operationError(w, request, failed)

	if w.Code != http.StatusServiceUnavailable || !strings.Contains(log.String(), "record failure") || !strings.Contains(log.String(), "disk I/O error") {
		t.Fatalf("status %d, log %q", w.Code, log.String())
	}
}

// TestRecordReportsTheBackendsNameAndFeatures: getRecord reports the name
// and features the backend declares in place of this build's.
func TestRecordReportsTheBackendsNameAndFeatures(t *testing.T) {
	backend := newTestRecord(t).backend
	backend.Home = t.TempDir()
	backend.Name, backend.Features = "other-server", []string{"query.groups"}
	response := httptest.NewRecorder()
	NewHandler(backend).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/record", nil))

	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK {
		t.Fatalf("record = %d %s: %v", response.Code, response.Body, err)
	}
	if *record.Server.Name != "other-server" || strings.Join(record.Server.Features, ",") != "query.groups" {
		t.Fatalf("record server = %s, want other-server with query.groups alone", response.Body)
	}
}

// TestRecordReportsEachFeatureOnce: features a backend declares twice, or
// declares as well as the record finds, are reported once, in the order
// first given.
func TestRecordReportsEachFeatureOnce(t *testing.T) {
	backend := newTestRecord(t).backend
	backend.Home = t.TempDir()
	backend.Features = []string{"query.groups", "path-patterns", "query.groups"}
	response := httptest.NewRecorder()
	NewHandler(backend).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/record", nil))

	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK {
		t.Fatalf("record = %d %s: %v", response.Code, response.Body, err)
	}
	if got := strings.Join(record.Server.Features, ","); got != "query.groups,path-patterns" {
		t.Fatalf("record features = %s, want query.groups,path-patterns", got)
	}
}

// TestRecordKeptOnNoMachine: a backend whose record is on no machine's
// disk answers getRecord with home_path null.
func TestRecordKeptOnNoMachine(t *testing.T) {
	backend := newTestRecord(t).backend
	backend.NoHome = true
	response := httptest.NewRecorder()
	NewHandler(backend).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/record", nil))

	var record map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK || string(record["home_path"]) != "null" {
		t.Fatalf("record = %d %s, want home_path null", response.Code, response.Body)
	}
}

// TestManagedInventoryOfARecordKeptOnNoMachine: a backend whose record is
// on no machine's disk shows a managed inventory, alone and in the list,
// at /inventories/<storage>/<inventory>, and not where its files are.
func TestManagedInventoryOfARecordKeptOnNoMachine(t *testing.T) {
	record := newTestRecord(t)
	backend := record.backend
	backend.NoHome = true
	backend.ListingHome = t.TempDir()
	listing, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: extid.Payload{0xa0, 1}, StorageID: record.id, RequestedAt: time.Now().UTC()})
	if err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	id := extid.NewInventoryID(listing.ID).String()
	want := "/inventories/" + record.id.String() + "/" + id

	handler := NewHandler(backend)
	for _, route := range []string{"/api/v1/inventories/" + id, "/api/v1/inventories"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, route, nil))
		var answer struct {
			Location *string           `json:"location"`
			Items    []apiv1.Inventory `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != http.StatusOK {
			t.Fatalf("%s = %d %s: %v", route, response.Code, response.Body, err)
		}
		if len(answer.Items) == 1 {
			answer.Location = answer.Items[0].Location
		}
		if answer.Location == nil || *answer.Location != want {
			t.Fatalf("%s = %s, want location %s", route, response.Body, want)
		}
	}
}

func TestWrongMethodOnKnownRoute(t *testing.T) {
	for _, tc := range []struct {
		method, target, allow string
	}{
		{http.MethodPut, "/api/v1/storage/work/path?path=atlas", "DELETE, GET, PATCH"},
		{http.MethodPost, "/api/v1/storage/work", "DELETE, GET, PATCH"},
		{http.MethodDelete, "/api/v1/storage", "GET, POST"},
		{http.MethodGet, "/api/v1/paths/query", "POST"},
		{http.MethodHead, "/api/v1/machines/-/mounts", "GET"},
	} {
		response, envelope := serveRequest(t, tc.method, tc.target, "")

		if response.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: HTTP %d, want 405", tc.method, tc.target, response.Code)
		}
		if got := response.Header().Get("Allow"); got != tc.allow {
			t.Errorf("%s %s: Allow %q, want %q", tc.method, tc.target, got, tc.allow)
		}
		if tc.method != http.MethodHead && envelope.Error.Code != "INVALID_REQUEST" {
			t.Errorf("%s %s: code %q, want INVALID_REQUEST", tc.method, tc.target, envelope.Error.Code)
		}
	}
}

func TestUnknownRouteNotFoundWhateverTheMethod(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodHead} {
		response, envelope := serveRequest(t, method, "/api/v1/missing", "")

		if response.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", method, response.Code)
		}
		if got := response.Header().Get("Allow"); got != "" {
			t.Errorf("%s: Allow %q on an unknown route", method, got)
		}
		if method != http.MethodHead && envelope.Error.Code != "NOT_FOUND" {
			t.Errorf("%s: code %q, want NOT_FOUND", method, envelope.Error.Code)
		}
	}
}

func TestHeadRefusedBeforeGet(t *testing.T) {
	record := newTestRecord(t)
	called := false
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		called = true
		return nil, nil
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodHead, "/api/v1/machines/-/mounts", nil)
	NewHandler(record.backend).ServeHTTP(response, request)

	if called {
		t.Error("HEAD invoked the GET operation")
	}
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD returned HTTP %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
	if allow := response.Header().Get("Allow"); allow != "GET" {
		t.Fatalf("HEAD returned Allow %q, want GET", allow)
	}

	var body apiv1.Error
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != apiv1.ErrorCode(apierr.CodeInvalidRequest) || body.Error.Message != "method not allowed" {
		t.Fatalf("unexpected HEAD response: %s", response.Body)
	}
}

func TestOperationErrorLog(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cause := errors.New("cannot read /private/mount-table")
	record := newTestRecord(t)
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return nil, cause
	}
	handler := NewHandler(record.backend)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines/-/mounts", nil))

	var body apiv1.Error
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || body.Error.Code != apiv1.ErrorCode(apierr.CodeInternal) ||
		body.Error.Message != "internal error" || strings.Contains(w.Body.String(), cause.Error()) {
		t.Fatalf("unexpected response: HTTP %d %s", w.Code, w.Body)
	}

	logs := json.NewDecoder(&output)
	var entry struct {
		Level     string `json:"level"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	}
	if err := logs.Decode(&entry); err != nil {
		t.Fatalf("expected an error log record: %v", err)
	}
	if body.Error.RequestID == nil || *body.Error.RequestID == "" ||
		entry.RequestID != *body.Error.RequestID || entry.Level != "ERROR" || entry.Error != cause.Error() {
		t.Fatalf("unexpected log record %+v for response %s", entry, w.Body)
	}
	if err := logs.Decode(&entry); err != io.EOF {
		t.Fatalf("expected only one log record, got %v after the first", err)
	}

	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		return nil, errors.ErrUnsupported
	}
	w = httptest.NewRecorder()
	NewHandler(record.backend).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines/-/mounts", nil))
	if w.Code != http.StatusNotImplemented || output.Len() != 0 {
		t.Fatalf("expected a refusal without an error log, got HTTP %d and log %q", w.Code, &output)
	}
}
