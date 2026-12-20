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
	if strings.Contains(string(data), `\u0000`) {
		t.Fatalf("encoded rules contain NUL sentinel: %s", data)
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
	const want = `{"format":3,"algorithm_version":"sample-frozen-14","prefix":"runs/","rows":[{"rule":{"segments":[{"literals":["run-",""],"captures":["q"]},{"literals":["out.csv"]}],"fixed":[""]},"captures":[null]}],"baseline":null,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	if string(data) != want {
		t.Fatalf("encoding changed:\n%s", data)
	}
	if strings.Contains(string(data), `\u0000`) || strings.Contains(string(data), `\u0001`) {
		t.Fatalf("encoding leaked control sentinel:\n%s", data)
	}
	for _, bad := range []string{
		strings.Replace(want, `"format":3`, `"format":2`, 1),
		strings.Replace(want, `"format":3`, `"format":4`, 1),
		strings.Replace(want, countVersion, "sample-frozen-9", 1),
		strings.Replace(want, `"prefix":"runs/"`, `"prefix":"runs"`, 1),
		strings.Replace(want, `"prefix":"runs/"`, `"prefix":"runs\u0000/"`, 1),
		strings.Replace(want, `"captures":[null]`, `"captures":[]`, 1),
		strings.Replace(want, `"captures":[null]`, `"captures":["x\u0000"]`, 1),
		strings.Replace(want, `"cap_reasons":[]`, `"cap_reasons":["bad\u0000"]`, 1),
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

	// Repeated-folder rules also emit zero NUL/SOH sentinels for normal keys
	// and round-trip cleanly into identical Recount summaries.
	var rf []file
	for _, name := range []string{"amber", "basil", "cedar", "delta", "ember", "fjord"} {
		for j, r := range qcReport(30) {
			rf = append(rf, file{name + "/" + name + "/" + r, int64(700 + j)})
		}
	}
	rf = sortedFiles(rf)
	fs := NewSampler(InferenceSampleK)
	feed(t, fs, rf)
	frules, err := Learn(context.Background(), fs, "")
	if err != nil {
		t.Fatal(err)
	}
	fdata, err := json.Marshal(frules)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fdata), `"own_name":true`) || !strings.Contains(string(fdata), `"own"`) {
		t.Fatalf("expected structured own_name markers in folder rules: %s", fdata)
	}
	if strings.Contains(string(fdata), `\u0000`) || strings.Contains(string(fdata), `\u0001`) {
		t.Fatalf("folder rules leaked control sentinel:\n%s", fdata)
	}
	var floaded Rules
	if err := json.Unmarshal(fdata, &floaded); err != nil {
		t.Fatal(err)
	}
	if !frules.Equal(&floaded) {
		t.Fatal("round-tripped folder rules not equal")
	}
}

// Stored rules that no count could apply, or would misread, are refused
// when loaded, one case for each check; rules that discovery makes load.
func TestMalformedRulesAreRefused(t *testing.T) {
	const (
		file   = `{"rule":{"segments":[{"literals":["run-",""],"captures":["q"]},{"literals":["out.csv"]}],"fixed":[""]},"captures":[null]}`
		folder = `{"rule":{"segments":null,"fixed":["","",""],"folder":{"parent":"","key":"day","names":["day=1","day=2"],"inner":[{"own_name":true}],"tails":[{"literals":["","/a.txt"],"tokens":["own"]}]}},"captures":[null,null,null]}`
	)
	seg := func(lits string, caps string) string {
		if caps == "" {
			return `{"literals":[` + lits + `]}`
		}
		return `{"literals":[` + lits + `],"captures":[` + caps + `]}`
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
		return `{"format":3,"algorithm_version":"sample-frozen-14","prefix":"","rows":[` + strings.Join(rows, ",") + `],"baseline":` + b + `,"cap_reasons":[],"baseline_cap_reasons":[],"distinct":1,"baseline_distinct":1,"sample_size":6,"eligible_file_count":6}`
	}
	deep := strings.TrimSuffix(strings.Repeat(`{"literals":["a"]},`, TemplateDepthLimit), ",") + `,{"literals":["",""],"captures":["q"]}`
	many := make([]string, FrozenRouteLimit+1)
	for i := range many {
		many[i] = file
	}
	manyFixedCaps := strings.TrimSuffix(strings.Repeat(`"q",`, TemplateMaxFields+1), ",")
	manyFixedLits := strings.TrimSuffix(strings.Repeat(`"",`, TemplateMaxFields+2), ",")
	for _, c := range []struct {
		name           string
		rows, baseline []string
		ok             bool
	}{
		{"rows of file names", []string{file}, nil, true},
		{"a repeated folder first, a baseline beside it", []string{folder, file}, []string{file}, true},
		{"misaligned literals and captures", []string{row(seg(`"x"`, `"q"`), "", 1)}, nil, false},
		{"empty literals", []string{row(`{"literals":[]}`, "", 0)}, nil, false},
		{"a NUL inside a literal", []string{row(seg(`"x\u0000",""`, `"q"`), "", 1)}, nil, false},
		{"a NUL inside fixed value", []string{`{"rule":{"segments":[{"literals":["run-",""],"captures":["q"]}],"fixed":["a\u0000b"]},"captures":[null]}`}, nil, false},
		{"a NUL inside category", []string{row(`{"literals":["",""],"captures":["w"],"category":"bad\u0000"},{"literals":["out.csv"]}`, "", 1)}, nil, false},
		{"an unknown kind", []string{row(seg(`"x",".txt"`, `"Z"`), "", 1)}, nil, false},
		{"own token inside segment captures", []string{row(seg(`"x",".txt"`, `"own"`), "", 1)}, nil, false},
		{"a multi-byte capture kind", []string{row(seg(`"x",".txt"`, `"qq"`), "", 1)}, nil, false},
		{"a repeated folder's kind in a segment", []string{row(seg(`"",""`, `"r"`), "", 1)}, nil, false},
		{"a kind that a route replaces", []string{row(seg(`"x",".txt"`, `"n"`), "", 1)}, nil, false},
		{"more captures than fixed values", []string{row(seg(`"run-",""`, `"q"`)+`,`+seg(`"",".csv"`, `"q"`), "", 1)}, nil, false},
		{"no capture", []string{row(seg(`"out.csv"`, ""), "", 0)}, nil, false},
		{"an alternative with other captures", []string{row(seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, ""), `,"alternative_segments":[[`+seg(`"run-",""`, `"q"`)+`,`+seg(`"",".csv"`, `"q"`)+`]]`, 1)}, nil, false},
		{"an alternative of another template", []string{row(`{"literals":["d"]},{"literals":["usr_",""],"captures":["k"],"id_widths":"4"},{"literals":["a.dat"]}`, `,"alternative_segments":[[{"literals":["d"]},{"literals":["org_",""],"captures":["k"],"id_widths":"6"},{"literals":["b.dat"]}]]`, 1)}, nil, false},
		{"an alternative of the same template with captures of other kinds", []string{row(`{"literals":["d"]},{"literals":["",""],"captures":["k"],"id_widths":"4"},{"literals":["a.dat"]}`, `,"alternative_segments":[[{"literals":["d"]},{"literals":["",""],"captures":["q"]},{"literals":["a.dat"]}]]`, 1)}, nil, true},
		{"an alternative whose partition is a number", []string{`{"rule":{"segments":[{"literals":["year=",""],"captures":["p"]},{"literals":["a.dat"]}],"alternative_segments":[[{"literals":["year=",""],"captures":["q"]},{"literals":["a.dat"]}]],"fixed":[""]},"captures":["year"]}`}, nil, false},
		{"a partition pinned to a value", []string{`{"rule":{"segments":[{"literals":["year=",""],"captures":["p"]},{"literals":["a.dat"]}],"fixed":["2020"]},"captures":["year"]}`}, nil, false},
		{"a partition", []string{`{"rule":{"segments":[{"literals":["year=",""],"captures":["p"]},{"literals":["a.dat"]}],"fixed":[""]},"captures":["year"]}`}, nil, true},
		{"an alternative of another length", []string{row(seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, ""), `,"alternative_segments":[[`+seg(`"",".csv"`, `"q"`)+`]]`, 1)}, nil, false},
		{"a category with captures of the scan", []string{row(`{"literals":["","",""],"captures":["q","q"],"category":"lower"},{"literals":["out.csv"]}`, "", 2)}, nil, false},
		{"a negative hex width", []string{row(`{"literals":["",""],"captures":["s"],"hex_width":-1},{"literals":["out.csv"]}`, "", 1)}, nil, false},
		{"more fixed values than a rule holds", []string{row(seg(manyFixedLits, manyFixedCaps), "", TemplateMaxFields+1)}, nil, false},
		{"deeper than a key may be", []string{row(deep, "", 1)}, nil, false},
		{"a key the names do not spell", []string{folderRow(`{"parent":"","key":"day","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a key with no value", []string{folderRow(`{"parent":"","key":"day","names":["day=","day=2"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a member name with a mark", []string{folderRow(`{"parent":"","names":["x\u0000q","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"captures that the folder does not fit", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `""`, 1)}, []string{file}, false},
		{"a parent with a mark", []string{folderRow(`{"parent":"p\u0000q/","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a parent, a key and names with the member's own mark, as a listing may spell them", []string{folderRow(`{"parent":"\u0001/","key":"k\u0001","names":["k\u0001=\u0001","k\u0001=y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, true},
		{"an inner component that holds the member's own mark", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{"literal":"in\u0001"}],"tails":[{"literals":["in\u0001/a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"an inner component with both own_name and literal", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{"own_name":true,"literal":"in"}],"tails":[{"literals":["","/a.txt"],"tokens":["own"]}]}`, `"","",""`, 3)}, []string{file}, false},
		{"an empty inner component", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{}],"tails":[{"literals":["/a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"an inner component with a mark", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{"literal":"\u0000q"}],"tails":[{"literals":["\u0000q/a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a tail literal with a sentinel byte", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["a\u0001.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a tail with an unknown token", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["a-",".txt"],"tokens":["bogus"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a tail with r token", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["",""],"tokens":["r"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a tail with f token", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["",""],"tokens":["f"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a tail with misaligned literals and tokens", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"],"tokens":["own"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"no relative shape", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[]}`, `"",""`, 2)}, []string{file}, false},
		{"a relative shape the inner components do not begin", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{"literal":"wrong"}],"tails":[{"literals":["real/a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a relative shape with nothing after the inner components", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[{"literal":"in"}],"tails":[{"literals":["in/"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a fixed value in a repeated folder", []string{folderRow(`{"parent":"","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"x",""`, 2)}, []string{file}, false},
		{"a repeated folder deeper than a key may be", []string{folderRow(`{"parent":"`+strings.Repeat("p/", TemplateDepthLimit)+`","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, false},
		{"a repeated folder after a row of file names", []string{file, folder}, []string{file}, false},
		{"a repeated folder in the baseline", []string{folder, file}, []string{folder}, false},
		{"a repeated folder alone with no baseline", []string{folder}, nil, true},
		{"a repeated folder and rows of file names with no baseline", []string{folder, file}, nil, false},
		{"a repeated folder and rows of file names with an empty baseline", []string{folder, file}, []string{}, false},
		{"a baseline with no repeated folder", []string{file}, []string{file}, false},
		{"as many alternatives as a count keeps", []string{row(seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, ""), `,"alternative_segments":[`+strings.TrimSuffix(strings.Repeat(`[`+seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, "")+`],`, FrozenRouteLimit), ",")+`]`, 1)}, nil, true},
		{"more alternatives than a count keeps", []string{row(seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, ""), `,"alternative_segments":[`+strings.TrimSuffix(strings.Repeat(`[`+seg(`"run-",""`, `"q"`)+`,`+seg(`"out.csv"`, "")+`],`, FrozenRouteLimit+1), ",")+`]`, 1)}, nil, false},
		{"a parent with an empty component, as a key may have", []string{folderRow(`{"parent":"a//b/","names":["x","y"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, true},
		{"an empty member name, as a key may have", []string{folderRow(`{"parent":"reports/","names":["","live"],"inner":[],"tails":[{"literals":["a.txt"]}]}`, `"",""`, 2)}, []string{file}, true},
		{"more rows than a count keeps", many, nil, false},
		{"ids with their widths", []string{row(`{"literals":["usr_","_",""],"captures":["k","k"],"id_widths":"10,4"},{"literals":["a.dat"]}`, "", 2)}, nil, true},
		{"ids with no widths", []string{row(`{"literals":["usr_",""],"captures":["k"]},{"literals":["a.dat"]}`, "", 1)}, nil, false},
		{"ids with too few widths", []string{row(`{"literals":["","_",""],"captures":["k","k"],"id_widths":"10"},{"literals":["a.dat"]}`, "", 2)}, nil, false},
		{"ids of no width", []string{row(`{"literals":["",""],"captures":["k"],"id_widths":"0"},{"literals":["a.dat"]}`, "", 1)}, nil, false},
		{"a width spelled otherwise", []string{row(`{"literals":["",""],"captures":["k"],"id_widths":"04"},{"literals":["a.dat"]}`, "", 1)}, nil, false},
		{"more widths than ids", []string{row(`{"literals":["","_",""],"captures":["k","k"],"id_widths":"10,4,2"},{"literals":["a.dat"]}`, "", 2)}, nil, false},
		{"a negative width", []string{row(`{"literals":["",""],"captures":["k"],"id_widths":"-4"},{"literals":["a.dat"]}`, "", 1)}, nil, false},
		{"widths with no ids", []string{row(`{"literals":["run-",""],"captures":["q"],"id_widths":"4"},{"literals":["out.csv"]}`, "", 1)}, nil, false},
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
	rules := learnAll(t, keysOf("runs/run-1/out.csv", "runs/run-2/out.csv", "runs/run-3/out.csv"))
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
	for _, other := range []string{`"algorithm_version":"sample-frozen-13"`, `"algorithm_version":"sample-frozen-15"`, `"algorithm_version":""`} {
		if err := json.Unmarshal([]byte(strings.Replace(string(data), stored, other, 1)), &loaded); err == nil {
			t.Fatalf("rules of %s load", other)
		}
	}
	format := fmt.Sprintf(`"format":%d`, RulesFormat)
	if err := json.Unmarshal([]byte(strings.Replace(string(data), format, fmt.Sprintf(`"format":%d`, RulesFormat+1), 1)), &loaded); err == nil {
		t.Fatal("rules of another format load")
	}
}
