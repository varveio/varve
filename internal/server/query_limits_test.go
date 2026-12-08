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

// TestQueryPathsLongFilters answers the longest queries filter.query
// takes, with as many values and keys as fit, sorted by path and by a
// value across a Filesystem and a Bucket, and keeps each tag rule and
// each kind of attribute value.
func TestQueryPathsLongFilters(t *testing.T) {
	record := newQueryRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas","stage":"raw"},"attributes":{"n":7,"s":"id7"},"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"tags":{"project":"other"},"refresh":false`)
	record.register(t, "archive", "runs/", `,"tags":{"project":"atlas","stage":"raw"},"refresh":false`)
	record.register(t, "archive", "runs/42", `,"attributes":{"n":"7","s":"x7"},"refresh":false`)

	// values are as many values of format as fit in length characters.
	values := func(format string, length int) string {
		var list []string
		for index := 0; len(strings.Join(list, ","))+8 < length; index++ {
			list = append(list, fmt.Sprintf(format, index))
		}
		return strings.Join(list, ",")
	}
	terms := func(format string) string {
		list := make([]string, 31)
		for index := range list {
			list[index] = fmt.Sprintf(format, index)
		}
		return strings.Join(list, " ")
	}

	for _, sort := range []string{"path", "file_size"} {
		for query, want := range map[string]string{
			"project:" + values("v%d", 2000) + ",atlas direct:stage:" + values("v%d", 2000) + ",raw": "atlas,runs/",
			"project:" + values("v%d", 4080) + ",atlas":                                              "atlas,runs/,runs/42",
			"@n:" + values("%d", 4090):                                                               "atlas,runs/42",
			"@s:" + values("id%d", 4090):                                                             "atlas",
			"@s:" + values("q%d*", 4080) + ",x*":                                                     "runs/42",
			"@s:" + values("id%d", 4070) + " -path:zz":                                               "atlas",
			terms("-k%d:*") + " -stage:*":                                                            ",",
			terms("direct:k%d:a") + " direct:stage:raw":                                              "",
			terms("k%d:a") + " project:atlas":                                                        "",
		} {
			if len(query) > 4096 {
				t.Fatalf("a query of %d characters", len(query))
			}
			got := record.query(t, `{"filter":{"query":"`+query+`"},"sort":"`+sort+`"}`)
			listed := []string{}
			for _, item := range got.Items {
				listed = append(listed, item.Path)
			}
			slices.Sort(listed)
			if strings.Join(listed, ",") != want {
				t.Fatalf("sort %s, query %.80s = %v", sort, query, listed)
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
	terms := strings.TrimSpace(strings.Repeat("t ", 32))

	got := record.query(t, `{"filter":{"query":"`+terms+`"},"sort":"file_size"}`)
	if got.Total != 0 {
		t.Fatalf("total %d", got.Total)
	}
}
