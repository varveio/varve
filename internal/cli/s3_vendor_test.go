// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/swathsource"
)

// b2MaxStart is the longest start-after Backblaze B2 takes, in bytes. B2's
// continuation token is the last key of its page, so it refuses its own
// token after a page that ends on a longer key.
const b2MaxStart = 1023

// vendorStore is a stand-in for one S3-compatible store at its real host
// name: a bucket of objects all of one size, listed by ListObjectsV2 in
// the store's key order (byte order by default), with its limit on a start key
// (startLimit, 0 for none). It answers only a listing of its bucket sent
// to host over HTTPS, the bucket addressed in the URL path when pathStyle
// and in the host name otherwise, with the expected SigV4 signing region.
type vendorStore struct {
	bucket      string
	host        string
	region      string
	pathStyle   bool
	keys        []string
	compareKeys func(string, string) int
	size        int
	startLimit  int
}

// r2KeyOrder puts a key after any longer key for which it is a prefix.
func r2KeyOrder(a, b string) int {
	switch {
	case a == b:
		return 0
	case strings.HasPrefix(b, a):
		return 1
	case strings.HasPrefix(a, b):
		return -1
	default:
		return strings.Compare(a, b)
	}
}

// serve starts store behind an HTTPS server with a certificate for its
// host and every name under it, trusted through the platform CA setting, and a
// proxy that tunnels every HTTPS request of the listing children this
// process starts to it. A host name the endpoint names is never looked
// up: CheckHost's question is answered with a documentation address. Only
// the listing child, which reads the proxy and the trusted certificates
// from its environment when it starts, sends the store a request: the
// commands these tests run read nothing live in this process, so nothing
// is sent to the store's real host.
func (store *vendorStore) serve(t *testing.T) {
	t.Helper()
	if store.compareKeys == nil {
		store.compareKeys = strings.Compare
	}
	slices.SortFunc(store.keys, store.compareKeys)

	certificate, trusted := selfSigned(t, store.host)
	trustedFile := filepath.Join(t.TempDir(), "trusted.pem")
	if err := os.WriteFile(trustedFile, trusted, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(vendorCAFileEnv, trustedFile)

	origin := httptest.NewUnstartedServer(http.HandlerFunc(store.answer))
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	origin.StartTLS()
	t.Cleanup(origin.Close)

	proxy := httptest.NewServer(tunnel(origin.Listener.Addr().String()))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Cleanup(swathsource.UseHostLookup(func(context.Context, string) ([]string, error) {
		return []string{"192.0.2.1"}, nil
	}))
}

// selfSigned is a certificate for host and every name under it that is
// its own authority, and its PEM form to trust it by.
func selfSigned(t *testing.T, host string) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host, "*." + host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	certificate := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// tunnel is an HTTPS proxy that joins every CONNECT, whatever host it
// names, to origin; the origin's certificate and its check of the request
// decide which hosts are answered.
func tunnel(origin string) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodConnect {
			http.Error(writer, "only CONNECT is proxied", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.Dial("tcp", origin)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadGateway)
			return
		}
		client, _, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			upstream.Close()
			return
		}

		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(upstream, client)
			upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
		client.Close()
	}
}

// signingRegion extracts the region from the SigV4 credential scope.
func signingRegion(authorization string) string {
	credential, ok := strings.CutPrefix(authorization, "AWS4-HMAC-SHA256 Credential=")
	if !ok {
		return ""
	}
	scope, _, _ := strings.Cut(credential, ",")
	parts := strings.Split(scope, "/")
	if len(parts) != 5 || parts[3] != "s3" || parts[4] != "aws4_request" {
		return ""
	}
	return parts[2]
}

