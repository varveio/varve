// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// roundTrip encodes rules and loads them again.
func roundTrip(t *testing.T, rules *Rules) *Rules {
	t.Helper()
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Rules
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	return &loaded
}

// Rules encoded and loaded again count every file of their scope as the
// rules learned do, and, learned from a sample that holds the scope
// whole, as Compute does: on the pinned inventories, on a scope below the
// root whose keys are eligible only there, and on rules with repeated
// folders.
func TestLoadedRulesCountAlike(t *testing.T) {
	type scope struct {
		name, prefix string
		files        []file
	}
	var scopes []scope
	for _, name := range []string{"1000G_2504_high_coverage", "data", "release", "bids", "cmip6"} {
		files, prefixes := pinnedFiles(t, name)
		for _, prefix := range prefixes {
			if n := strings.Count(prefix, "/"); n <= 1 {
				scopes = append(scopes, scope{name, prefix, files})
			}
		}
	}
	prefix, awkward := awkwardScope()
	scopes = append(scopes, scope{"awkward", prefix, awkward})
	var sarek []file
	for _, x := range sarekReports() {
		sarek = append(sarek, file{x.Key, x.Size})
	}
	scopes = append(scopes, scope{"sarek", "", sortedFiles(sarek)})
	var samples []file
	for _, name := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord"} {
		samples = append(samples, file{name + "/aligned.bam", 9000})
		for j, r := range qcReport(30) {
			samples = append(samples, file{name + "/qc/" + r, int64(700 + j)})
		}
	}
	scopes = append(scopes, scope{"samples", "", sortedFiles(samples)})
	for _, f := range layoutFixtures {
		scopes = append(scopes, scope{"layout " + f.name, "", fixtureFiles(t, f.name)})
	}

	ctx := context.Background()
	folders, baselines := 0, 0
	for _, sc := range scopes {
		for _, limit := range []int{512, InferenceSampleK} {
			s := NewSampler(limit)
			for _, f := range sc.files {
				if strings.HasPrefix(f.key, sc.prefix) {
					feed(t, s, []file{f})
				}
			}
			rules, err := Learn(ctx, s, sc.prefix)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(rules.models, func(m *model) bool { return m.folder != nil }) {
				folders++
			}
			if len(rules.baseline) > 0 {
				baselines++
			}
			scan := func(add func(string, int64) error) error {
				for _, f := range sc.files {
					if strings.HasPrefix(f.key, sc.prefix) {
						if err := add(f.key, f.size); err != nil {
							return err
						}
					}
				}
				return nil
			}
			learned, err := rules.Recount(ctx, scan, int64(len(sc.files)))
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := roundTrip(t, rules).Recount(ctx, scan, int64(len(sc.files)))
			if err != nil {
				t.Fatal(err)
			}
			if encode(t, loaded) != encode(t, learned) {
				t.Fatalf("%s:%s at %d: loaded rules count otherwise:\n%s\n%s", sc.name, sc.prefix, limit, encode(t, loaded), encode(t, learned))
			}
			if !s.complete() {
				continue
			}
			want, err := Compute(ctx, scopeScan(sc.files, sc.prefix))
			if err != nil {
				t.Fatal(err)
			}
			if encode(t, loaded) != encode(t, want) {
				t.Fatalf("%s:%s: loaded rules count otherwise than Compute:\n%s\n%s", sc.name, sc.prefix, encode(t, loaded), encode(t, want))
			}
		}
	}
	if folders == 0 || baselines == 0 {
		t.Fatalf("%d rules had repeated folders, %d rows of file names beside them", folders, baselines)
	}
}

func sortedFiles(files []file) []file {
	out := slices.Clone(files)
	slices.SortFunc(out, func(a, b file) int { return strings.Compare(a.key, b.key) })
	return out
}

