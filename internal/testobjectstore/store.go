// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package testobjectstore is an S3 endpoint for tests, served in the test's
// process: one bucket whose objects a test changes between reads.
package testobjectstore

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

// Store is an S3 endpoint that holds one bucket whose objects a test
// changes between reads, and answers ListObjectsV2 as S3 does: in byte
// order, by prefix, start-after, continuation token, delimiter and a page
// of at most pageSize keys and common prefixes. Its keys need no escaping
// in a URL, so a listing asked with encoding-type=url gives them as they
// are. Any other request is refused with 403.
type Store struct {
	// URL is the endpoint's base URL, which addresses the bucket in its
	// path.
	URL      string
	bucket   string
	pageSize int

	mu      sync.Mutex
	objects map[string]storeObject
	clock   time.Time
	lists   int
	// requests counts every request the endpoint was sent.
	requests int
	// queries records each ListObjectsV2 query received.
	queries []url.Values
	// sorted is the keys of objects in store order, nil until a listing
	// needs them after a change.
	sorted []string
	// compare, when non-nil, orders keys in place of UTF-8 byte order and
	// pages through opaque continuation tokens.
	compare func(a, b string) int
	tokens  map[string]int

	// refuseFrom, when not empty, refuses with 403 the next listing
	// request that starts after it, once.
	refuseFrom string
}

// storeObject is one object: its length, storage class and the time it
// was written.
type storeObject struct {
	size     int64
	class    string
	modified time.Time
}

// New serves bucket, empty, until the test ends.
func New(t *testing.T, bucket string) *Store {
	t.Helper()
	store := &Store{bucket: bucket, pageSize: 3, objects: make(map[string]storeObject), clock: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), tokens: make(map[string]int)}
	server := httptest.NewServer(http.HandlerFunc(store.serve))
	t.Cleanup(server.Close)
	store.URL = server.URL
	return store
}

// NewHandler returns an unstarted Store wired to bucket so callers can serve it
// behind their own HTTP or TLS listener via ServeHTTP.
func NewHandler(bucket string) *Store {
	return &Store{bucket: bucket, pageSize: 3, objects: make(map[string]storeObject), clock: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), tokens: make(map[string]int)}
}

// ServeHTTP handles S3 ListObjectsV2 and HeadObject requests for the store.
func (store *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	store.serve(w, r)
}

// SetKeyOrder makes ListObjectsV2 return keys in compare order instead of UTF-8
// byte order, paging with opaque continuation tokens.
func (store *Store) SetKeyOrder(compare func(a, b string) int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.compare = compare
	store.sorted = nil
	clear(store.tokens)
}

// R2KeyOrder compares keys in a non-UTF-8-byte order: it NFC-normalizes each
// key, maps "_" to "!" (so "_" sorts before "A" and "a"), appends ":7e" (so a
// key sorts after longer keys whose next character precedes ":", such as ".",
// "/" or "0", matching Cloudflare R2's measured ":7e" rule), and compares the
// resulting UTF-16 code units (so supplementary characters above U+FFFF sort
// before BMP characters above U+DFFF), breaking ties by raw UTF-8 byte order.
func R2KeyOrder(a, b string) int {
	key := func(s string) []uint16 {
		normalized := strings.ReplaceAll(norm.NFC.String(s), "_", "!")
		return utf16.Encode([]rune(normalized + ":7e"))
	}
	if cmp := slices.Compare(key(a), key(b)); cmp != 0 {
		return cmp
	}
	return strings.Compare(a, b)
}

// Queries returns a snapshot of every ListObjectsV2 query sent so far.
func (store *Store) Queries() []url.Values {
	store.mu.Lock()
	defer store.mu.Unlock()
	out := make([]url.Values, len(store.queries))
	for i, q := range store.queries {
		out[i] = maps.Clone(q)
	}
	return out
}

// Keys returns the store's current keys in its listing order.
func (store *Store) Keys() []string {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.ensureSorted()
	return slices.Clone(store.sorted)
}

func (store *Store) ensureSorted() {
	if store.sorted != nil {
		return
	}
	keys := slices.Collect(maps.Keys(store.objects))
	if store.compare != nil {
		slices.SortFunc(keys, store.compare)
	} else {
		slices.Sort(keys)
	}
	store.sorted = keys
}

// Put writes key with size bytes in class, a second later than the
// object written before it.
func (store *Store) Put(key string, size int64, class string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.clock = store.clock.Add(time.Second)
	store.objects[key] = storeObject{size: size, class: class, modified: store.clock}
	store.sorted = nil
}

// SetPageSize makes each later listing answer hold at most size keys and
// common prefixes.
func (store *Store) SetPageSize(size int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.pageSize = size
}