// answer serves ListObjectsV2 requests with the expected address and signing
// region. AccessDenied tells swath to stop retrying a refused request.
func (store *vendorStore) answer(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	host, path := store.bucket+"."+store.host, ""
	if store.pathStyle {
		host, path = store.host, "/"+store.bucket
	}
	addressed := request.Host == host && strings.TrimSuffix(request.URL.Path, "/") == path
	if request.Method != http.MethodGet || !addressed || query.Get("list-type") != "2" {
		s3Refusal(writer, http.StatusForbidden, "AccessDenied", request.Method+" "+request.Host+" "+request.URL.String())
		return
	}

	if region := signingRegion(request.Header.Get("Authorization")); region != store.region {
		s3Refusal(writer, http.StatusForbidden, "AccessDenied", fmt.Sprintf("signing region %q, want %q", region, store.region))
		return
	}

	page, err := store.list(query)
	if err != nil {
		s3Refusal(writer, http.StatusBadRequest, "InvalidRequest", err.Error())
		return
	}
	writer.Header().Set("Content-Type", "application/xml")
	_, _ = writer.Write(page)
}

// list is one ListObjectsV2 page: the entries after the start key or the
// continuation token in the store's key order, keys under the delimiter
// grouped into common prefixes, at most max-keys of them.
func (store *vendorStore) list(query map[string][]string) ([]byte, error) {
	get := func(name string) string {
		if values := query[name]; len(values) > 0 {
			return values[0]
		}
		return ""
	}
	prefix, delimiter := get("prefix"), get("delimiter")
	after, afterGroup := get("start-after"), false
	if token := get("continuation-token"); token != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(decoded) == 0 {
			return nil, fmt.Errorf("not a token of this store: %q", token)
		}
		after, afterGroup = string(decoded[1:]), decoded[0] == 'P'
	}
	if store.startLimit > 0 && len(after) > store.startLimit {
		return nil, fmt.Errorf("File name in UTF8 must be no more than %d bytes", store.startLimit+1)
	}
	maxKeys := 1000
	if value := get("max-keys"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return nil, err
		}
		maxKeys = min(max(parsed, 1), 1000)
	}

	result := listBucketResult{Name: store.bucket, Prefix: prefix, Delimiter: delimiter, MaxKeys: maxKeys}
	last, lastGroup := "", false
	for _, key := range store.keys {
		if !strings.HasPrefix(key, prefix) || after != "" && store.compareKeys(key, after) <= 0 || afterGroup && strings.HasPrefix(key, after) {
			continue
		}
		entry, common := key, false
		if delimiter != "" {
			if at := strings.Index(key[len(prefix):], delimiter); at >= 0 {
				entry, common = key[:len(prefix)+at+len(delimiter)], true
			}
		}
		if common && entry == last {
			continue
		}
		if result.KeyCount == maxKeys {
			result.IsTruncated = true
			result.NextContinuationToken = continuation(last, lastGroup)
			break
		}

		if common {
			result.CommonPrefixes = append(result.CommonPrefixes, commonPrefix{Prefix: entry})
		} else {
			result.Contents = append(result.Contents, listedObject{Key: key, LastModified: "2026-11-01T00:00:00.000Z", ETag: `"e"`, Size: store.size, StorageClass: "STANDARD"})
		}
		result.KeyCount++
		last, lastGroup = entry, common
	}

	return xml.Marshal(result)
}

// continuation is the token that carries a listing on after entry, a
// common prefix when group: the entry itself, as B2's is.
func continuation(entry string, group bool) string {
	kind := "K"
	if group {
		kind = "P"
	}
	return base64.RawURLEncoding.EncodeToString([]byte(kind + entry))
}

