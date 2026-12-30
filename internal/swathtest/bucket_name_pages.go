// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"
)

// KeyListing is a Swath listing of the S3 Bucket fixture-bucket holding
// the objects of sizes, by key, each modified at the same time, listed
// from a server that answers as S3 does.
func KeyListing(t *testing.T, sizes map[string]int64) string {
	t.Helper()
	return PrefixListing(t, "", sizes)
}

// PrefixListing is a KeyListing of prefix alone, which begins every key of
// sizes.
func PrefixListing(t *testing.T, prefix string, sizes map[string]int64) string {
	t.Helper()
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range sizes {
			if !yield(key) {
				return
			}
		}
	})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><IsTruncated>false</IsTruncated>`)
		for _, key := range keys {
			fmt.Fprint(w, "<Contents><Key>")
			_ = xml.EscapeText(w, []byte(key))
			fmt.Fprintf(w, `</Key><Size>%d</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>STANDARD</StorageClass></Contents>`, sizes[key])
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()

	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{
		Source:     "s3://fixture-bucket/" + prefix,
		Connection: &source.Options{Endpoint: provider.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}},
		Output:     location,
	}); err != nil {
		t.Fatal(err)
	}
	return location
}

// WideLevel is a root level of many children of every kind: prefixes
// holding one to three objects, objects, a folder marker with nothing
// under it, a folder marker with a key under it, and names with
// characters that need escaping or are not ASCII.
func WideLevel() map[string]int64 {
	sizes := map[string]int64{
		"marker/":         0,
		"kept/":           0,
		"kept/inside.txt": 5,
		"a b/x":           1,
		"c+d/x":           2,
		"e%41/x":          3,
		"f&g<h>/x":        4,
		"ü/日本.txt":        6,
		"x?y":             7,
		"x/":              0,
		"x/y":             8,
		// A name and a prefix of the same stem, the bytes on either side of
		// "/", and an empty segment.
		"a":     9,
		"a/x":   10,
		"a-1":   11,
		"a.txt": 12,
		"a0":    13,
		"e//x":  14,
		"e/y":   15,
	}
	for index := range 120 {
		for object := range index%3 + 1 {
			sizes[fmt.Sprintf("p%03d/o%d", index, object)] = int64(10*index + object)
		}
	}
	for index := range 60 {
		sizes[fmt.Sprintf("o%03d", index)] = int64(index)
	}
	return sizes
}
