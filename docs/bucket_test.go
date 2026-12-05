// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package docs

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type bucketObject struct {
	key  string
	size int64
}

// bucketSnapshot supplies synthetic keys and lengths for the private archive
// or reproduces the prefix totals in the December 2026 public-bucket transcript.
func bucketSnapshot(bucket string) []bucketObject {
	if bucket == "example-archive" {
		return []bucketObject{
			{"reports/annual.pdf", 4 << 20},
			{"surveys/2024.csv", 12 << 20},
			{"surveys/2025.csv", 20 << 20},
		}
	}

	const gib = 1 << 30
	const tib = 1 << 40
	const objectsInBucket = 477_714
	const bytesInBucket = 6968 * tib / 10
	type group struct {
		prefix string
		count  int
		bytes  int64
	}
	groups := []group{
		{"1000G_2504_high_coverage/", 6_659, 493 * tib / 10},
		{"data/", 8_084, 633 * tib / 10},
		{"phase1/", 21_748, 891 * tib / 10},
		{"phase3/data/", 278_931, 235025 * tib / 1000},
		{"phase3/integrated_sv_map/", 1_183, 5882 * gib / 10},
		{"technical/", 118_663, 24207 * tib / 100},
	}
	rest := group{"other/", objectsInBucket, bytesInBucket}
	for _, g := range groups {
		rest.count -= g.count
		rest.bytes -= g.bytes
	}

	objects := make([]bucketObject, 0, objectsInBucket)
	for _, g := range append(groups, rest) {
		first := len(objects)
		size := g.bytes / int64(g.count)
		for i := range g.count {
			key := fmt.Sprintf("%s%06d", g.prefix, i)
			objects = append(objects, bucketObject{key, size})
		}
		objects[first].size += g.bytes % int64(g.count)
		if g.prefix == "phase3/data/" {
			objects[first].key = g.prefix // Both an object and a prefix.
		}
	}
	slices.SortFunc(objects, func(a, b bucketObject) int { return strings.Compare(a.key, b.key) })
	return objects
}

type bucketStandIn struct {
	*httptest.Server
	reads atomic.Int64
}

// startBucketStandIn serves unsigned S3 LIST requests for one bucket.
func startBucketStandIn(t *testing.T, bucket string) *bucketStandIn {
	objects := bucketSnapshot(bucket)
	stand := new(bucketStandIn)
	stand.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		signed := r.Header.Get("Authorization") != "" || query.Has("X-Amz-Signature")
		w.Header().Set("Content-Type", "application/xml")

		if signed || r.Method != http.MethodGet || strings.Trim(r.URL.Path, "/") != bucket {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
			return
		}
		stand.reads.Add(1)
		fmt.Fprint(w, standInListing(bucket, objects, query))
	}))
	t.Cleanup(stand.Close)
	return stand
}

// standInListing serves one sorted page, respecting the range or continuation
// requested by the lister. The names in this fixture need no URL encoding.
func standInListing(bucket string, objects []bucketObject, query url.Values) string {
	prefix := query.Get("prefix")
	after := query.Get("marker")
	v2 := query.Get("list-type") == "2"
	if v2 {
		after = query.Get("continuation-token")
		if after == "" {
			after = query.Get("start-after")
		}
	}
	first := sort.Search(len(objects), func(i int) bool {
		return objects[i].key >= prefix && objects[i].key > after
	})
	limit := 1000
	if n, err := strconv.Atoi(query.Get("max-keys")); err == nil {
		limit = min(limit, max(n, 0))
	}
	delimiter := query.Get("delimiter")
	var rows strings.Builder
	count := 0
	last := ""
	more := false
	for _, obj := range objects[first:] {
		if !strings.HasPrefix(obj.key, prefix) {
			break
		}
		name := obj.key
		folder := false
		if delimiter != "" {
			if before, _, found := strings.Cut(name[len(prefix):], delimiter); found {
				name, folder = prefix+before+delimiter, true
			}
		}
		if name <= after || name == last {
			continue
		}
		if count == limit {
			more = true
			break
		}
		last = name
		count++
		if folder {
			fmt.Fprintf(&rows, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", name)
		} else {
			fmt.Fprintf(&rows, "<Contents><Key>%s</Key><LastModified>2016-03-23T18:12:00Z</LastModified><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>", name, obj.size)
		}
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, "<Name>%s</Name><Prefix>%s</Prefix><MaxKeys>%d</MaxKeys><IsTruncated>%t</IsTruncated>",
		html.EscapeString(bucket), html.EscapeString(prefix), limit, more)
	if v2 {
		fmt.Fprintf(&b, "<KeyCount>%d</KeyCount>", count)
	}
	if more {
		tag := "NextMarker"
		if v2 {
			tag = "NextContinuationToken"
		}
		fmt.Fprintf(&b, "<%s>%s</%s>", tag, last, tag)
	}
	b.WriteString(rows.String())
	b.WriteString("</ListBucketResult>")
	return b.String()
}
