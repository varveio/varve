// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
)

// A summary kept in the record and loaded again renders as it did and
// encodes as it did: the counted summaries of the pinned inventories'
// folders, and estimates of them.
func TestStoredSummary(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		files, prefixes := pinnedFiles(t, name)
		for _, prefix := range prefixes {
			if strings.Count(prefix, "/") > 1 {
				continue
			}
			counted, err := Compute(ctx, scopeScan(files, prefix))
			if err != nil {
				t.Fatal(err)
			}
			s := NewSampler(128)
			for _, f := range files {
				if strings.HasPrefix(f.key, prefix) {
					feed(t, s, []file{f})
				}
			}
			rules, err := Learn(ctx, s, prefix)
			if err != nil {
				t.Fatal(err)
			}
			estimated, err := rules.Summarize(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			for _, summary := range []Summary{counted, estimated} {
				data, err := EncodeStored(summary)
				if err != nil {
					t.Fatal(err)
				}
				loaded, err := DecodeStored(data)
				if err != nil {
					t.Fatal(err)
				}
				again, err := EncodeStored(loaded)
				if err != nil || !bytes.Equal(again, data) {
					t.Fatalf("%s:%s encodes otherwise once loaded:\n%s\n%s", name, prefix, again, data)
				}
				if summary.Inference.Estimate != nil {
					// The record keeps the rules apart.
					summary.Top = slices.Clone(summary.Top)
					for i := range summary.Top {
						summary.Top[i].Rule = nil
					}
					if encode(t, loaded) != encode(t, summary) {
						t.Fatalf("%s:%s estimate loads otherwise", name, prefix)
					}
					continue
				}
				var want, got bytes.Buffer
				if err := WriteTable(&want, summary, "x", "fixture", TableOptions{Fields: true, All: true}); err != nil {
					t.Fatal(err)
				}
				if err := WriteTable(&got, loaded, "x", "fixture", TableOptions{Fields: true, All: true}); err != nil {
					t.Fatal(err)
				}
				if got.String() != want.String() {
					t.Fatalf("%s:%s renders otherwise once loaded:\n%s\n%s", name, prefix, got.String(), want.String())
				}
			}
		}
	}
}