// listBucketResult is a ListObjectsV2 answer.
type listBucketResult struct {
	XMLName               xml.Name       `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
	Name                  string         `xml:"Name"`
	Prefix                string         `xml:"Prefix"`
	Delimiter             string         `xml:"Delimiter,omitempty"`
	MaxKeys               int            `xml:"MaxKeys"`
	KeyCount              int            `xml:"KeyCount"`
	IsTruncated           bool           `xml:"IsTruncated"`
	NextContinuationToken string         `xml:"NextContinuationToken,omitempty"`
	Contents              []listedObject `xml:"Contents"`
	CommonPrefixes        []commonPrefix `xml:"CommonPrefixes"`
}

type listedObject struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int    `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

type commonPrefix struct {
	Prefix string `xml:"Prefix"`
}

// s3Refusal answers with an S3 error document.
func s3Refusal(writer http.ResponseWriter, status int, code, message string) {
	var body bytes.Buffer
	_ = xml.EscapeText(&body, []byte(message))
	writer.Header().Set("Content-Type", "application/xml")
	writer.WriteHeader(status)
	fmt.Fprintf(writer, "<Error><Code>%s</Code><Message>%s</Message></Error>", code, body.String())
}

// vendorSession is a run of varve over a record of its own, with fixture
// credentials in the environment and no AWS configuration of the
// machine's.
func vendorSession(t *testing.T) func(args ...string) (string, string, int) {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_ACCESS_KEY_ID", "vendor-test-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "vendor-test-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("AWS_ENDPOINT_URL_S3", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	return recordSession(t, service.Home(filepath.Join(t.TempDir(), "home")))
}

// refreshed is what `varve refresh SLUG:` prints for a listing that
// completes and is put in use.
var refreshed = regexp.MustCompile(`\Ainv_[0-9a-v]{20} completed \(([0-9,]+) files?, [^)]+\), in use\nRefreshed [a-z0-9-]+:\n\z`)

// addAndRefresh adds the Bucket with args, lists it whole with
// `varve refresh SLUG:`, and returns the object count the listing reports.
func addAndRefresh(t *testing.T, run func(...string) (string, string, int), slug string, args ...string) string {
	t.Helper()
	addVendorBucket(t, run, slug, args...)

	stdout, stderr, status := run("refresh", slug+":")
	match := refreshed.FindStringSubmatch(stdout)
	if status != 0 || match == nil {
		t.Fatalf("refresh %s: exit %d, stdout %q, stderr %q", slug, status, stdout, stderr)
	}
	return strings.ReplaceAll(match[1], ",", "")
}

// addVendorBucket checks the add receipt against the recorded Bucket details.
func addVendorBucket(t *testing.T, run func(...string) (string, string, int), slug string, args ...string) {
	t.Helper()
	add := append([]string{"storage", "add"}, args...)
	add = append(add, "--slug", slug)
	stdout, stderr, status := run(add...)
	details, _, showStatus := run("storage", "show", slug)
	if status != 0 || showStatus != 0 || stdout != "Added Bucket "+slug+"\n"+details {
		t.Fatalf("%v: exit %d, stdout %q, stderr %q", add, status, stdout, stderr)
	}
}

// TestS3CompatibleVendors adds a Bucket at each S3-compatible store as
// its recipe gives it and lists it whole with refresh: Backblaze B2 with
// the bucket in the URL path, across pages that end on keys longer than
// the start key B2 takes; Cloudflare R2 at its standard endpoint, which
// returns a longer key before its prefix, and at a custom hostname with a
// flat listing; and Tigris at its global endpoint, the bucket in the host
// name, listed by key ranges as any S3 bucket. swath has no evidence of
// Tigris's own listing; that row proves what Varve sends, not how Tigris
// answers.
//
// These run the listing child through the local client. What they check,
// that the listing is complete at each store, is the swath library's and
// internal/swathlist's, whose tests do not hold it; they stay here until
// those do.
func TestS3CompatibleVendors(t *testing.T) {
	const r2 = "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
	keys := func(count int, name func(int) []string) []string {
		var keys []string
		for i := range count {
			keys = append(keys, name(i)...)
		}
		return keys
	}

	for _, c := range []struct {
		name  string
		store vendorStore
		args  []string
	}{
		{
			name: "Backblaze B2",
			store: vendorStore{bucket: "example-b2", host: "s3.us-west-004.backblazeb2.com", region: "us-west-004", pathStyle: true, size: 3, startLimit: b2MaxStart,
				keys: keys(2100, func(i int) []string { return []string{fmt.Sprintf("logs/%04d", i)} })},
			args: []string{"s3://example-b2", "--endpoint-url", "https://s3.us-west-004.backblazeb2.com", "--s3-region", "us-west-004", "--s3-path-style"},
		},
		{
			name: "Backblaze B2, keys longer than its start key",
			store: vendorStore{bucket: "example-b2", host: "s3.us-west-004.backblazeb2.com", region: "us-west-004", pathStyle: true, size: 3, startLimit: b2MaxStart,
				keys: keys(1500, func(i int) []string {
					return []string{fmt.Sprintf("m/%s%05d", strings.Repeat("x", 1024-len("m/")-5), i)}
				})},
			args: []string{"s3://example-b2", "--endpoint-url", "https://s3.us-west-004.backblazeb2.com", "--s3-region", "us-west-004", "--s3-path-style"},
		},
		{
			name: "Cloudflare R2",
			store: vendorStore{bucket: "example-r2", host: r2, region: "auto", pathStyle: true, size: 5, compareKeys: r2KeyOrder,
				keys: []string{"a.jpg", "a.jpg.orig", "d/", "d/0", "d/1", "logs-old/x", "logs/y", "top"}},
			args: []string{"s3://example-r2", "--endpoint-url", "https://" + r2, "--s3-region", "auto", "--s3-path-style"},
		},
		{
			name: "Cloudflare R2 at a custom hostname, flat",
			store: vendorStore{bucket: "example-r2", host: "r2-alias.example", region: "auto", pathStyle: true, size: 5, compareKeys: r2KeyOrder,
				keys: keys(3000, func(i int) []string { return []string{fmt.Sprintf("file%04da", i), fmt.Sprintf("file%04db", i)} })},
			args: []string{"s3://example-r2", "--endpoint-url", "https://r2-alias.example", "--s3-region", "auto", "--s3-path-style"},
		},
		{
			name: "Tigris",
			store: vendorStore{bucket: "example-tigris", host: "t3.storage.dev", region: "auto", size: 7,
				keys: keys(2500, func(i int) []string { return []string{fmt.Sprintf("logs/%05d", i)} })},
			args: []string{"s3://example-tigris", "--endpoint-url", "https://t3.storage.dev", "--s3-region", "auto", "--no-s3-path-style"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.store.serve(t)
			run := vendorSession(t)
			if count := addAndRefresh(t, run, "vendor", c.args...); count != strconv.Itoa(len(c.store.keys)) {
				t.Fatalf("the listing has %s objects, want %d", count, len(c.store.keys))
			}
		})
	}
}

// failedVendorListing is the receipt of a failed inventory.
var failedVendorListing = regexp.MustCompile(`\Ainv_[0-9a-v]{20} failed\n\z`)

// TestCloudflareR2Alias checks that a listing at a custom hostname of R2
// whose keys come out of order fails explicitly, never completes short. It
// belongs with the swath library's and internal/swathlist's tests, as
// TestS3CompatibleVendors does.
func TestCloudflareR2Alias(t *testing.T) {
	for _, shape := range []struct {
		name          string
		first, second string
	}{
		{name: "prefix-pairs", first: "", second: ".orig"},
		{name: "folder-markers", first: "/", second: "/x"},
	} {
		t.Run(shape.name, func(t *testing.T) {
			const host = "r2-alias.example"
			store := &vendorStore{bucket: "example-r2", host: host, region: "auto", pathStyle: true, size: 5, compareKeys: r2KeyOrder}
			for i := range 3000 {
				stem := fmt.Sprintf("file%04d", i)
				store.keys = append(store.keys, stem+shape.first, stem+shape.second)
			}
			store.serve(t)
			run := vendorSession(t)

			addVendorBucket(t, run, "r2", "s3://example-r2", "--endpoint-url", "https://"+host, "--s3-region", "auto", "--s3-path-style")
			stdout, stderr, status := run("refresh", "r2:")
			if match := refreshed.FindStringSubmatch(stdout); match != nil {
				count := strings.ReplaceAll(match[1], ",", "")
				if count != strconv.Itoa(len(store.keys)) {
					t.Fatalf("alias inventory completed with %s of %d keys", count, len(store.keys))
				}
			}
			if status != 1 || !failedVendorListing.MatchString(stdout) || !strings.Contains(stderr, "the listing failed for an unknown reason") {
				t.Fatalf("alias inventory: exit %d, stdout %q, stderr %q; want listing failure", status, stdout, stderr)
			}
		})
	}
}
