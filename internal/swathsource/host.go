// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/varveio/swath/source"
	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/idna"

	"github.com/varveio/varve/internal/storage"
)

// lookupHost resolves a host name (UseHostLookup).
var lookupHost = net.DefaultResolver.LookupHost

// UseHostLookup makes this process resolve the hosts CheckHost asks about
// with lookup, and returns the function that restores the previous one. It
// is for a caller that answers that question itself, such as a test whose
// Buckets name hosts that exist nowhere. It is not safe to call while a
// Bucket is being opened.
func UseHostLookup(lookup func(ctx context.Context, host string) ([]string, error)) (restore func()) {
	previous := lookupHost
	lookupHost = lookup
	return func() { lookupHost = previous }
}

// CheckHost asks the resolver of the server's machine for the host a live
// read or a listing of bucket is sent to (requestURL), in the ASCII form
// the HTTP transport dials (dnsName). A host the resolver says does not
// exist is a storage.BucketUnreachableError with the reason host_not_found
// and that host, found before swath's retries would spend half a minute on
// it. Any other answer, a resolver that fails as well, is nil: swath asks
// the provider and classes what it meets. So is a request the environment
// sends through a proxy (HTTPS_PROXY, HTTP_PROXY, NO_PROXY), which resolves
// the host itself, a host that is an address, and a name that is no DNS
// name, which the request refuses as it would without this check. The GCS
// emulator and the proxies are this process's, as its own live reads use
// them.
func CheckHost(ctx context.Context, bucket storage.BucketRecord) error {
	proxy := func(endpoint *url.URL) (*url.URL, error) {
		return http.ProxyFromEnvironment(&http.Request{URL: endpoint})
	}
	return checkHostAt(ctx, bucket, os.Getenv(storage.GCSEmulatorVariable), proxy)
}

// CheckListingHost is CheckHost for a listing made by another process,
// started in the environment getenv reads: the GCS emulator its
// STORAGE_EMULATOR_HOST names and the proxies its HTTPS_PROXY, HTTP_PROXY
// and NO_PROXY name (in either case, as Go's HTTP transport reads them)
// decide where the request goes, not this process's, so that the check
// and a fresh listing cannot disagree. A resumed listing is not covered:
// swath resumes it at the endpoint its run recorded, which the check does
// not read, so an emulator or a region that changed since names another
// host than the one resumed (listingrun's Run). The proxies are read from
// getenv at each call, not cached for the process as
// http.ProxyFromEnvironment caches this process's, so proxy variables
// changed while a process runs change the check as they change the
// children it starts.
func CheckListingHost(ctx context.Context, bucket storage.BucketRecord, getenv func(name string) string) error {
	either := func(upper, lower string) string {
		if value := getenv(upper); value != "" {
			return value
		}
		return getenv(lower)
	}
	proxies := httpproxy.Config{
		HTTPProxy:  either("HTTP_PROXY", "http_proxy"),
		HTTPSProxy: either("HTTPS_PROXY", "https_proxy"),
		NoProxy:    either("NO_PROXY", "no_proxy"),
		CGI:        getenv("REQUEST_METHOD") != "",
	}
	return checkHostAt(ctx, bucket, getenv(storage.GCSEmulatorVariable), proxies.ProxyFunc())
}

// checkHostAt is CheckHost with a GCS Bucket at emulator, a
// STORAGE_EMULATOR_HOST value, and with proxy, which names the proxy a
// request to a URL goes through, nil for none.
func checkHostAt(ctx context.Context, bucket storage.BucketRecord, emulator string, proxy func(*url.URL) (*url.URL, error)) error {
	endpoint := requestURL(ctx, bucket, emulator)
	if endpoint == nil {
		return nil
	}
	host, ok := dnsName(endpoint.Hostname())
	if !ok {
		return nil
	}
	if through, err := proxy(endpoint); err != nil || through != nil {
		return nil
	}

	_, err := lookupHost(ctx, host)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return &storage.BucketUnreachableError{Reason: "host_not_found", Host: host, Err: err}
	}

	return nil
}

// requestURL resolves the live source's destination without sending a
// request, a GCS Bucket's at emulator. A source with invalid settings has
// no destination to check.
func requestURL(ctx context.Context, bucket storage.BucketRecord, emulator string) *url.URL {
	address, options, err := bucket.Source(false, emulator)
	if err != nil {
		return nil
	}
	endpoint, err := source.RequestURL(ctx, address, options)
	if err != nil {
		return nil
	}

	return endpoint
}

// dnsName is host as the HTTP transport dials it, converted to ASCII
// (IDNA) when it is not already, and false for an address, which is not
// looked up, and for a name that does not convert or is longer than DNS
// allows, 253 octets and 63 for a label.
func dnsName(host string) (string, bool) {
	if host == "" || net.ParseIP(host) != nil {
		return "", false
	}

	name := host
	if strings.IndexFunc(host, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", false
		}
		name = ascii
	}

	trimmed := strings.TrimSuffix(name, ".")
	if trimmed == "" || len(trimmed) > 253 {
		return "", false
	}
	for label := range strings.SplitSeq(trimmed, ".") {
		if label == "" || len(label) > 63 {
			return "", false
		}
	}

	return name, true
}

// parsedEndpoint is endpoint parsed, or nil for one that does not parse.
func parsedEndpoint(endpoint string) *url.URL {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil
	}

	return parsed
}