// Object is what Objects reports of one object: its length, storage
// class and the time it was written.
type Object struct {
	Size     int64
	Class    string
	Modified time.Time
}

// Objects returns every object the store holds now, by key.
func (store *Store) Objects() map[string]Object {
	store.mu.Lock()
	defer store.mu.Unlock()
	objects := make(map[string]Object, len(store.objects))
	for key, object := range store.objects {
		objects[key] = Object{Size: object.size, Class: object.class, Modified: object.modified}
	}
	return objects
}

// Remove deletes each of keys.
func (store *Store) Remove(keys ...string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, key := range keys {
		delete(store.objects, key)
	}
	store.sorted = nil
}

// Lists is how many listing requests the endpoint was sent.
func (store *Store) Lists() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.lists
}

// Requests is how many requests the endpoint was sent, of any kind.
func (store *Store) Requests() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.requests
}

func (store *Store) serve(w http.ResponseWriter, r *http.Request) {
	store.mu.Lock()
	store.requests++
	store.mu.Unlock()
	query := r.URL.Query()
	if key, ok := strings.CutPrefix(r.URL.Path, "/"+store.bucket+"/"); ok && r.Method == http.MethodHead {
		store.head(w, key)
		return
	}
	if r.Method != http.MethodGet || strings.Trim(r.URL.Path, "/") != store.bucket || query.Get("list-type") != "2" {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	store.lists++
	store.queries = append(store.queries, maps.Clone(query))
	if store.refuseFrom != "" && store.startsAfter(query) >= store.refuseFrom {
		store.refuseFrom = ""
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	if store.compare != nil {
		fmt.Fprint(w, store.orderedPage(query))
		return
	}
	fmt.Fprint(w, store.page(query, store.startsAfter(query)))
}

// head answers HeadObject of key: its length, time and class, or 404.
func (store *Store) head(w http.ResponseWriter, key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	object, ok := store.objects[key]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(object.size, 10))
	w.Header().Set("Last-Modified", object.modified.Format(http.TimeFormat))
	w.Header().Set("ETag", `"`+object.etag(key)+`"`)
	if object.class != "STANDARD" {
		w.Header().Set("x-amz-storage-class", object.class)
	}
	w.WriteHeader(http.StatusOK)
}

// etag is the object's entity tag, which changes with what it holds.
func (object storeObject) etag(key string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s %d %s", key, object.size, object.modified)))
	return hex.EncodeToString(sum[:16])
}

// RefuseOnce refuses the next listing request that starts after key.
func (store *Store) RefuseOnce(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.refuseFrom = key
}

// startsAfter is the key a listing request starts after: its continuation
// token's, else its start-after.
func (store *Store) startsAfter(query url.Values) string {
	if token := query.Get("continuation-token"); token != "" {
		decoded, _ := hex.DecodeString(token)
		return string(decoded)
	}
	return query.Get("start-after")
}

// page is the body of one ListObjectsV2 answer to query, which starts
// after the key after.
func (store *Store) page(query url.Values, after string) string {
	prefix, delimiter, maxKeys := query.Get("prefix"), query.Get("delimiter"), query.Get("max-keys")
	startAfter, token, encoding := query.Get("start-after"), query.Get("continuation-token"), query.Get("encoding-type")
	limit := store.pageSize
	if asked, err := strconv.Atoi(maxKeys); err == nil && asked > 0 && asked < limit {
		limit = asked
	}

	if store.sorted == nil {
		store.sorted = slices.Sorted(maps.Keys(store.objects))
	}
	// The keys of the page are those after after, and at or after prefix.
	from, _ := slices.BinarySearch(store.sorted, max(after, prefix))

	var contents, prefixes strings.Builder
	count, last, truncated := 0, "", false
	for _, key := range store.sorted[from:] {
		if !strings.HasPrefix(key, prefix) {
			break
		}
		if key <= after {
			continue
		}
		rolled := ""
		if delimiter != "" {
			if index := strings.Index(key[len(prefix):], delimiter); index >= 0 {
				rolled = key[:len(prefix)+index+len(delimiter)]
			}
		}
		if rolled != "" && (rolled <= after || rolled == last) {
			continue
		}
		if count == limit {
			truncated = true
			break
		}

		count++
		if rolled != "" {
			last = rolled
			fmt.Fprintf(&prefixes, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", rolled)
			continue
		}
		last = key
		object := store.objects[key]
		fmt.Fprintf(&contents, `<Contents><Key>%s</Key><LastModified>%s</LastModified><ETag>"%s"</ETag><Size>%d</Size><StorageClass>%s</StorageClass></Contents>`,
			key, object.modified.Format("2006-01-02T15:04:05.000Z"), object.etag(key), object.size, object.class)
	}

	var body strings.Builder
	fmt.Fprintf(&body, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>%d</MaxKeys>`, store.bucket, prefix, count, limit)
	if delimiter != "" {
		fmt.Fprintf(&body, "<Delimiter>%s</Delimiter>", delimiter)
	}
	if encoding != "" {
		fmt.Fprintf(&body, "<EncodingType>%s</EncodingType>", encoding)
	}
	if startAfter != "" {
		fmt.Fprintf(&body, "<StartAfter>%s</StartAfter>", startAfter)
	}
	if token != "" {
		fmt.Fprintf(&body, "<ContinuationToken>%s</ContinuationToken>", token)
	}
	fmt.Fprintf(&body, "<IsTruncated>%t</IsTruncated>", truncated)
	if truncated {
		fmt.Fprintf(&body, "<NextContinuationToken>%s</NextContinuationToken>", hex.EncodeToString([]byte(last)))
	}
	body.WriteString(contents.String())
	body.WriteString(prefixes.String())
	body.WriteString("</ListBucketResult>")
	return body.String()
}

// orderedPage serves one ListObjectsV2 page in store.compare order, using
// opaque continuation tokens and URL-encoding keys when encoding-type=url.
func (store *Store) orderedPage(query url.Values) string {
	prefix, delimiter, maxKeys := query.Get("prefix"), query.Get("delimiter"), query.Get("max-keys")
	startAfter, token, encoding := query.Get("start-after"), query.Get("continuation-token"), query.Get("encoding-type")
	limit := store.pageSize
	if asked, err := strconv.Atoi(maxKeys); err == nil && asked > 0 && asked < limit {
		limit = asked
	}

	store.ensureSorted()
	type pageEntry struct {
		key    string
		prefix bool
	}
	var entries []pageEntry
	seenPrefix := make(map[string]bool)
	for _, key := range store.sorted {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if delimiter != "" {
			if index := strings.Index(key[len(prefix):], delimiter); index >= 0 {
				rolled := key[:len(prefix)+index+len(delimiter)]
				if !seenPrefix[rolled] {
					seenPrefix[rolled] = true
					entries = append(entries, pageEntry{key: rolled, prefix: true})
				}
				continue
			}
		}
		entries = append(entries, pageEntry{key: key})
	}

	at := 0
	switch {
	case token != "":
		at = store.tokens[token]
	case startAfter != "":
		for at < len(entries) && store.compare(entries[at].key, startAfter) <= 0 {
			at++
		}
	}
	end := min(at+limit, len(entries))
	truncated := end < len(entries)
	nextToken := ""
	if truncated {
		nextToken = fmt.Sprintf("tok-%d-%d", len(store.tokens), end)
		store.tokens[nextToken] = end
	}

	enc := func(s string) string {
		if encoding == "url" {
			s = url.QueryEscape(s)
		}
		return html.EscapeString(s)
	}

	var contents, prefixes strings.Builder
	for _, entry := range entries[at:end] {
		if entry.prefix {
			fmt.Fprintf(&prefixes, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", enc(entry.key))
			continue
		}
		object := store.objects[entry.key]
		fmt.Fprintf(&contents, `<Contents><Key>%s</Key><LastModified>%s</LastModified><ETag>&quot;%s&quot;</ETag><Size>%d</Size><StorageClass>%s</StorageClass></Contents>`,
			enc(entry.key), object.modified.Format("2006-01-02T15:04:05.000Z"), object.etag(entry.key), object.size, html.EscapeString(object.class))
	}

	var body strings.Builder
	fmt.Fprintf(&body, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>%d</MaxKeys>`,
		html.EscapeString(store.bucket), enc(prefix), end-at, limit)
	if delimiter != "" {
		fmt.Fprintf(&body, "<Delimiter>%s</Delimiter>", enc(delimiter))
	}
	if encoding != "" {
		fmt.Fprintf(&body, "<EncodingType>%s</EncodingType>", html.EscapeString(encoding))
	}
	if startAfter != "" {
		fmt.Fprintf(&body, "<StartAfter>%s</StartAfter>", enc(startAfter))
	}
	if token != "" {
		fmt.Fprintf(&body, "<ContinuationToken>%s</ContinuationToken>", html.EscapeString(token))
	}
	fmt.Fprintf(&body, "<IsTruncated>%t</IsTruncated>", truncated)
	if truncated {
		fmt.Fprintf(&body, "<NextContinuationToken>%s</NextContinuationToken>", html.EscapeString(nextToken))
	}
	body.WriteString(contents.String())
	body.WriteString(prefixes.String())
	body.WriteString("</ListBucketResult>")
	return body.String()
}
