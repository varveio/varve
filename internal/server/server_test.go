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

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/testtemp"
)

// Exercise the contract's examples so that each route reaches its operation.
func TestContractRoutes(t *testing.T) {
	handler := responsecheck.Handler(t, NewHandler(Backend{}))
	forEachOperation(t, func(string) string { return "work" }, func(t *testing.T, r *http.Request) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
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
	for _, tc := range []struct {
		body   string
		status int
		code   apiv1.ErrorCode
	}{
		{`{"path":""}`, http.StatusNotImplemented, "NOT_IMPLEMENTED"},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/storage/work/paths", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)

		var envelope apiv1.Error
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || envelope.Error.Code != tc.code {
			t.Errorf("body %s: got %d %s, want %d %s", tc.body, w.Code, envelope.Error.Code, tc.status, tc.code)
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
