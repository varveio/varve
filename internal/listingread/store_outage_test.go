// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"syscall"
	"testing"

	"github.com/varveio/swath/objfile"
)

func TestStoreOutage(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"500", objfile.WithHTTPStatus(errors.New("InternalError"), 500), true},
		{"503", objfile.WithHTTPStatus(errors.New("SlowDown"), 503), true},
		{"429", objfile.WithHTTPStatus(errors.New("TooManyRequests"), 429), true},
		{"408", objfile.WithHTTPStatus(errors.New("RequestTimeout"), 408), true},
		{"301", objfile.WithHTTPStatus(errors.New("PermanentRedirect"), 301), false},
		{"401", objfile.WithHTTPStatus(errors.New("Unauthorized"), 401), false},
		{"403", objfile.WithHTTPStatus(errors.New("AccessDenied"), 403), false},
		{"404", objfile.WithHTTPStatus(errors.New("NoSuchBucket"), 404), false},
		{"no connection", fmt.Errorf("get: %w", &url.Error{Op: "Get", URL: "https://datasets.s3.amazonaws.com/run/manifest.json", Err: refused}), true},
		{"a connection lost as a body is read", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		{"a body cut short", io.ErrUnexpectedEOF, true},
		{"no answer in time", context.DeadlineExceeded, true},
		{"no EC2 credentials", &url.Error{Op: "Put", URL: "http://169.254.169.254/latest/api/token", Err: refused}, false},
		{"no EC2 credentials over IPv6", &url.Error{Op: "Put", URL: "http://[fd00:ec2::254]/latest/api/token", Err: refused}, false},
		{"no Google credentials", &url.Error{Op: "Get", URL: "http://metadata.google.internal/computeMetadata/v1/", Err: refused}, false},
		{"a file that cannot be opened", &fs.PathError{Op: "open", Path: "manifest.json", Err: syscall.EACCES}, false},
		{"a fault of a disk", syscall.EIO, false},
		{"no failure", nil, false},
	} {
		if got := storeOutage(test.err); got != test.want {
			t.Errorf("%s: storeOutage = %t, want %t", test.name, got, test.want)
		}
	}
}
