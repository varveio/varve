// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
)

// objectStore is an S3 endpoint that holds one bucket whose objects a test
// changes between reads, and answers ListObjectsV2 as S3 does: in byte
// order, by prefix, start-after, continuation token, delimiter and a page
// of at most pageSize keys and common prefixes. Its keys need no escaping
// in a URL, so a listing asked with encoding-type=url gives them as they
// are. Any other request is refused with 403.
type objectStore struct {
	url      string
	bucket   string
	pageSize int

	mu      sync.Mutex
	objects map[string]storeObject
	clock   time.Time
	lists   int
	// sorted is the keys of objects in byte order, nil until a listing
	// needs them after a change.
	sorted []string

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

// newObjectStore serves bucket, empty, until the test ends.
func newObjectStore(t *testing.T, bucket string) *objectStore {
	t.Helper()
	store := &objectStore{bucket: bucket, pageSize: 3, objects: make(map[string]storeObject), clock: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	server := httptest.NewServer(http.HandlerFunc(store.serve))
	t.Cleanup(server.Close)
	store.url = server.URL
	return store
}

// put writes key with size bytes in class, a second later than the
// object written before it.
func (store *objectStore) put(key string, size int64, class string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.clock = store.clock.Add(time.Second)
	store.objects[key] = storeObject{size: size, class: class, modified: store.clock}
	store.sorted = nil
}

// remove deletes each of keys.
func (store *objectStore) remove(keys ...string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, key := range keys {
		delete(store.objects, key)
	}
	store.sorted = nil
}

func (store *objectStore) serve(w http.ResponseWriter, r *http.Request) {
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
	if store.refuseFrom != "" && store.startsAfter(query) >= store.refuseFrom {
		store.refuseFrom = ""
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	fmt.Fprint(w, store.page(query, store.startsAfter(query)))
}

// head answers HeadObject of key: its length, time and class, or 404.
func (store *objectStore) head(w http.ResponseWriter, key string) {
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

// refuseOnce refuses the next listing request that starts after key.
func (store *objectStore) refuseOnce(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.refuseFrom = key
}

// startsAfter is the key a listing request starts after: its continuation
// token's, else its start-after.
func (store *objectStore) startsAfter(query url.Values) string {
	if token := query.Get("continuation-token"); token != "" {
		decoded, _ := hex.DecodeString(token)
		return string(decoded)
	}
	return query.Get("start-after")
}

// page is the body of one ListObjectsV2 answer to query, which starts
// after the key after.
func (store *objectStore) page(query url.Values, after string) string {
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
