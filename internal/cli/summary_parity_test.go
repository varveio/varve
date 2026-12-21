// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

type fixedPatternsUsage struct {
	storage.StorageUsageSource
	summary pathshape.Summary
}

func (u fixedPatternsUsage) BucketPatterns(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathshape.Summary, error) {
	return u.summary, nil
}

// TestSummaryHTTPToCLIParity verifies the 6th leg of the differential matrix:
// a pathshape.Summary serialized through the HTTP server and reconstructed by
// the CLI tableSummary renders identically to direct pathshape.WriteTable.
func TestSummaryHTTPToCLIParity(t *testing.T) {
	ctx := t.Context()

	word := func(n int) string {
		b := []byte{'a', 'a', 'a', 'a'}
		for i := len(b) - 1; i >= 0; i-- {
			b[i] = byte('a' + n%26)
			n /= 26
		}
		return string(b)
	}

	cases := []struct {
		name  string
		files []pathshape.Example
		check func(t *testing.T, sum pathshape.Summary)
	}{
		{
			name: "counted_with_repeated_folders",
			files: func() []pathshape.Example {
				var out []pathshape.Example
				for s := range 8 {
					for f := range 20 {
						out = append(out, pathshape.Example{
							Key:  fmt.Sprintf("runs/sample_%s/report_%s.csv", word(s), word(f)),
							Size: 200,
						})
					}
				}
				for i := range 20 {
					out = append(out, pathshape.Example{Key: fmt.Sprintf("logs/2026-01-%02d.json", i+1), Size: 500})
				}
				out = append(out, pathshape.Example{Key: "README.md", Size: 1200})
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, sum pathshape.Summary) {
				folders := 0
				for _, r := range sum.Top {
					if r.Rule != nil && r.Rule.Folder != nil {
						folders++
					}
				}
				if sum.Abstain || folders != 1 {
					t.Fatalf("precondition failed: abstain=%v folderRows=%d", sum.Abstain, folders)
				}
			},
		},
		{
			name: "abstaining_with_omitted_largest",
			files: func() []pathshape.Example {
				out := []pathshape.Example{
					{Key: "alpha/one.bin", Size: 1000},
					{Key: "beta/two.bin", Size: 1000},
					{Key: "gamma/three.bin", Size: 1000},
					{Key: "delta/four.bin", Size: 1000},
					{Key: "z/" + strings.Repeat("x", pathshape.TemplateKeyBytes) + ".bin", Size: 2000},
				}
				slices.SortFunc(out, func(a, b pathshape.Example) int { return strings.Compare(a.Key, b.Key) })
				return out
			}(),
			check: func(t *testing.T, sum pathshape.Summary) {
				if !sum.Abstain || len(sum.Largest) == 0 || sum.Largest[0].Key != "" {
					t.Fatalf("precondition failed: abstain=%v largest=%+v", sum.Abstain, sum.Largest)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum, err := pathshape.Compute(ctx, func(emit func(string, int64) error) error {
				for _, f := range tc.files {
					if err := emit(f.Key, f.Size); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, sum)

			backend, closeRecord, err := service.OpenBackend(ctx, service.Home(filepath.Join(t.TempDir(), "home")), "test")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := closeRecord(); err != nil {
					t.Error(err)
				}
			})
			slug, region := "archive", "us-central1"
			added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{
				Provider:     storage.BucketProviderGCS,
				LocationType: new("region"),
				Name:         "fixture-gcs",
				Slug:         &slug,
				Region:       &region,
			})
			if err != nil {
				t.Fatal(err)
			}
			location, err := filepath.Abs("../service/testdata/gcs-objects")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := backend.Inventories.Import(ctx, added.ID(), storage.InventoryImportRequest{Location: location, Use: true}); err != nil {
				t.Fatal(err)
			}
			backend.Service = teststorage.New(recordStore(t, backend), storage.Machine{}, storage.Readers{Usages: fixedPatternsUsage{summary: sum}}, nil, nil)
			client, err := apiclient.Local(responsecheck.Handler(t, service.NewAPIHandler(backend)))
			if err != nil {
				t.Fatal(err)
			}

			resp, err := client.GetPathPatternsWithResponse(ctx, slug, nil)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				t.Fatalf("status=%d body=%s", resp.StatusCode(), resp.Body)
			}
			rebuilt := tableSummary(resp.JSON200, false)

			var directOut, wireOut strings.Builder
			opts := pathshape.TableOptions{View: pathshape.ViewLayouts}
			if err := pathshape.WriteTable(&directOut, sum, "archive:", "archive", opts); err != nil {
				t.Fatal(err)
			}
			if err := pathshape.WriteTable(&wireOut, rebuilt, "archive:", "archive", opts); err != nil {
				t.Fatal(err)
			}
			if directOut.String() != wireOut.String() {
				t.Fatalf("HTTP->CLI rendered table differs from direct WriteTable:\n--- direct ---\n%s\n--- wire ---\n%s",
					directOut.String(), wireOut.String())
			}
		})
	}
}
