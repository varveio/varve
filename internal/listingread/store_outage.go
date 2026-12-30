// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
)

// storeOutage reports whether err is of an object store that did not answer, or
// answered that it cannot now: the same read can succeed later, and err says
// nothing of what is there. An answer that refuses or finds nothing is none.
// Neither is a failure to reach the service that gives a machine its
// credentials: this server then has none.
func storeOutage(err error) bool {
	if answer, ok := errors.AsType[interface {
		error
		HTTPStatusCode() int
	}](err); ok && answer.HTTPStatusCode() > 0 {
		status := answer.HTTPStatusCode()
		return status >= http.StatusInternalServerError || status == http.StatusTooManyRequests || status == http.StatusRequestTimeout
	}
	if request, ok := errors.AsType[*url.Error](err); ok {
		return !ofMachineCredentials(request.URL)
	}
	_, connection := errors.AsType[*net.OpError](err)
	return connection || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded)
}

// ofMachineCredentials reports whether address is of a cloud's metadata service,
// which is at a link-local address.
func ofMachineCredentials(address string) bool {
	at, err := url.Parse(address)
	if err != nil {
		return false
	}
	if at.Hostname() == "metadata.google.internal" {
		return true
	}
	ip, err := netip.ParseAddr(at.Hostname())
	return err == nil && (ip.IsLinkLocalUnicast() || ip == netip.MustParseAddr("fd00:ec2::254"))
}
