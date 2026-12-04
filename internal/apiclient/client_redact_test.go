// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiclient

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestBodyReadFailureNamesNoQuery reads an answer, with a success and with
// an error status, whose malformed trailer repeats a query and the bearer
// token, and reports the failure in text without either while keeping the
// cause.
func TestBodyReadFailureNamesNoQuery(t *testing.T) {
	const token = "stand-in-bearer-token"
	for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeMalformedTrailer(t, w, status, r.Header.Get("Authorization"))
			}))
			t.Cleanup(server.Close)
			base, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/machines", nil)
			if err != nil {
				t.Fatal(err)
			}

			resp, err := errorDoer{client: server.Client(), base: base, token: token}.Do(request)
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			var cause textproto.ProtocolError
			if err == nil || strings.Contains(err.Error(), "private-query") || strings.Contains(err.Error(), token) || !errors.As(err, &cause) {
				t.Errorf("error = %v, want one without the query or the token that wraps the trailer's error", err)
			}
		})
	}
}

// writeMalformedTrailer answers with status and a chunked body whose
// trailer is a line with no colon, repeating a query and echo.
func writeMalformedTrailer(t *testing.T, w http.ResponseWriter, status int, echo string) {
	connection, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	defer connection.Close()

	fmt.Fprintf(buffered, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n2\r\n{}\r\n0\r\n/?signature=private-query %s\r\n\r\n", status, http.StatusText(status), echo)
	if err := buffered.Flush(); err != nil {
		t.Error(err)
	}
}

// TestErrorCodeRedactedUnlessContract preserves contract error codes and
// redacts bearer tokens in unrecognized codes.
func TestErrorCodeRedactedUnlessContract(t *testing.T) {
	for _, tc := range []struct {
		code, token, want string
	}{
		{"STORAGE_CONFLICT", "CONFLICT", "STORAGE_CONFLICT"},
		{"STALE_WRITE", "STALE", "[redacted]_WRITE"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusConflict,
					Status:     "409 Conflict",
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"` + tc.code + `","message":"refused"}}`)),
					Request:    r,
				}, nil
			})
			base := &url.URL{Scheme: "http", Host: "varve.invalid"}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://varve.invalid/api/v1/machines", nil)
			if err != nil {
				t.Fatal(err)
			}

			_, err = errorDoer{client: &http.Client{Transport: transport}, base: base, token: tc.token}.Do(request)
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.Code(tc.want) {
				t.Errorf("Do error = %v, want code %s", err, tc.want)
			}
		})
	}
}

// TestTransportFailureNamesNoURL reports a request that got no answer,
// with and without a bearer token, in text without the request's query or
// a malformed redirect's target, nor the token a proxy's answer repeats,
// and keeps the cause.
func TestTransportFailureNamesNoURL(t *testing.T) {
	offline := errors.New("proxy refused: Bearer stand-in-bearer-token")
	failures := map[string]roundTripFunc{
		"offline": func(*http.Request) (*http.Response, error) {
			return nil, offline
		},
		"malformed redirect": func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Status:     "302 Found",
				Header:     http.Header{"Location": {"http://[elsewhere/?signature=private-target"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		},
	}
	for name, transport := range failures {
		for _, token := range []string{"", "stand-in-bearer-token"} {
			t.Run(name+"/token "+token, func(t *testing.T) {
				testTransportFailureNamesNoURL(t, transport, token, name == "offline", offline)
			})
		}
	}
}

func testTransportFailureNamesNoURL(t *testing.T, transport roundTripFunc, token string, wrapsOffline bool, offline error) {
	client := &http.Client{Transport: transport}
	if token != "" {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	base := &url.URL{Scheme: "http", Host: "varve.invalid"}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://varve.invalid/api/v1/paths?path=private-value", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = errorDoer{client: client, base: base, token: token}.Do(request)
	if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "bearer-token") {
		t.Errorf("Do error = %v, want one without the request's query, the redirect's target or the token", err)
	}
	var cause *url.Error
	if !errors.As(err, &cause) || wrapsOffline && !errors.Is(err, offline) {
		t.Errorf("Do error = %v, want it to wrap the client's *url.Error", err)
	}
}
