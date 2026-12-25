// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"
)

// StoredObject is one object of a fake S3 listing. Objects of no length
// are tested in internal/usage: a listing of S3 records every length.
type StoredObject struct {
	Key      string
	Size     int64
	Class    string
	Modified string
}

// StoredListing lists objects from a fake S3 Bucket into a new local
// listing, and returns its folder.
func StoredListing(t *testing.T, objects []StoredObject) string {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-kept</Name><IsTruncated>false</IsTruncated>`)
		for _, object := range objects {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>%s</LastModified><ETag>"e"</ETag><StorageClass>%s</StorageClass></Contents>`, object.Key, object.Size, object.Modified, object.Class)
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: "s3://example-kept", Connection: &source.Options{Endpoint: provider.URL, Anonymous: true, S3: source.S3Options{Region: "us-east-1", PathStyle: true}}, Output: location, Stderr: os.Stderr}); err != nil {
		t.Fatalf("fixture listing: %v", err)
	}
	return location
}

// StoredObjects is a small Bucket with nested registered paths (storedPaths),
// one an object's exact key and one holding nothing, objects under no
// registered path, mixed storage classes, folder markers, and
// modification times over several months.
var StoredObjects = []StoredObject{
	{"a/", 0, "STANDARD", "2025-12-30T10:00:00Z"},
	{"a/b/4.txt", 0, "", "2025-11-03T00:00:00Z"},
	{"a/b/c/1.parquet", 100, "STANDARD", "2026-11-20T00:00:00Z"},
	{"a/b/c/2.PARQUET", 200_000, "STANDARD_IA", "2026-10-02T00:00:00Z"},
	{"a/b/c/d/3.csv.gz", 4_000, "STANDARD_IA", "2026-06-15T00:00:00Z"},
	{"a/x.txt", 5, "STANDARD", "2026-11-23T00:00:00Z"},
	{"a/y/5.json", 3 << 20, "GLACIER_IR", "2026-08-01T00:00:00Z"},
	{"a/y/z/6.json", 70 << 20, "STANDARD_IA", "2026-05-01T00:00:00Z"},
	{"e", 1, "STANDARD", "2026-11-01T00:00:00Z"},
	{"m/", 0, "STANDARD", "2026-01-01T00:00:00Z"},
	{"n/m/", 0, "", "2026-02-01T00:00:00Z"},
	{"q/r/8.tif", 2_000, "STANDARD", "2026-09-09T00:00:00Z"},
	{"top.bin", 70 << 20, "", "2026-11-10T00:00:00Z"},
}

// StoredPaths are the registered paths of storedObjects, with tags on
// some of them that the paths below inherit, and descriptions.
var StoredPaths = []string{
	`{"path":"a/","description":"atlas","tags":{"team":"maps","tier":"hot"},"refresh":false}`,
	`{"path":"a/b/","tags":{"tier":"cold"},"refresh":false}`,
	`{"path":"a/b/c/","tags":{"owner":"ana"},"refresh":false}`,
	`{"path":"a/x.txt","tags":{"tier":"warm"},"refresh":false}`,
	`{"path":"e/","description":"empty","refresh":false}`,
	`{"path":"n/m/","tags":{"owner":"bo"},"refresh":false}`,
}
