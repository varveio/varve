// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
)

func TestShowBucketObjectCostBinary(t *testing.T) {
	const gib = 1 << 30
	const assumed = ". Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ"
	objects := []struct {
		path, class string
		size        int64
		amount      string
		label       string
	}{
		{"priced", "STANDARD_IA", 200 * gib, "2.500000", "$3"},
		{"tiered", "INTELLIGENT_TIERING", 100 * gib, "2.300000", "$2"},
		{"unpriced", "REGIONAL", 3 * gib, "", ""},
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-cost</Name><Prefix></Prefix><KeyCount>4</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`)
		for _, object := range objects {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>%s</StorageClass></Contents>`, object.path, object.size, object.class)
			if object.path == "priced" {
				// An exact object never includes keys that begin with its name.
				fmt.Fprint(w, `<Contents><Key>priced/child</Key><Size>1073741824</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>STANDARD</StorageClass></Contents>`)
			}
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	}))
	defer provider.Close()

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	binary := func(args ...string) string {
		t.Helper()
		process := varveProcess(t, string(home), args)
		var stdout, stderr bytes.Buffer
		process.Stdout, process.Stderr = &stdout, &stderr
		err := process.Run()
		if err != nil || (args[0] == "show" && stderr.Len() != 0) {
			t.Fatalf("%v: %v, stdout = %q, stderr = %q", args, err, stdout.String(), stderr.String())
		}
		return stdout.String()
	}
	binary("storage", "add", "s3://example-cost", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style")
	binary("inventory", "create", "archive", "--anonymous")
	for _, object := range objects {
		binary("register", "archive:"+object.path, "--no-refresh")
	}

	client, closeClient, err := connectTo(t, home, true)(t.Context(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeClient() })
	for _, object := range objects {
		t.Run(object.path, func(t *testing.T) {
			response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &object.path, Depth: new(0)})
			if err != nil {
				t.Fatal(err)
			}
			got := response.JSON200
			if got == nil || got.Kind == nil || *got.Kind != apiv1.EntryKindObject || got.EstimatedStorageCost == nil {
				t.Fatalf("usage report for %s = %s, want an object with a cost estimate", object.path, response.Body)
			}

			var amount *string
			var unpricedObjects, unpricedBytes, billable int64
			if object.amount == "" {
				unpricedObjects, unpricedBytes = 1, object.size
			} else {
				amount, billable = &object.amount, object.size
			}
			cost := got.EstimatedStorageCost
			if !reflect.DeepEqual(cost.MonthlyUsd, amount) || cost.BillableBytes != billable ||
				cost.UnpricedObjects != unpricedObjects || cost.UnpricedBytes == nil || *cost.UnpricedBytes != unpricedBytes {
				t.Fatalf("usage report for %s = %s, want monthly USD %q, %d billable bytes and %d unpriced objects (%d bytes)", object.path, response.Body, object.amount, billable, unpricedObjects, unpricedBytes)
			}
			if !reflect.DeepEqual(got.Subtree, apiv1.Measure{FileCount: new(int64(0)), SizeBytes: new(int64(0))}) ||
				got.Entry == nil || got.Entry.SizeBytes == nil || *got.Entry.SizeBytes != object.size ||
				len(got.Classes) != 1 {
				t.Fatalf("usage report for %s = %s, want empty subtree, an entry of %d bytes and one class", object.path, response.Body, object.size)
			}
			class := got.Classes[0]
			if class.StorageClass == nil || *class.StorageClass != object.class ||
				!reflect.DeepEqual(class.Subtree, apiv1.Measure{FileCount: new(int64(1)), SizeBytes: &object.size}) ||
				!reflect.DeepEqual(class.EstimatedStorageCost, *cost) {
				t.Fatalf("usage report class for %s = %s, want %s counting and pricing only this object", object.path, response.Body, object.class)
			}

			output := binary("show", "archive:"+object.path)
			var line string
			for row := range strings.SplitSeq(output, "\n") {
				if value, ok := strings.CutPrefix(row, "Cost:"); ok {
					line = strings.TrimSpace(value)
					break
				}
			}
			var want string
			if object.label != "" {
				want = object.label + " a month, storage only. Inventory as of " + got.ObservedAt.Time.UTC().Format("2006-01-02 15:04 UTC") + assumed
			}
			if line != want {
				t.Fatalf("show %s Cost line = %q, want %q", object.path, line, want)
			}
			const tierNote = "Intelligent-Tiering uses Frequent Access. A colder tier costs less."
			if strings.Contains(output, tierNote) != (object.class == "INTELLIGENT_TIERING") {
				t.Fatalf("show %s: unexpected tier note state in %q", object.path, output)
			}
			t.Logf("show %s:\n%s", object.path, output)
		})
	}
}
