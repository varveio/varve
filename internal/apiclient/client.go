// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package apiclient constructs typed v1 clients for local and HTTP requests.
package apiclient

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// Local returns a v1 client that serves requests in this process.
func Local(handler http.Handler) (*apiv1.ClientWithResponses, error) {
	return Remote("http://varve.invalid/api/v1", &http.Client{Transport: Transport{Handler: handler}})
}

// Remote returns a v1 client for the API base URL, including /api/v1.
func Remote(baseURL string, client *http.Client) (*apiv1.ClientWithResponses, error) {
	if client == nil {
		client = http.DefaultClient
	}
	return apiv1.NewClientWithResponses(baseURL, apiv1.WithHTTPClient(errorDoer{client: client}))
}

// RemoteWithBearer returns a v1 client that sends token only to the API base's origin.
// It refuses redirects and redacts the token in server errors.
func RemoteWithBearer(baseURL string, client *http.Client, token string) (*apiv1.ClientWithResponses, error) {
	if token == "" {
		return Remote(baseURL, client)
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	direct := *client
	direct.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	return apiv1.NewClientWithResponses(baseURL, apiv1.WithHTTPClient(errorDoer{client: &direct, base: base, token: token}))
}

type errorDoer struct {
	client *http.Client
	base   *url.URL
	token  string
}

func (d errorDoer) Do(r *http.Request) (*http.Response, error) {
	token := ""
	if d.token != "" && r.URL.Scheme == d.base.Scheme && r.URL.Host == d.base.Host {
		token = d.token
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := d.client.Do(r)
	if err != nil {
		return nil, &redactedError{text: transportFailure, cause: err}
	}
	status := statusLine(resp.StatusCode)
	resp.Status = status
	resp.Body = statusBody{ReadCloser: resp.Body, status: status}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()

	// A redirect that reaches here is one the client did not follow.
	if resp.StatusCode < 400 {
		return nil, apierr.New(apierr.CodeInternal, "the server answered with a redirect, which is not followed: "+status, nil).WithHTTPStatus(resp.StatusCode)
	}

	const maxErrorBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes+1))
	if err != nil {
		return nil, err
	}

	var envelope apiv1.Error
	if len(data) > maxErrorBytes || json.Unmarshal(data, &envelope) != nil || envelope.Error.Code == "" {
		return nil, apierr.New(apierr.CodeInternal, "invalid error response: "+status, nil).WithHTTPStatus(resp.StatusCode)
	}
	body := envelope.Error
	code := apierr.Code(body.Code)
	if !apierr.IsKnownCode(code) {
		code = apierr.Code(redact(string(body.Code), token))
	}
	failure := apierr.New(code, redact(body.Message, token), redactDetails(body.Details, token)).WithHTTPStatus(resp.StatusCode)
	if body.RequestID != nil {
		failure = failure.WithRequestID(redact(*body.RequestID, token))
	}
	return nil, failure
}

// transportFailure is the whole text of a request that got no answer. The
// cause's text names the request's URL with its query, and can repeat a
// redirect's target or what a proxy sent, so only the cause, reachable
// through errors.Is and errors.As, keeps it.
const transportFailure = "the request to the server failed"

// statusLine is a response's status as its code and Go's text for it,
// never the reason phrase the server or a proxy sent, which can repeat a
// query or a credential.
func statusLine(code int) string {
	return strings.TrimSpace(strconv.Itoa(code) + " " + http.StatusText(code))
}

// statusBody is a response body whose failed read names the response by
// its status line only. The cause's text can repeat what the server sent,
// as Go's error for a malformed trailer repeats its line, so only the
// cause, reachable through errors.Is and errors.As, keeps it.
type statusBody struct {
	io.ReadCloser
	status string
}

func (b statusBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		err = &redactedError{text: "read the server's answer: " + b.status, cause: err}
	}
	return n, err
}

// redactedError is a failure whose text leaves out what its cause's text
// can repeat, a token or the request's URL, while the cause itself stays
// reachable through errors.Is and errors.As.
type redactedError struct {
	text  string
	cause error
}

func (e *redactedError) Error() string {
	return e.text
}

func (e *redactedError) Unwrap() error {
	return e.cause
}

func redact(value, token string) string {
	if token == "" {
		return value
	}
	return strings.ReplaceAll(value, token, "[redacted]")
}

func redactDetails(details map[string]any, token string) map[string]any {
	if token == "" || details == nil {
		return details
	}
	result := make(map[string]any, len(details))
	for key, value := range details {
		result[redact(key, token)] = redactValue(value, token)
	}
	return result
}

func redactValue(value any, token string) any {
	switch value := value.(type) {
	case string:
		return redact(value, token)
	case map[string]any:
		return redactDetails(value, token)
	case []any:
		for index, item := range value {
			value[index] = redactValue(item, token)
		}
	}
	return value
}
