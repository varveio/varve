// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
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

// TestAnswerThatIsNoAPIAnswerIsInternal reports a redirect the client did
// not follow, and an error status without an error object, as INTERNAL
// failures naming the status by its code, never by the reason phrase the
// answer carries.
func TestAnswerThatIsNoAPIAnswerIsInternal(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusFound:      "302 Found",
		http.StatusBadGateway: "502 Bad Gateway",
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
