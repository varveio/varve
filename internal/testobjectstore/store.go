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
	// requests counts every request the endpoint was sent.
	requests int
	// queries records each ListObjectsV2 query received.
	queries []url.Values
	// sorted is the keys of objects in store order, nil until a listing
	// needs them after a change.
	sorted []string
	// compare, when non-nil, orders keys in place of UTF-8 byte order and
	// pages through opaque offset continuation tokens.
	compare func(a, b string) int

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
	store := NewHandler(bucket)
	server := httptest.NewServer(store)
	t.Cleanup(server.Close)
	store.URL = server.URL
	return store
}

// NewHandler returns an unstarted Store wired to bucket so callers can serve it
// behind their own HTTP or TLS listener via ServeHTTP.
func NewHandler(bucket string) *Store {
	return &Store{bucket: bucket, pageSize: 3, objects: make(map[string]storeObject), clock: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
}

// SetKeyOrder makes ListObjectsV2 return keys in compare order instead of UTF-8
// byte order, paging with opaque offset continuation tokens.
func (store *Store) SetKeyOrder(compare func(a, b string) int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.compare = compare
	store.sorted = nil
}

// CompareR2Keys orders keys outside UTF-8 byte order to simulate Cloudflare R2
// (NFC normalization with "_" mapped to "!" and ":7e" appended, compared as
// UTF-16 code units, with raw-byte tie-breaking). Fixtures use it to prove
// refreshes rely on R2's folder walk rather than byte-ordered key ranges.
func CompareR2Keys(a, b string) int {
	key := func(s string) []uint16 {
		normalized := strings.ReplaceAll(norm.NFC.String(s), "_", "!")
		return utf16.Encode([]rune(normalized + ":7e"))
	}
	if cmp := slices.Compare(key(a), key(b)); cmp != 0 {
		return cmp
	}
	return strings.Compare(a, b)
}

// QueriesSince returns deep-cloned ListObjectsV2 queries recorded from index
// from onward.
func (store *Store) QueriesSince(from int) []url.Values {
	store.mu.Lock()
	defer store.mu.Unlock()
	if from < 0 {
		from = 0
	}
	if from >= len(store.queries) {
		return nil
	}
	out := make([]url.Values, 0, len(store.queries)-from)
	for _, q := range store.queries[from:] {
		out = append(out, cloneQuery(q))
	}
	return out
}

func cloneQuery(q url.Values) url.Values {
	cloned := make(url.Values, len(q))
	for k, v := range q {
		cloned[k] = slices.Clone(v)
	}
	return cloned
}

// CheckR2FolderWalk fails unless at least one ListObjectsV2 request ran since
// from, and every request stayed under wantPrefix, used delimiter "/", and
// sent no start-after. With emptied, wantPrefix holds no object any more, and
// requests at the top of the bucket may also look whether it holds any.
func CheckR2FolderWalk(t *testing.T, store *Store, from int, wantPrefix string, emptied bool) {
	t.Helper()
	queries := store.QueriesSince(from)
	if len(queries) == 0 {
		t.Fatalf("expected ListObjectsV2 requests under %q since %d, got none", wantPrefix, from)
	}
	for _, q := range queries {
		if !strings.HasPrefix(q.Get("prefix"), wantPrefix) && (!emptied || q.Get("prefix") != "") {
			t.Errorf("R2 refresh query %v prefix %q is outside %q", q, q.Get("prefix"), wantPrefix)
		}
		if q.Get("delimiter") != "/" {
			t.Errorf("R2 refresh query %v lacked delimiter=/", q)
		}
		if q.Has("start-after") {
			t.Errorf("R2 refresh query %v sent start-after", q)
		}
	}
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
	return len(store.queries)
}

// Requests is how many requests the endpoint was sent, of any kind.
func (store *Store) Requests() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.requests
}

