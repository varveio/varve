// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/service"
)

// duRunner runs the command line against a record in home through the
// production backend: run fails the test on an exit other than 0 and
// gives standard error.
func duRunner(t *testing.T) (service.Home, func(*testing.T, io.Writer, ...string) string) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	record := &testRecord{home: home}
	connect := record.connect
	read, write := connect(service.OpenReadBackend), connect(service.OpenBackend)
	run := func(t *testing.T, stdout io.Writer, args ...string) string {
		t.Helper()
		var stderr bytes.Buffer
		root := New(read, write, stdout, &stderr, BuildInfo{}, Runners{})
		if status := Run(t.Context(), root, args); status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, &stderr)
		}
		return stderr.String()
	}

	return home, run
}

// TestUsageLargestTimesAfterAPrefixRefresh checks the server's answer
// through the local client: after a refresh of a registered prefix, the
// largest items under it carry the refresh's time and every other item
// the listing's. No test of internal/service holds this rule; it belongs
// there. TestDuDrawsTheView checks how du prints such an answer.
func TestUsageLargestTimesAfterAPrefixRefresh(t *testing.T) {
	home, run := duRunner(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>fixture-bucket</Name><Prefix>%s</Prefix><IsTruncated>false</IsTruncated>`, prefix)
		for _, item := range []struct {
			key  string
			size int
		}{
			{"fresh/a", 2048},
			{"fresh/b", 2048},
			{"older/a", 1024},
		} {
			if strings.HasPrefix(item.key, prefix) {
				fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`, item.key, item.size)
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer endpoint.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive",
		"--s3-region", "us-east-1", "--endpoint-url", endpoint.URL, "--s3-path-style", "--anonymous", "--live-listing")
	run(t, io.Discard, "register", "archive:fresh/", "--no-refresh")
	run(t, io.Discard, "inventory", "create", "archive")
	var refreshed bytes.Buffer
	run(t, &refreshed, "refresh", "archive:fresh/", "-o", "json")
	var refresh apiv1.RefreshResult
	if err := json.Unmarshal(refreshed.Bytes(), &refresh); err != nil {
		t.Fatal(err)
	}

	backend, closeRecord, err := service.OpenReadBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRecord() }()
	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	params := apiv1.GetUsageParams{Depth: new(0), View: new(apiv1.UsageViewLargest)}
	response, err := client.GetUsageWithResponse(t.Context(), "archive", &params)
	if err != nil {
		t.Fatal(err)
	}
	answer := response.JSON200
	if answer == nil || answer.Largest == nil {
		t.Fatalf("usage report has no largest entries: %s", response.Body)
	}

	dates := make(map[string]*apiv1.Timestamp)
	for _, row := range *answer.Largest {
		dates[row.Path] = row.ObservedAt
	}
	for _, key := range []string{"fresh/", "fresh/a", "fresh/b", "older/", "older/a", ""} {
		want := answer.ObservedAt.Time
		if strings.HasPrefix(key, "fresh/") {
			want = refresh.ObservedAt.Time
		}
		if got := dates[key]; got == nil || !got.Equal(want) {
			t.Errorf("largest entry %q observed at %v, want %v", key, got, want)
		}
	}
}

// TestAnonymousBucketCommands checks, through the local client, that the
// requests --anonymous makes reach the provider without credentials,
// including an explicit first reading in a batch. internal/service tests
// this only for the public-bucket reads (public_bucket_test.go); the rule
// belongs there.
func TestAnonymousBucketCommands(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	_, run := duRunner(t)
	var requests atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" || r.URL.Query().Has("X-Amz-Credential") {
			t.Error("provider received credentials")
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style")
	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte(`{"items":[{"path":"batch/","refresh":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"du", "archive:"}, {"patterns", "archive:"}, {"ls", "archive:"}, {"register", "archive:first/"}, {"edit", "archive:second/", "-d", "description"}, {"tag", "archive:third/", "site=lab"}, {"register", "archive:", "-f", file}} {
		before := requests.Load()
		run(t, io.Discard, append(args, "--anonymous")...)
		if requests.Load() == before {
			t.Errorf("%s made no provider request", args)
		}
	}
}

// TestDuLiveBucketClasses checks, through the local client, a live read
// of a Bucket at an S3-compatible endpoint, with and without credentials:
// the same classes, a GLACIER object billed at its 40 KiB minimum and an
// assumed price basis. internal/service tests these rules only for reads
// from an inventory (usage_cost_test.go, swath_usage_test.go); this
// belongs there.
func TestDuLiveBucketClasses(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	_, run := duRunner(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<ListBucketResult><Contents><Key>a</Key><Size>9</Size><StorageClass>GLACIER</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	run(t, io.Discard, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style")
	for _, format := range []string{"json", "tsv"} {
		var previous string
		for _, mode := range []string{"--live", "--anonymous"} {
			var out bytes.Buffer
			run(t, &out, "du", "archive:", mode, "--by", "class", "-o", format)
			body := out.String()
			if format == "json" {
				var usage apiv1.PathUsage
				if err := json.Unmarshal(out.Bytes(), &usage); err != nil {
					t.Fatal(err)
				}
				cost := usage.EstimatedStorageCost
				if len(usage.Classes) != 1 || usage.Classes[0].Subtree.SizeBytes == nil || *usage.Classes[0].Subtree.SizeBytes != 9 ||
					cost == nil || cost.MonthlyUsd == nil || cost.BillableBytes != 9+40*1024 || cost.PriceBasis == nil || *cost.PriceBasis != apiv1.PriceBasisAssumed {
					t.Fatalf("%s classes or cost: %s", mode, body)
				}
				data, err := json.Marshal(usage.Classes)
				if err != nil {
					t.Fatal(err)
				}
				body = string(data)
			}
			if !strings.Contains(body, "GLACIER") || previous != "" && body != previous {
				t.Errorf("%s %s classes %q, previous %q", mode, format, body, previous)
			}
			previous = body
		}
	}
}
