// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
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
	// Every listing of repeated folders that the tests build, so that a
	// check on loading never refuses rules that discovery learns.
	for name, keys := range map[string][]Example{
		"skewed snapshots": skewedSnapshots(),
		"methylseq":        methylseqLike(),
		"public":           publicListing(),
		"overlap":          overlapListing(),
		"empty member":     reportsWithAnEmptyMember(),
		"displacing":       displacingFolders(),
	} {
		var files []file
		for _, x := range keys {
			files = append(files, file{x.Key, x.Size})
		}
		scopes = append(scopes, scope{name, "", sortedFiles(files)})
	}
	// Repeated folders whose parents, keys, member names and files hold
	// control characters, the member's own mark of a relative shape
	// (ownName) among them.
	for seed := range uint64(20) {
		files := repeatedFolders(rand.New(rand.NewPCG(seed, 5)), "ab\x01\x02\x1f\x7fz9")
		scopes = append(scopes, scope{fmt.Sprintf("control %d", seed), "", files})
	}

	ctx := context.Background()
	folders, baselines, marked := 0, 0, 0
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
			if slices.ContainsFunc(rules.models, func(m *model) bool {
				return m.folder != nil && strings.Contains(m.folder.Parent+m.folder.Key+strings.Join(m.folder.Names, "/"), ownName)
			}) {
				marked++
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
	if folders == 0 || baselines == 0 || marked == 0 {
		t.Fatalf("%d rules had repeated folders, %d rows of file names beside them, %d names with the member's mark", folders, baselines, marked)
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
	const want = `{"format":2,"algorithm_version":"sample-frozen-10","prefix":"runs/","rows":[{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"out.csv"}],"fixed":[""]},"captures":[null]}],"baseline":null,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	if string(data) != want {
		t.Fatalf("encoding changed:\n%s", data)
	}
	for _, bad := range []string{
		strings.Replace(want, `"format":2`, `"format":1`, 1),
		strings.Replace(want, `"format":2`, `"format":3`, 1),
		strings.Replace(want, countVersion, "sample-frozen-9", 1),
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

// Stored rules that no count could apply, or would misread, are refused
// when loaded, one case for each check; rules that discovery makes load.
func TestMalformedRulesAreRefused(t *testing.T) {
	const (
		file   = `{"rule":{"segments":[{"shape":"run-\u0000q"},{"shape":"out.csv"}],"fixed":[""]},"captures":[null]}`
		folder = `{"rule":{"segments":null,"fixed":["","",""],"folder":{"parent":"","key":"day","names":["day=1","day=2"],"inner":["\u0001"],"tails":["\u0001/a.txt"]}},"captures":[null,null,null]}`
	)
	segments := func(shapes ...string) string {
		var parts []string
		for _, s := range shapes {
			parts = append(parts, `{"shape":"`+s+`"}`)
		}
		return strings.Join(parts, ",")
	}
	row := func(segs, extra string, fixed int) string {
		f := strings.TrimSuffix(strings.Repeat(`"",`, fixed), ",")
		c := strings.TrimSuffix(strings.Repeat(`null,`, fixed), ",")
		return `{"rule":{"segments":[` + segs + `]` + extra + `,"fixed":[` + f + `]},"captures":[` + c + `]}`
	}
	folderRow := func(rule string, fixed string, captures int) string {
		c := strings.TrimSuffix(strings.Repeat(`null,`, captures), ",")
		return `{"rule":{"segments":null,"fixed":[` + fixed + `],"folder":` + rule + `},"captures":[` + c + `]}`
	}
	blob := func(rows []string, baseline []string) string {
		b := "null"
		if baseline != nil {
			b = "[" + strings.Join(baseline, ",") + "]"
		}
		return `{"format":2,"algorithm_version":"sample-frozen-10","prefix":"","rows":[` + strings.Join(rows, ",") + `],"baseline":` + b + `,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	}
	deep := strings.TrimSuffix(strings.Repeat(`{"shape":"a"},`, TemplateDepthLimit), ",") + `,{"shape":"\u0000q"}`
	many := make([]string, FrozenRouteLimit+1)
	for i := range many {
		many[i] = file
	}
	for _, c := range []struct {
		name           string
		rows, baseline []string
		ok             bool
	}{
		{"rows of file names", []string{file}, nil, true},
		{"a repeated folder first, a baseline beside it", []string{folder, file}, []string{file}, true},
		{"a capture mark without a kind", []string{row(segments(`x\u0000`), "", 1)}, nil, false},
		{"an unknown kind", []string{row(segments(`x\u0000Z.txt`), "", 1)}, nil, false},
		{"a repeated folder's kind in a segment", []string{row(segments(`\u0000r`), "", 1)}, nil, false},
		{"a kind that a route replaces", []string{row(segments(`x\u0000n.txt`), "", 1)}, nil, false},
		{"more captures than fixed values", []string{row(segments(`run-\u0000q`, `\u0000q.csv`), "", 1)}, nil, false},
		{"no capture", []string{row(segments(`out.csv`), "", 0)}, nil, false},
		{"an alternative with other captures", []string{row(segments(`run-\u0000q`, `out.csv`), `,"alternative_segments":[[`+segments(`run-\u0000q`, `\u0000q.csv`)+`]]`, 1)}, nil, false},
		{"an alternative of another template", []string{row(`{"shape":"d"},{"shape":"usr_\u0000k","id_widths":"4"},{"shape":"a.dat"}`, `,"alternative_segments":[[{"shape":"d"},{"shape":"org_\u0000k","id_widths":"6"},{"shape":"b.dat"}]]`, 1)}, nil, false},
		{"an alternative of the same template with captures of other kinds", []string{row(`{"shape":"d"},{"shape":"\u0000k","id_widths":"4"},{"shape":"a.dat"}`, `,"alternative_segments":[[{"shape":"d"},{"shape":"\u0000q"},{"shape":"a.dat"}]]`, 1)}, nil, true},
		{"an alternative whose partition is a number", []string{`{"rule":{"segments":[{"shape":"year=\u0000p"},{"shape":"a.dat"}],"alternative_segments":[[{"shape":"year=\u0000q"},{"shape":"a.dat"}]],"fixed":[""]},"captures":["year"]}`}, nil, false},
		{"a partition pinned to a value", []string{`{"rule":{"segments":[{"shape":"year=\u0000p"},{"shape":"a.dat"}],"fixed":["2020"]},"captures":["year"]}`}, nil, false},
		{"a partition", []string{`{"rule":{"segments":[{"shape":"year=\u0000p"},{"shape":"a.dat"}],"fixed":[""]},"captures":["year"]}`}, nil, true},
		{"an alternative of another length", []string{row(segments(`run-\u0000q`, `out.csv`), `,"alternative_segments":[[`+segments(`\u0000q.csv`)+`]]`, 1)}, nil, false},
		{"a category with captures of the scan", []string{row(`{"shape":"\u0000q\u0000q","category":"lower"},{"shape":"out.csv"}`, "", 2)}, nil, false},
		{"a negative hex width", []string{row(`{"shape":"\u0000s","hex_width":-1},{"shape":"out.csv"}`, "", 1)}, nil, false},
		{"more fixed values than a rule holds", []string{row(segments(strings.Repeat(`\u0000q`, TemplateMaxFields+1)), "", TemplateMaxFields+1)}, nil, false},
		{"deeper than a key may be", []string{row(deep, "", 1)}, nil, false},
		{"a key the names do not spell", []string{folderRow(`{"parent":"","key":"day","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"a key with no value", []string{folderRow(`{"parent":"","key":"day","names":["day=","day=2"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"a member name with a mark", []string{folderRow(`{"parent":"","names":["x\u0000q","y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"captures that the folder does not fit", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `""`, 1)}, []string{file}, false},
		{"a parent with a mark", []string{folderRow(`{"parent":"p\u0000q/","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"a parent, a key and names with the member's own mark, as a listing may spell them", []string{folderRow(`{"parent":"\u0001/","key":"k\u0001","names":["k\u0001=\u0001","k\u0001=y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, true},
		{"an inner component that holds the member's own mark", []string{folderRow(`{"parent":"","names":["x","y"],"inner":["in\u0001"],"tails":["in\u0001/a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"an inner component with a mark", []string{folderRow(`{"parent":"","names":["x","y"],"inner":["\u0000q"],"tails":["\u0000q/a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"no relative shape", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[]}`, `"",""`, 2)}, []string{file}, false},
		{"a relative shape the inner components do not begin", []string{folderRow(`{"parent":"","names":["x","y"],"inner":["wrong"],"tails":["real/a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"a relative shape with nothing after the inner components", []string{folderRow(`{"parent":"","names":["x","y"],"inner":["in"],"tails":["in/"]}`, `"",""`, 2)}, []string{file}, false},
		{"a fixed value in a repeated folder", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `"x",""`, 2)}, []string{file}, false},
		{"a repeated folder deeper than a key may be", []string{folderRow(`{"parent":"`+strings.Repeat("p/", TemplateDepthLimit)+`","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, false},
		{"a repeated folder after a row of file names", []string{file, folder}, []string{file}, false},
		{"a repeated folder in the baseline", []string{folder, file}, []string{folder}, false},
		{"a repeated folder alone with no baseline", []string{folder}, nil, true},
		{"a repeated folder and rows of file names with no baseline", []string{folder, file}, nil, false},
		{"a repeated folder and rows of file names with an empty baseline", []string{folder, file}, []string{}, false},
		{"a baseline with no repeated folder", []string{file}, []string{file}, false},
		{"as many alternatives as a count keeps", []string{row(segments(`run-\u0000q`, `out.csv`), `,"alternative_segments":[`+strings.TrimSuffix(strings.Repeat(`[`+segments(`run-\u0000q`, `out.csv`)+`],`, FrozenRouteLimit), ",")+`]`, 1)}, nil, true},
		{"more alternatives than a count keeps", []string{row(segments(`run-\u0000q`, `out.csv`), `,"alternative_segments":[`+strings.TrimSuffix(strings.Repeat(`[`+segments(`run-\u0000q`, `out.csv`)+`],`, FrozenRouteLimit+1), ",")+`]`, 1)}, nil, false},
		{"a parent with an empty component, as a key may have", []string{folderRow(`{"parent":"a//b/","names":["x","y"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, true},
		{"an empty member name, as a key may have", []string{folderRow(`{"parent":"reports/","names":["","live"],"inner":[],"tails":["a.txt"]}`, `"",""`, 2)}, []string{file}, true},
		{"more rows than a count keeps", many, nil, false},
		{"ids with their widths", []string{row(`{"shape":"usr_\u0000k_\u0000k","id_widths":"10,4"},{"shape":"a.dat"}`, "", 2)}, nil, true},
		{"ids with no widths", []string{row(`{"shape":"usr_\u0000k"},{"shape":"a.dat"}`, "", 1)}, nil, false},
		{"ids with too few widths", []string{row(`{"shape":"\u0000k_\u0000k","id_widths":"10"},{"shape":"a.dat"}`, "", 2)}, nil, false},
		{"ids of no width", []string{row(`{"shape":"\u0000k","id_widths":"0"},{"shape":"a.dat"}`, "", 1)}, nil, false},
		{"a width spelled otherwise", []string{row(`{"shape":"\u0000k","id_widths":"04"},{"shape":"a.dat"}`, "", 1)}, nil, false},
		{"more widths than ids", []string{row(`{"shape":"\u0000k_\u0000k","id_widths":"10,4,2"},{"shape":"a.dat"}`, "", 2)}, nil, false},
		{"a negative width", []string{row(`{"shape":"\u0000k","id_widths":"-4"},{"shape":"a.dat"}`, "", 1)}, nil, false},
		{"widths with no ids", []string{row(`{"shape":"run-\u0000q","id_widths":"4"},{"shape":"out.csv"}`, "", 1)}, nil, false},
	} {
		var loaded Rules
		err := json.Unmarshal([]byte(blob(c.rows, c.baseline)), &loaded)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Rules stored under another algorithm name or another format are refused
// when loaded, whatever they hold, so that rules learned by a build that
// read names otherwise are learned again.
func TestRulesOfAnotherAlgorithmAreRefused(t *testing.T) {
	s := NewSampler(InferenceSampleK)
	for _, k := range []string{"runs/run-1/out.csv", "runs/run-2/out.csv", "runs/run-3/out.csv"} {
		if err := s.Add(k, 10); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Rules
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	stored := `"algorithm_version":"` + countVersion + `"`
	if !strings.Contains(string(data), stored) {
		t.Fatalf("no %s in %s", stored, data)
	}
	for _, other := range []string{`"algorithm_version":"sample-frozen-9"`, `"algorithm_version":"sample-frozen-11"`, `"algorithm_version":""`} {
		if err := json.Unmarshal([]byte(strings.Replace(string(data), stored, other, 1)), &loaded); err == nil {
			t.Fatalf("rules of %s load", other)
		}
	}
	format := fmt.Sprintf(`"format":%d`, RulesFormat)
	if err := json.Unmarshal([]byte(strings.Replace(string(data), format, fmt.Sprintf(`"format":%d`, RulesFormat+1), 1)), &loaded); err == nil {
		t.Fatal("rules of another format load")
	}
}
