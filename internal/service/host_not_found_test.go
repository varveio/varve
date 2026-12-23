// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAnUnresolvableHostIsNamedAtOnce adds S3 Buckets at an endpoint whose
// host does not exist, with path style and without. A live listing and a
// live refresh are STORAGE_UNREACHABLE with the reason host_not_found and
// the host the read is sent to, the endpoint's own or, without path style,
// the Bucket's under it; the listing an inventory starts ends failed with
// LISTING_FAILED, the same reason and the host; all of it well within the
// half minute swath's retries would spend. The host is of .invalid, which
// the tests' resolver answers as not found (swathtest.FixtureHosts), and the test
// runs with no proxy, which would resolve the host itself. Nothing is
// sent should a read get past that answer: no lookup reaches a DNS server
// (resolveNothing), and a listing child records its document and ends.
func TestAnUnresolvableHostIsNamedAtOnce(t *testing.T) {
	if !withoutProxy(t) {
		return
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "nobody")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "nothing")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	resolveNothing(t)

	const endpointHost = "minio.nonexistent.invalid"
	hosts := map[bool]string{true: endpointHost, false: "archive." + endpointHost}
	for _, pathStyle := range []bool{true, false} {
		readsNameHost(t, pathStyle, hosts[pathStyle])
	}
}

// readsNameHost adds an S3 Bucket archive at an endpoint of a host that
// does not exist, with pathStyle, and fails t unless its live listing, live
// refresh and inventory each fail at once naming host, the inventory
// without starting its listing child.
func readsNameHost(t *testing.T, pathStyle bool, host string) {
	t.Helper()

	arguments := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(recordArgumentsVariable, arguments)
	ctx := t.Context()
	record := openV1Record(t)
	endpoint := "https://minio.nonexistent.invalid:9000"
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{
		Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolS3), Settings: swathtest.NewStorageSettings(apiv1.NewS3Bucket{
			Bucket:      "archive",
			Region:      "lab",
			EndpointURL: &endpoint,
			PathStyle:   new(pathStyle),
		}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	want := map[string]any{"storage_id": id.String(), "reason": "host_not_found", "host": host}
	started := time.Now()

	_, err = record.backend.Explore.ListEntries(ctx, id, "", explore.EntriesRequest{Source: new(storage.EntrySourceLive), Limit: 100})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeStorageUnreachable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Errorf("path style %v: live listEntries = %v, want STORAGE_UNREACHABLE with details %v", pathStyle, err, want)
	}

	if _, err := record.Register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: "a/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	_, err = record.backend.Refresher.RefreshPath(ctx, id, "a/", storage.PathRefreshRequest{Source: new(storage.EntrySourceLive)})
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeStorageUnreachable || !reflect.DeepEqual(refusal.Details(), want) {
		t.Errorf("path style %v: live refresh = %v, want STORAGE_UNREACHABLE with details %v", pathStyle, err, want)
	}

	listed := record.ListInventory(t, created.Storage.ID)
	failure := listed.Error
	wantListing := map[string]any{"reason": "host_not_found", "host": host}
	if listed.Status != apiv1.InventoryStatusFailed || failure == nil || failure.Code != "LISTING_FAILED" || !reflect.DeepEqual(failure.Details, wantListing) {
		t.Errorf("path style %v: inventory = %s %+v, want failed with LISTING_FAILED and details %v", pathStyle, listed.Status, failure, wantListing)
	}
	if _, err := os.Stat(arguments); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("path style %v: the inventory's listing child was started (%v), want the listing refused before", pathStyle, err)
	}

	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("path style %v: the three reads took %s, want each to fail at once", pathStyle, elapsed)
	}
}

// resolveNothing makes every lookup of this process's resolver fail
// without asking a DNS server, until t ends, so a read that dials its host
// sends nothing. It changes the resolver of the whole process, and is for
// a test that runs alone in a child (withoutProxy).
func resolveNothing(t *testing.T) {
	resolver := net.DefaultResolver
	preferGo, dial := resolver.PreferGo, resolver.Dial
	resolver.PreferGo = true
	resolver.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("this test asks no DNS server")
	}
	t.Cleanup(func() { resolver.PreferGo, resolver.Dial = preferGo, dial })
}

// withoutProxy reports whether this process runs t with no proxy
// variables. http.ProxyFromEnvironment reads them once in a process, so in
// the test's own process it runs t again in a child of this binary without
// the environment's proxy variables, fails t unless the child ran and
// passed it, and is false.
func withoutProxy(t *testing.T) bool {
	t.Helper()

	const marker = "LOCAL_TEST_WITHOUT_PROXY"
	if os.Getenv(marker) == t.Name() {
		return true
	}

	proxyVariables := []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"}
	command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	for _, variable := range os.Environ() {
		if name, _, _ := strings.Cut(variable, "="); !slices.Contains(proxyVariables, name) {
			command.Env = append(command.Env, variable)
		}
	}
	command.Env = append(command.Env, marker+"="+t.Name())

	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "--- PASS: "+t.Name()) {
		t.Fatalf("the child that runs %s: %v\n%s", t.Name(), err, output)
	}
	return false
}