// The encoding of rules is stable: a change to it takes another format.
func TestRulesEncoding(t *testing.T) {
	s := NewSampler(64)
	for i := range 6 {
		feed(t, s, []file{{fmt.Sprintf("runs/run-%02d/out.csv", i), 10}})
	}
	rules, err := Learn(context.Background(), s, "runs/")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"format":2,"algorithm_version":"sample-frozen-9","prefix":"runs/","rows":[{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"out.csv"}],"fixed":[""]},"captures":[null]}],"baseline":null,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	if string(data) != want {
		t.Fatalf("encoding changed:\n%s", data)
	}
	for _, bad := range []string{
		strings.Replace(want, `"format":2`, `"format":1`, 1),
		strings.Replace(want, `"prefix":"runs/"`, `"prefix":"runs"`, 1),
		strings.Replace(want, `"captures":[null]`, `"captures":[]`, 1),
	} {
		var loaded Rules
		if err := json.Unmarshal([]byte(bad), &loaded); err == nil {
			t.Fatalf("loaded %s", bad)
		}
	}
	var loaded Rules
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	if _, err := loaded.Summarize(context.Background(), s); err == nil {
		t.Fatal("loaded rules summarized a sample")
	}
}

// Stored rules that no count could apply are refused when loaded, not
// counted: a capture mark without a kind, captures that the fixed values
// do not match, alternatives and repeated folders that do not fit them.
func TestMalformedRulesAreRefused(t *testing.T) {
	const good = `{"format":2,"algorithm_version":"sample-frozen-9","prefix":"","rows":[%s],"baseline":null,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	for _, row := range []string{
		`{"rule":{"segments":[{"shape":"x\u0000"}],"fixed":[]},"captures":[]}`,
		`{"rule":{"segments":[{"shape":"x\u0000"}],"fixed":[""]},"captures":[null]}`,
		`{"rule":{"segments":[{"shape":"x\u0000Z.txt"}],"fixed":[""]},"captures":[null]}`,
		`{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"\u0000q.csv"}],"fixed":[""]},"captures":[null]}`,
		`{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"out.csv"}],"alternative_segments":[[{"shape":"run-\u0000q"},{"shape":"\u0000q.csv"}]],"fixed":[""]},"captures":[null]}`,
		`{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"out.csv"}],"alternative_segments":[[{"shape":"\u0000q.csv"}]],"fixed":[""]},"captures":[null]}`,
		`{"rule":{"segments":[{"shape":"\u0000q\u0000q","category":"lower"},{"shape":"out.csv"}],"fixed":["",""]},"captures":[null,null]}`,
		`{"rule":{"segments":[{"shape":"\u0000q"}],"fixed":["","","","","","","","","","","","","","","","","",""]},"captures":[null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]}`,
		`{"rule":{"segments":null,"fixed":["",""],"folder":{"parent":"","key":"day","names":["x","y"],"inner":[],"tails":["a.txt"]}},"captures":[null,null]}`,
		`{"rule":{"segments":null,"fixed":[""],"folder":{"parent":"","names":["x","y"],"inner":[],"tails":["a.txt"]}},"captures":[null]}`,
		`{"rule":{"segments":null,"fixed":["",""],"folder":{"parent":"p\u0000q/","names":["x","y"],"inner":[],"tails":["a.txt"]}},"captures":[null,null]}`,
		`{"rule":{"segments":null,"fixed":["",""],"folder":{"parent":"","names":["x","y"],"inner":["\u0000q"],"tails":["\u0000q/a.txt"]}},"captures":[null,null]}`,
	} {
		var loaded Rules
		if err := json.Unmarshal([]byte(fmt.Sprintf(good, row)), &loaded); err == nil {
			t.Errorf("loaded %s", row)
		}
	}
	var loaded Rules
	row := `{"rule":{"segments":null,"fixed":["","",""],"folder":{"parent":"","key":"day","names":["day=1","day=2"],"inner":["\u0001"],"tails":["\u0001/a.txt"]}},"captures":[null,null,null]}`
	if err := json.Unmarshal([]byte(fmt.Sprintf(good, row)), &loaded); err != nil {
		t.Fatal(err)
	}
}
