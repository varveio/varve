// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/storage"
)

// stepLake is a record with the Bucket lake, read live through a provider
// of the objects of keys, which a test may change. Its run returns
// standard output and standard error of a command that exits 0.
func stepLake(t *testing.T) (put func(key string), run func(args ...string) (string, string)) {
	t.Helper()
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	var mu sync.Mutex
	keys := []string{"p/a.dat", "p/b.dat", "q/c.dat"}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		prefix := r.URL.Query().Get("prefix")
		fmt.Fprintf(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>lake-bucket</Name><Prefix>%s</Prefix><IsTruncated>false</IsTruncated>`, prefix)
		for _, key := range keys {
			if strings.HasPrefix(key, prefix) {
				fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2025-01-01T00:00:00Z</LastModified><ETag>"e"</ETag><Size>10</Size><StorageClass>STANDARD</StorageClass></Contents>`, key)
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	t.Cleanup(provider.Close)

	_, connect := openLocalTestClient(t)
	run = func(args ...string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if exit := cli.Run(t.Context(), cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{}), args); exit != 0 {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, exit, &stdout, &stderr)
		}
		return stdout.String(), stderr.String()
	}
	put = func(key string) {
		mu.Lock()
		defer mu.Unlock()
		keys = append(keys, key)
		slices.Sort(keys)
	}

	run("storage", "add", "s3://lake-bucket", "--slug", "lake", "--s3-region", "us-east-1", "--endpoint-url", provider.URL, "--s3-path-style", "--anonymous")
	return put, run
}

// ownerFigured reports whether the value dana of owner, which the paths of
// target alone have, has figures in find --group-by: a file count and no
// path that adds no figure of its own or adds a lower bound.
func ownerFigured(t *testing.T, run func(args ...string) (string, string), target string) bool {
	t.Helper()
	stdout, _ := run("find", target, "--group-by", "owner", "-o", "json")
	var answer apiv1.PathQueryResult
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("find %s: %v: %s", target, err, stdout)
	}
	for _, value := range answer.Groups["owner"].Values {
		if value.Value != nil && fmt.Sprint(*value.Value) == "dana" {
			return value.FileCount != nil && value.UnobservedCount+value.UncountedCount+value.CountedAboveCount+value.TruncatedCount == 0
		}
	}
	t.Fatalf("find %s: no value dana: %s", target, stdout)
	return false
}

// A path of a managed inventory's Bucket refreshed live while no inventory
// was in use, after the listing ended: a count keeps the newer
// observation, so it does not give the path figures, and neither find's
// note nor show's Cost line of a path above a read prints the count.
func TestNoCountForAPathRefreshedAfterAManagedListing(t *testing.T) {
	read := storage.UsageReadLimit
	t.Cleanup(func() { storage.UsageReadLimit = read })
	_, run := stepLake(t)
	run("register", "lake:p/", "--tag", "owner=dana", "--no-refresh")
	run("inventory", "create", "lake")
	stdout, _ := run("storage", "show", "lake", "-o", "json")
	var lake apiv1.Storage
	if err := json.Unmarshal([]byte(stdout), &lake); err != nil || lake.InventoryID == nil {
		t.Fatalf("storage show: %v: %s", err, stdout)
	}
	run("storage", "edit", "lake", "--no-inventory")
	run("refresh", "lake:p/")
	run("inventory", "use", *lake.InventoryID)

	if _, stderr := run("find", "lake:p/", "--group-by", "owner"); strings.Contains(stderr, "inventory count") {
		t.Errorf("find prints a count for a path the count leaves measured after the listing: %s", stderr)
	}
	storage.UsageReadLimit = 1
	if stdout, _ := run("show", "lake:p/"); !strings.Contains(stdout, "not counted") || strings.Contains(stdout, "; run ") {
		t.Errorf("show of a path above a read the count leaves measured after the listing: want no step on its Cost line, got\n%s", stdout)
	}
	storage.UsageReadLimit = read
	if run("inventory", "count", "lake"); ownerFigured(t, run, "lake:p/") {
		t.Fatal("the count gives p/ figures: the sequence does not make the path this test is of")
	}
}

// A path registered with no refresh after a managed inventory whose
// figures were never counted: one refresh does not count them, so show's
// Cost line gives no step. Once they are counted, a path registered so
// gets the refresh, which gives it figures.
func TestShowGivesNoRefreshInAnUncountedBucket(t *testing.T) {
	put, run := stepLake(t)
	run("inventory", "create", "lake")
	put("new/n1.dat")
	run("register", "lake:new/", "--tag", "owner=dana", "--no-refresh")

	if stdout, _ := run("show", "lake:new/"); !strings.Contains(stdout, "registered after it") || strings.Contains(stdout, "; run ") {
		t.Errorf("show of a path registered after a listing never counted: want no step on its Cost line, got\n%s", stdout)
	}
	if run("refresh", "lake:new/"); ownerFigured(t, run, "lake:new/") {
		t.Fatal("the refresh gives new/ figures: the sequence does not make the path this test is of")
	}

	run("inventory", "count", "lake")
	put("later/n2.dat")
	run("register", "lake:later/", "--tag", "owner=dana", "--no-refresh")
	stdout, _ := run("show", "lake:later/")
	if !strings.Contains(stdout, "registered after it; run varve refresh lake:later/") {
		t.Fatalf("show of a path registered after a counted listing: want the refresh on its Cost line, got\n%s", stdout)
	}
	if run("refresh", "lake:later/"); !ownerFigured(t, run, "lake:later/") {
		t.Error("the refresh show prints leaves later/ with no figures")
	}
}