// ServeHTTP handles S3 ListObjectsV2 and HeadObject requests for the store.
func (store *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	store.queries = append(store.queries, cloneQuery(query))
	if store.refuseFrom != "" && store.startsAfter(query) >= store.refuseFrom {
		store.refuseFrom = ""
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}

	limit := store.pageLimit(query)
	var page listPage
	if store.compare != nil {
		var err error
		page, err = store.selectOrderedPage(query, limit)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>InvalidArgument</Code><Message>%s</Message></Error>`, html.EscapeString(err.Error()))
			return
		}
	} else {
		page = store.selectByteOrderPage(query, store.startsAfter(query), limit)
	}
	w.Header().Set("Content-Type", "application/xml")
	fmt.Fprint(w, store.renderListXML(query, page))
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

type pageEntry struct {
	key    string
	prefix bool
}

type listPage struct {
	entries   []pageEntry
	limit     int
	truncated bool
	nextToken string
}

func (store *Store) pageLimit(query url.Values) int {
	limit := store.pageSize
	if asked, err := strconv.Atoi(query.Get("max-keys")); err == nil && asked > 0 && asked < limit {
		limit = asked
	}
	return limit
}

// selectByteOrderPage picks one page of entries after after in UTF-8 byte order.
func (store *Store) selectByteOrderPage(query url.Values, after string, limit int) listPage {
	prefix, delimiter := query.Get("prefix"), query.Get("delimiter")
	store.ensureSorted()
	// The keys of the page are those after after, and at or after prefix.
	from, _ := slices.BinarySearch(store.sorted, max(after, prefix))

	page := listPage{limit: limit}
	last := ""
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
		if len(page.entries) == limit {
			page.truncated = true
			page.nextToken = hex.EncodeToString([]byte(last))
			break
		}

		if rolled != "" {
			last = rolled
			page.entries = append(page.entries, pageEntry{key: rolled, prefix: true})
			continue
		}
		last = key
		page.entries = append(page.entries, pageEntry{key: key})
	}
	return page
}

const offsetTokenPrefix = "off:"

// selectOrderedPage picks one page of entries in store.compare order, encoding
// the next page offset directly in the continuation token.
func (store *Store) selectOrderedPage(query url.Values, limit int) (listPage, error) {
	prefix, delimiter := query.Get("prefix"), query.Get("delimiter")
	startAfter, token := query.Get("start-after"), query.Get("continuation-token")

	store.ensureSorted()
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
		raw, ok := strings.CutPrefix(token, offsetTokenPrefix)
		if !ok {
			return listPage{}, fmt.Errorf("invalid continuation token %q", token)
		}
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > len(entries) {
			return listPage{}, fmt.Errorf("continuation token offset out of range: %q", token)
		}
		at = offset
	case startAfter != "":
		for at < len(entries) && store.compare(entries[at].key, startAfter) <= 0 {
			at++
		}
	}
	end := min(at+limit, len(entries))
	page := listPage{
		entries:   entries[at:end],
		limit:     limit,
		truncated: end < len(entries),
	}
	if page.truncated {
		page.nextToken = offsetTokenPrefix + strconv.Itoa(end)
	}
	return page, nil
}

// renderListXML renders page as a ListObjectsV2 XML response, URL-encoding keys
// and prefixes when encoding-type=url.
func (store *Store) renderListXML(query url.Values, page listPage) string {
	prefix, delimiter := query.Get("prefix"), query.Get("delimiter")
	startAfter, token, encoding := query.Get("start-after"), query.Get("continuation-token"), query.Get("encoding-type")

	enc := func(s string) string {
		if encoding == "url" {
			s = url.QueryEscape(s)
		}
		return html.EscapeString(s)
	}

	var contents, prefixes strings.Builder
	for _, entry := range page.entries {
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
		html.EscapeString(store.bucket), enc(prefix), len(page.entries), page.limit)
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
	fmt.Fprintf(&body, "<IsTruncated>%t</IsTruncated>", page.truncated)
	if page.truncated {
		fmt.Fprintf(&body, "<NextContinuationToken>%s</NextContinuationToken>", html.EscapeString(page.nextToken))
	}
	body.WriteString(contents.String())
	body.WriteString(prefixes.String())
	body.WriteString("</ListBucketResult>")
	return body.String()
}
