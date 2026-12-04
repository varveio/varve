// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestQueryPathsLongFilters answers filters with more values and keys than
// SQLite takes bound values or expression depth for, sorted by path and by
// a value across a Filesystem and a Bucket, and keeps each tag rule.
func TestQueryPathsLongFilters(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas","stage":"raw"},"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"tags":{"project":"other"},"refresh":false`)
	record.register(t, "archive", "runs/", `,"tags":{"project":"atlas","stage":"raw"},"refresh":false`)
	record.register(t, "archive", "runs/42", `,"refresh":false`)

	values := make([]string, 40000)
	for index := range values {
		values[index] = fmt.Sprintf(`"v%d"`, index)
	}
	list := strings.Join(values, ",")
	keys := make([]string, 1500)
	tags := make([]string, 1500)
	for index := range keys {
		keys[index] = fmt.Sprintf(`"k%d"`, index)
		tags[index] = fmt.Sprintf(`"k%d":["a"]`, index)
	}

	for _, sort := range []string{"path", "size_bytes"} {
		for filter, want := range map[string]string{
			`"effective_tags":{"project":[` + list + `,"atlas"]},"tags":{"stage":[` + list + `,"raw"]}`: "atlas,runs/",
			`"effective_tags":{"project":[` + list + `,"atlas"]}`:                                       "atlas,runs/,runs/42",
			`"missing_tags":[` + strings.Join(keys, ",") + `,"stage"]`:                                  ",",
			`"tags":{` + strings.Join(tags, ",") + `,"stage":["raw"]}`:                                  "",
			`"effective_tags":{` + strings.Join(tags, ",") + `,"project":["atlas"]}`:                    "",
		} {
			got := record.query(t, `{"filter":{`+filter+`},"sort":"`+sort+`"}`)
			listed := []string{}
			for _, item := range got.Items {
				listed = append(listed, item.Path)
			}
			slices.Sort(listed)
			if strings.Join(listed, ",") != want {
				t.Fatalf("sort %s, filter %.80s = %v", sort, filter, listed)
			}
		}
	}
}

// TestQueryPathsAcrossManyStorages sorts by a value across more storages
// than SQLite takes bound values for if every term were bound for each.
func TestQueryPathsAcrossManyStorages(t *testing.T) {
	record := newQueryRecord(t)
	region := "us-east-1"
	for index := range 220 {
		slug := fmt.Sprintf("archive-%d", index)
		addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Region: &region})
	}
	terms := make([]string, 32)
	for index := range terms {
		terms[index] = `"t"`
	}

	got := record.query(t, `{"filter":{"terms":[`+strings.Join(terms, ",")+`]},"sort":"size_bytes"}`)
	if got.Total != 0 {
		t.Fatalf("total %d", got.Total)
	}
}
