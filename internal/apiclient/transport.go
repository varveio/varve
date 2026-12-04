// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiclient

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
)

type localKey struct{}

// IsLocal reports whether the in-process transport marked this request context.
func IsLocal(ctx context.Context) bool {
	local, _ := ctx.Value(localKey{}).(bool)
	return local
}

// Transport dispatches requests directly to Handler without opening a socket.
type Transport struct{ Handler http.Handler }

// RoundTrip serves a request with a process-private context mark.
func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	served := r.Clone(context.WithValue(r.Context(), localKey{}, true))
	served.RequestURI = r.URL.RequestURI()
	if served.Body == nil {
		served.Body = http.NoBody
	}

	recorder := &responseRecorder{header: make(http.Header)}
	t.Handler.ServeHTTP(recorder, served)
	resp := recorder.response()
	resp.Request = r
	return resp, nil
}

// responseRecorder buffers the embedded API handler's response.
type responseRecorder struct {
	header     http.Header
	sentHeader http.Header
	status     int
	body       bytes.Buffer
}

func (r *responseRecorder) Header() http.Header {
	return r.header
}

func (r *responseRecorder) WriteHeader(status int) {
	if r.sentHeader != nil {
		return
	}
	r.status = status
	r.sentHeader = r.header.Clone()
}

func (r *responseRecorder) Write(body []byte) (int, error) {
	if r.sentHeader == nil {
		if _, hasType := r.header["Content-Type"]; !hasType && r.header.Get("Transfer-Encoding") == "" {
			r.header.Set("Content-Type", http.DetectContentType(body))
		}
		r.WriteHeader(http.StatusOK)
	}

	switch {
	case r.status >= 100 && r.status < 200, r.status == http.StatusNoContent, r.status == http.StatusNotModified:
		return 0, http.ErrBodyNotAllowed
	}
	return r.body.Write(body)
}

func (r *responseRecorder) response() *http.Response {
	if r.sentHeader == nil {
		r.WriteHeader(http.StatusOK)
	}

	contentLength := int64(-1)
	if length, err := strconv.ParseUint(textproto.TrimString(r.sentHeader.Get("Content-Length")), 10, 63); err == nil {
		contentLength = int64(length)
	}

	return &http.Response{
		Status:        fmt.Sprintf("%03d %s", r.status, http.StatusText(r.status)),
		StatusCode:    r.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        r.sentHeader,
		Body:          io.NopCloser(bytes.NewReader(r.body.Bytes())),
		ContentLength: contentLength,
	}
}
