// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

func TestDu(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	var usageQuery url.Values
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			handler := service.NewAPIHandler(backend)
			client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/usage") {
					usageQuery = r.URL.Query()
				}
				handler.ServeHTTP(w, r)
			}))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	read, write := connect(service.OpenReadBackend), connect(service.OpenBackend)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		root := cli.New(read, write, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		status := cli.Run(t.Context(), root, args)
		return status, stdout.String(), stderr.String()
	}
	success := func(t *testing.T, args ...string) (string, string) {
		t.Helper()
		status, stdout, stderr := run(args...)
		if status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
		return stdout, stderr
	}

	stdout, _ := success(t, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "--no-live-listing", "-o", "json")
	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(stdout), &added); err != nil {
		t.Fatal(err)
	}
	bucketID, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("no inventory", func(t *testing.T) {
		status, stdout, stderr := run("du", "archive:")
		want := "error: archive is not read live\n  to allow live reads: varve storage edit archive --live-listing\n"
		if status != 1 || stdout != "" || stderr != want {
			t.Fatalf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}
	})

	// Reuse the production import's fixture, including a classless object.
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, extid.StorageID{ID: bucketID}, fixture); err != nil {
		t.Fatal(err)
	}

	folders := []string{"Inventory", "PATH", "archive:", "ia/", "mixed/", "keep/"}
	classes := []string{"Inventory", "CLASS", "STANDARD_IA", "STANDARD", "GLACIER", "ONEZONE_IA", "—"}
	for _, tc := range []struct {
		name  string
		args  []string
		want  []string
		depth string
		sort  string
	}{
		{"default depth", nil, folders, "1", ""},
		{"depth two", []string{"-d", "2"}, nil, "2", ""},
		{"classes", []string{"--by", "class"}, classes, "0", ""},
		{"sort size", []string{"--sort", "size"}, folders, "1", "size"},
		{"sort cost", []string{"--sort", "cost"}, nil, "1", "cost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usageQuery = nil
			stdout, stderr := success(t, append([]string{"du", "archive:"}, tc.args...)...)
			if usageQuery.Get("depth") != tc.depth || usageQuery.Get("sort") != tc.sort {
				t.Fatalf("usage report query = %v, want depth %s and sort %q", usageQuery, tc.depth, tc.sort)
			}
			if tc.want != nil {
				var labels []string
				for line := range strings.SplitSeq(strings.TrimSuffix(stdout, "\n"), "\n") {
					labels = append(labels, strings.Fields(line)[0])
				}
				if !slices.Equal(labels, tc.want) {
					t.Fatalf("row order = %v, want %v\n%s", labels, tc.want, stdout)
				}
			}
			if !strings.Contains(stdout, "COST/MO") || strings.Count(stderr, " list prices, in USD; bills and savings may differ.") != 1 {
				t.Fatalf("missing cost column or estimate note\n%s\n%s", stdout, stderr)
			}
		})
	}

	t.Run("query", func(t *testing.T) {
		usageQuery = nil
		success(t, "du", "archive:", "-t", "owner=ana", "-t", "ext=b o", "-t", "owner=bo", "-q", "ext:csv")
		if got, want := usageQuery.Get("query"), `owner:"ana","bo" "ext":"b o" ext:csv`; got != want {
			t.Fatalf("query = %q, want %q", got, want)
		}
	})
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-q", "ext:csv path:x"}, "path: is not read for files"},
		{[]string{"-t", "owner="}, `--tag: a value of "owner" is empty`},
		{[]string{"-t", "owner=a\x00b"}, `--tag: a value of "owner" holds U+0000`},
		{[]string{"-t", "owner=a\xffb"}, `--tag needs KEY=VALUE, got "owner=a\xffb"`},
	} {
		t.Run("refused "+strings.Join(tc.args, " "), func(t *testing.T) {
			usageQuery = nil
			status, _, stderr := run(append([]string{"du", "archive:"}, tc.args...)...)
			if status == 0 || !strings.Contains(stderr, tc.want) || usageQuery != nil {
				t.Fatalf("exit %d, sent %v, stderr %q", status, usageQuery, stderr)
			}
		})
	}

	t.Run("tsv", func(t *testing.T) {
		stdout, stderr := success(t, "du", "archive:", "-d", "0", "-o", "tsv")
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 2 || stderr != "" {
			t.Fatalf("stdout %q, stderr %q", stdout, stderr)
		}
		fields := strings.Split(lines[1], "\t")
		if len(fields) != 13 || fields[2] != "12" || fields[3] != "335650" || fields[8] != "1" || fields[10] != "provider" || fields[11] != "0" || fields[12] != "0" {
			t.Fatalf("unexpected raw figures: %q", fields)
		}
	})

	t.Run("json", func(t *testing.T) {
		stdout, stderr := success(t, "du", "archive:", "-d", "0", "-o", "json")
		var usage apiv1.PathUsage
		if err := json.Unmarshal([]byte(stdout), &usage); err != nil {
			t.Fatal(err)
		}
		if stderr != "" || usage.Subtree.FileCount == nil || *usage.Subtree.FileCount != 12 || len(usage.Children) != 0 || len(usage.Classes) != 5 {
			t.Fatalf("stdout %s, stderr %q", stdout, stderr)
		}
	})
}

