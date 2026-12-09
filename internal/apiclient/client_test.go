// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) {
	return 0, b.err
}

func TestErrorBodyReadFailureKeepsItsCause(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Status:     "503 Service Unavailable",
			Header:     http.Header{},
			Body:       io.NopCloser(failingBody{err: context.DeadlineExceeded}),
			Request:    r,
		}, nil
	})
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://varve.invalid/api/v1/machines", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = errorDoer{client: &http.Client{Transport: transport}}.Do(request)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Do error = %v, want context.DeadlineExceeded", err)
	}
}

// TestARedirectIsInternal reports a redirect the client did not follow as
// an INTERNAL failure naming the status by its code, never by the reason
// phrase the answer carries.
func TestARedirectIsInternal(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusFound: "302 Found",
	} {
		t.Run(want, func(t *testing.T) {
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: status,
					Status:     strconv.Itoa(status) + " upstream /?signature=private",
					Header:     http.Header{"Location": {"http://elsewhere.invalid/"}},
					Body:       io.NopCloser(strings.NewReader("<html>proxy</html>")),
					Request:    r,
				}, nil
			})
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://varve.invalid/api/v1/machines", nil)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}

			_, err = errorDoer{client: client}.Do(request)
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal || !strings.Contains(failure.Message(), want) || strings.Contains(failure.Message(), "private") || failure.HTTPStatus() != status {
				t.Fatalf("Do error = %v, want INTERNAL naming %q with status %d", err, want, status)
			}
		})
	}
}

// TestAResponseMemberTheClientDoesNotKnowIsPassedOver reads an answer of a
// newer server, which carries a member this client does not declare: the
// answer is read, with the members it does declare.
func TestAResponseMemberTheClientDoesNotKnowIsPassedOver(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id": "bk_x", "slug": "archive", "kind": "bucket", "protocol": "r2", "uri": "", "r2": {"jurisdiction": "eu"}}`)),
			Request:    r,
		}, nil
	})
	client, err := Remote("http://varve.invalid/api/v1", &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}

	shown, err := client.GetStorageWithResponse(t.Context(), "archive")
	if err != nil || shown.JSON200 == nil {
		t.Fatalf("show = %v %v", err, shown)
	}
	if shown.JSON200.Slug == nil || *shown.JSON200.Slug != "archive" || shown.JSON200.Protocol == nil || *shown.JSON200.Protocol != "r2" {
		t.Errorf("shown = %+v", shown.JSON200)
	}
}

// TestAnAnswerNotFromVarveSaysWhatToDo asks a stand-in for a proxy or
// load balancer in front of a server, which answers without Varve's error:
// each failure is UNAVAILABLE, with a sentence a person can act on, and
// none is INTERNAL.
func TestAnAnswerNotFromVarveSaysWhatToDo(t *testing.T) {
	for _, test := range []struct {
		name, retryAfter, body string
		status                 int
		want                   string
	}{
		{"no server at the base", "", "<html>404</html>", http.StatusNotFound, "no Varve server answered at %s/demo: check the address (a server under a base path is addressed with it, e.g. https://host/path)"},
		{"JSON that is no error", "", `{"message":"not found"}`, http.StatusNotFound, "no Varve server answered at %s/demo"},
		{"limited", "", "<html>slow down</html>", http.StatusTooManyRequests, "the server is limiting requests; try again in a moment"},
		{"limited for a while", "30", "<html>slow down</html>", http.StatusTooManyRequests, "the server is limiting requests; try again in 30 seconds"},
		{"bad gateway", "", "<html>502</html>", http.StatusBadGateway, "the server is unavailable right now"},
		{"unavailable", "", "", http.StatusServiceUnavailable, "the server is unavailable right now"},
		{"gateway timeout", "", "upstream timed out", http.StatusGatewayTimeout, "the server is unavailable right now"},
		{"internal error of a proxy", "", "<html>500</html>", http.StatusInternalServerError, "the server is unavailable right now"},
		{"limited for no time", "0", "", http.StatusTooManyRequests, "the server is limiting requests; try again in a moment"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stand := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if test.retryAfter != "" {
					w.Header().Set("Retry-After", test.retryAfter)
				}
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer stand.Close()
			client, err := Remote(stand.URL+"/demo/api/v1", stand.Client())
			if err != nil {
				t.Fatal(err)
			}

			_, err = client.ListMachinesWithResponse(t.Context(), nil)
			var failure *apierr.Error
			want := strings.ReplaceAll(test.want, "%s", stand.URL)
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.HasPrefix(failure.Message(), want) || failure.HTTPStatus() != test.status {
				t.Fatalf("error = %v, want UNAVAILABLE %q", err, want)
			}
		})
	}
}

// TestALimitedReadIsAskedAgain asks a stand-in that limits the first two
// requests with a Retry-After of one second: the read is asked again and
// answered. A limit longer than the client waits is reported at once.
func TestALimitedReadIsAskedAgain(t *testing.T) {
	var asked atomic.Int32
	stand := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) <= 2 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[],"next_cursor":null,"total":0}`)
	}))
	defer stand.Close()
	client, err := Remote(stand.URL+"/api/v1", stand.Client())
	if err != nil {
		t.Fatal(err)
	}

	page, err := client.ListMachinesWithResponse(t.Context(), nil)
	if err != nil || page.JSON200 == nil || asked.Load() != 3 {
		t.Fatalf("answer = %v, %v after %d requests, want the third answered", page, err, asked.Load())
	}

	asked.Store(-10)
	long := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer long.Close()
	client, err = Remote(long.URL+"/api/v1", long.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListMachinesWithResponse(t.Context(), nil); err == nil || asked.Load() != -9 {
		t.Fatalf("error = %v after %d requests, want one request refused", err, asked.Load()+10)
	}
}