// useFixture records the complete S3 listing at location as an inventory
// of the Bucket id and puts it in use through the v1 API. The v1 import
// refuses an S3 listing, whose manifest cannot show which account's Bucket
// it lists, so the inventory is recorded as an import would record it.
func useFixture(ctx context.Context, home service.Home, id extid.StorageID, location string) error {
	return useFixtureCoverage(ctx, home, id, location, storage.InventoryCoverageFull)
}

// useFixtureCoverage is useFixture with the inventory's coverage.
func useFixtureCoverage(ctx context.Context, home service.Home, id extid.StorageID, location string, coverage storage.InventoryCoverage) error {
	manifest, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		return err
	}
	var listed struct {
		Extensions struct {
			Swath struct {
				Coverage struct {
					Started  time.Time `json:"listing_started_at"`
					Finished time.Time `json:"listing_finished_at"`
				} `json:"coverage"`
				Bytes int64 `json:"committed_object_bytes"`
			} `json:"swath"`
		} `json:"extensions"`
		Parts []struct {
			Rows int64 `json:"rows"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(manifest, &listed); err != nil {
		return err
	}
	var rows int64
	for _, part := range listed.Parts {
		rows += part.Rows
	}
	swath := listed.Extensions.Swath
	digest := sha256.Sum256(manifest)
	inventoryID, err := extid.NewPayload(time.Now(), rand.Reader)
	if err != nil {
		return err
	}

	backend, closeRecord, err := service.OpenBackend(ctx, home, "test")
	if err != nil {
		return err
	}
	store, err := recordStore(backend)
	if err != nil {
		return errors.Join(err, closeRecord())
	}
	_, _, err = store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  id,
		Location:   location,
		ImportedAt: time.Now().UTC(),
		Result: storage.InventoryResult{
			Coverage:          coverage,
			FileCount:         &rows,
			SizeBytes:         &swath.Bytes,
			ListingStartedAt:  &swath.Coverage.Started,
			ListingFinishedAt: swath.Coverage.Finished,
			ManifestSHA256:    hex.EncodeToString(digest[:]),
		},
	})
	if err != nil {
		return errors.Join(err, closeRecord())
	}

	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		return errors.Join(err, closeRecord())
	}
	patch := apiv1.StoragePatch{InventoryID: wire.Of(extid.NewInventoryID(inventoryID).String())}
	updated, err := client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, id.String(), nil, patch)
	if err == nil && (updated.JSON200 == nil || updated.JSON200.InventoryID == nil) {
		err = fmt.Errorf("put the inventory in use: %d %s", updated.StatusCode(), updated.Body)
	}
	return errors.Join(err, closeRecord())
}

// recordStore is the record's own store, which service.OpenBackend
// composes backend over, for writes the API does not make.
func recordStore(backend server.Backend) (*sqlite.Store, error) {
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		return nil, fmt.Errorf("backend reads %T, not the record's own store", backend.Store)
	}
	return store, nil
}
