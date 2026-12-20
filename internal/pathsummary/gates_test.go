// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestScannerGoldens(t *testing.T) {
	for dir, cases := range map[bool]map[string]string{
		false: {"v2": "v@n", "s3": "s@n", "md5": "md@n", "utf8": "utf@n", "x86_64": "x@n_@n", "h264": "h@n", "2024": "@y", "2100": "@y", "part-0001": "part-@n", "20250307": "@D", "2025-03-07": "@d", "2024-02-29": "@d", "2025-02-29": "@y-@n-@n", "2100-01-01": "@d", "18500101T000000Z.nc": "@t.nc", "20250231T1200Z.log": "@nT@nZ.log", "deadbeef": "deadbeef", "550E8400-E29B-41D4-A716-446655440000": "@u", "ERR000001": "@a@n", "run-001": "run-@n", "step1000": "step@n", "a.tar.gz": "a.tar.gz", "x.snappy.parquet": "x.snappy.parquet", "part-00000-550e8400-e29b-41d4-a716-446655440000-c000.snappy.parquet": "part-@n-@u-c@n.snappy.parquet", "syslog.1.gz": "syslog.@i.gz", "a.7z.001": "a.@jz.@n", ".bashrc": ".bashrc", ".env": ".env", "name.": "name.", "README": "README", "file{1}.txt": "file{1}.txt", "2025-02-31T03:04:05Z.log": "@y-@n-31T03:04:05Z.log"},
		true:  {"key=": "key=", "a=b=c": "a=@p", "a-b=7": "a-b=@p", "9bad=x": "9bad=x", "𐐀=x": "𐐀=x", "2100": "@y", "21000101": "@D", "deadbeef": "deadbeef"},
	} {
		for s, want := range cases {
			if got := strings.ReplaceAll(scanSegment(s, dir).shape, mark, "@"); got != want {
				t.Errorf("%s: %s want %s", s, got, want)
			}
		}
	}
	for s, want := range map[string]string{"x.zstd.parquet": ".zstd.parquet", "x.gz.parquet": ".gz.parquet", "x.lz4.parquet": ".lz4.parquet", "x.tsv.zst": ".tsv.zst", "x.7z": ".7z", "x.7z.001": "", "x.123456789": "", "x.ABCDEFGHI": "", "x.vcf.gz.tbi": ".tbi", "x.JPG": ".JPG"} {
		if suffix(s) != want {
			t.Errorf("%s: suffix %s", s, suffix(s))
		}
	}
	if p := splitPath("a//b/c.txt"); len(p) != 4 || p[1].shape != "" {
		t.Fatal(p)
	}
}

func TestDeterminismMatrix(t *testing.T) {
	rows := slices.DeleteFunc(fixture(), func(x Example) bool { _, ok := eligible(x.Key, x.Size); return !ok })
	base, e := Compute(context.Background(), fromRows(rows))
	if e != nil {
		t.Fatal(e)
	}
	want, _ := json.Marshal(base)
	for seed := range 50 {
		checkPermutation(t, rows, seed, want)
	}
}

func checkPermutation(t *testing.T, rows []Example, seed int, want []byte) {
	t.Helper()
	shuffled := slices.Clone(rows)
	rand.New(rand.NewSource(int64(seed))).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	summary, err := Compute(context.Background(), fromRows(shuffled))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(summary)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("seed %d: %v\n%s\n%s", seed, err, want, got)
	}
}

func TestAdversarial(t *testing.T) {
	var a []Example
	for i := range 5000 {
		a = append(a, Example{Key: fmt.Sprintf("run-%05d/out/config.json", i), Size: 1})
	}
	for i := range 16 {
		a = append(a, Example{Key: fmt.Sprintf("static%c/help.txt", 'a'+i), Size: 1})
	}
	for range 2 {
		r, e := Compute(context.Background(), fromRows(a))
		if e != nil || len(r.Top) != 1 || r.Top[0].Measure.Count != 5000 || r.Outside.Measure.Count != 16 {
			t.Fatal(e, r)
		}
		slices.Reverse(a)
	}
	verifyOracle(t, a)
	var shards []Example
	for i := range 256 {
		shards = append(shards, Example{Key: fmt.Sprintf("shared/%02x/%02x/image.bin", i, (i*71)%256), Size: 1})
	}
	verifyOracle(t, shards)
	r, _ := Compute(context.Background(), fromRows(shards))
	if len(r.Top) != 1 || r.Top[0].Fields[0].Type != "HEX_SHARD" || r.Top[0].Fields[1].Type != "HEX_SHARD" {
		t.Fatal(r)
	}
	var overflow []Example
	for i := range 5000 {
		overflow = append(overflow, Example{Key: fmt.Sprintf("literal-%c%c%c/data", 'a'+i/676, 'a'+i/26%26, 'a'+i%26), Size: 1})
	}
	overflow = append(overflow, Example{Key: "docs/manual", Size: 5})
	verifyOracle(t, overflow)
	r, e := Compute(context.Background(), fromRows(overflow))
	if e != nil || len(r.Top) != 1 || r.Top[0].Measure.Count != 5000 || r.Outside.Measure.Count != 1 {
		t.Fatal(r, e)
	}
}

func TestAbort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, e := Compute(ctx, func(f func(string, int64) error) error { _ = f("a", 3); cancel(); return ctx.Err() })
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	bad := errors.New("broken inventory")
	r, e := Compute(context.Background(), func(f func(string, int64) error) error { _ = f("a", 1); return bad })
	if !errors.Is(e, bad) || r.Version != "" {
		t.Fatal(r, e)
	}
	pass := 0
	_, e = Compute(context.Background(), func(f func(string, int64) error) error {
		pass++
		if err := f("a", int64(pass)); err != nil {
			return err
		}
		return f("b", 3-int64(pass))
	})
	if e == nil {
		t.Fatal("mixed run")
	}
}

// TestScanErrorAsContextEnds ends the context as the scan fails of itself:
// the failure is returned, not a *Stopped.
func TestScanErrorAsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	unreadable := errors.New("unreadable inventory")
	_, err := Compute(ctx, func(visit func(string, int64) error) error {
		if err := visit("a", 1); err != nil {
			return err
		}
		cancel()
		return unreadable
	})
	var stopped *Stopped
	if !errors.Is(err, unreadable) || errors.As(err, &stopped) {
		t.Fatalf("Compute = %v, want the scan's own error and no Stopped", err)
	}
}

func TestDepthBomb(t *testing.T) {
	if os.Getenv("PTMPL_STRESS") != "1" {
		t.Skip("full 16^6 inventory: PTMPL_STRESS=1")
	}
	abc := "ghijklmnopqrstuv"
	var b [13]byte
	for i := 1; i < 12; i += 2 {
		b[i] = '/'
	}
	b[12] = 'x'
	r, e := Compute(context.Background(), func(yield func(string, int64) error) error {
		for i := range 1 << 24 {
			v := i
			for j := 5; j >= 0; j-- {
				b[2*j] = abc[v&15]
				v >>= 4
			}
			if e := yield(string(b[:]), 1); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil || r.Total.Count != 1<<24 || r.Outside.Measure.Count != 1<<24 {
		t.Fatal("C", e, r)
	}
}

func TestFullShardGrid(t *testing.T) {
	rows := make([]Example, 0, 65536)
	for i := range 256 {
		for j := range 256 {
			rows = append(rows, Example{Key: fmt.Sprintf("objects/%02x/%02x/file", i, j), Size: 1})
		}
	}
	r, e := Compute(context.Background(), fromRows(rows))
	if e != nil || len(r.Top) != 1 || r.Top[0].Measure.Count != 65536 || r.Top[0].Fields[0].Type != "HEX_SHARD" || r.Top[0].Fields[1].Type != "HEX_SHARD" || r.Inference.Capped {
		t.Fatal("C", e, r)
	}
}

func TestFieldLimits(t *testing.T) {
	rows := []Example{{Key: "take=" + strings.Repeat("a", 129) + "/file", Size: 4}, {Key: "take=" + strings.Repeat("b", 129) + "/file", Size: 3}, {Key: strings.Repeat("x-01", 17) + ".dat", Size: 5}}
	r, e := Compute(context.Background(), fromRows(rows))
	if e != nil || len(r.Top) != 1 || len(r.Top[0].Fields) != 1 || r.Top[0].Fields[0].Complete || r.Outside.Measure.Size != 5 || !r.Inference.Capped {
		t.Fatal("C", r, e)
	}
}

func TestRareHuge(t *testing.T) {
	if os.Getenv("PTMPL_STRESS") != "1" {
		t.Skip("2M inventory: PTMPL_STRESS=1")
	}
	r, e := Compute(context.Background(), func(add func(string, int64) error) error {
		for i := range 2_000_000 {
			if e := add(fmt.Sprintf("runs/chunk-%07d.bin", i), 1); e != nil {
				return e
			}
		}
		return add("unexpected.dump", 1<<50)
	})
	if e != nil || len(r.Largest) == 0 || r.Largest[0].Key != "unexpected.dump" || r.Outside.Measure.Size != 1<<50 || r.Outside.Sample[0].Key != "unexpected.dump" {
		t.Fatal("C", e, r)
	}
}

func TestWiden(t *testing.T) {
	for _, in := range [][]Example{{{Key: "2024/file", Size: 1}, {Key: "10/file", Size: 2}}, {{Key: "id-20240101.dat", Size: 12}, {Key: "id-20240202.dat", Size: 22}, {Key: "id-01234567.dat", Size: 30}, {Key: "id-deadbe01.dat", Size: 15}}} {
		verifyOracle(t, in)
	}
}

func TestMixedLooseAndBIDS(t *testing.T) {
	var rows []Example
	for i := range 20 {
		rows = append(rows, Example{Key: fmt.Sprintf("sub-%03d/anat/sub-%03d_T1w.nii.gz", i, i), Size: int64(i + 10)})
	}
	rows = append(rows, Example{Key: "dataset_description.json", Size: 2})
	verifyOracle(t, rows)
	r, e := Compute(context.Background(), fromRows(rows))
	if e != nil || r.Top[0].Template != "sub-{1}/anat/sub-{2}_T1w.nii.gz" {
		t.Fatal(r, e)
	}
	var docs []Example
	for _, p := range []string{"lease.pdf", "proposal.pdf", "receipt.pdf", "budget.xlsx", "portrait.JPG", "README.md", "notes.txt"} {
		docs = append(docs, Example{Key: p, Size: 200})
	}
	verifyOracle(t, docs)
	r, _ = Compute(context.Background(), fromRows(docs))
	if !r.Abstain || r.Outside.Measure.Count != 7 {
		t.Fatal(r)
	}
}

func TestLiteralOverflowQuality(t *testing.T) {
	var rows []Example
	for i := range 5000 {
		rows = append(rows, Example{Key: fmt.Sprintf("trial-%c%c%c/checkpoint.bin", 'a'+i/676, 'a'+i/26%26, 'a'+i%26), Size: 1})
	}
	for i := range 16 {
		rows = append(rows, Example{Key: fmt.Sprintf("static%c/checkpoint.bin", 'a'+i), Size: 1})
	}
	for range 2 {
		r, e := Compute(context.Background(), fromRows(rows))
		if e != nil {
			t.Fatal(e)
		}
		if err := r.AuditBucket(fromRows(rows)); err != nil {
			t.Fatal(err)
		}
		if len(r.Top) != 1 {
			t.Fatal(r)
		}
		want := int64(5000)

		if r.Top[0].Measure.Count != want {
			t.Fatal("C", r)
		}
		slices.Reverse(rows)
	}
	verifyOracle(t, rows)
}

func TestLiteralSnapshotsAndWidths(t *testing.T) {
	for s, expected := range map[string]string{"a=b=c": "a=@p", "key=": "key=", "year-key=2024": "year-key=@p", "9bad=x": "9bad=x", "sub-v2": "sub-v2", "prefix-2024": "prefix-@n", "AaB1cDeF": "@h"} {
		if got := strings.ReplaceAll(scanSegment(s, true).shape, mark, "@"); got != expected {
			t.Fatal(s, got)
		}
	}
	for _, p := range []string{"2025-03-07T23:59:59.123Z.log", "2025-03-07T23:59:59+09:30.log", "2025-03-07T23:59:59-02:30.log"} {
		if a := scanSegment(p, false); a.shape != mark+"t.log" {
			t.Fatal(p, a)
		}
	}
	verifyOracle(t, []Example{{Key: "ERR000001/ERR000001.bam", Size: 1}, {Key: "ERR000002/ERR000002.bam", Size: 1}, {Key: "00/ff/image", Size: 2}, {Key: "ff/00/image", Size: 3}, {Key: "a//./b.txt", Size: 1}})
}

func TestFrozenRouteBudget(t *testing.T) {
	pairs := [][2]string{{"12345", "67890"}, {"2024-10-01", "2024-11-02"}, {"550e8400-e29b-41d4-a716-446655440000", "550e8400-e29b-41d4-a716-446655440001"}}
	var rows []Example
	for _, a := range pairs {
		for _, b := range pairs {
			for _, c := range pairs {
				for i := range 2 {
					rows = append(rows, Example{Key: a[i] + "/" + b[i] + "/" + c[i] + "/one.dat", Size: 1})
				}
			}
		}
	}

	r, e := Compute(context.Background(), fromRows(rows))
	if e != nil || r.Distinct != 1 || len(r.Top) != 1 || r.Top[0].Measure.Count != 54 || len(r.Top[0].Rule.Alternatives) != 26 || r.AuditBucket(fromRows(rows)) != nil {
		t.Fatal(r, e)
	}
}

func TestDeepMiddle(t *testing.T) {
	var rows []Example
	for i := range 18 {
		k := fmt.Sprintf("experiment/left/static/stage/trial-%c/run/final/export/checkpoints/weights.bin", 'a'+i)
		rows = append(rows, Example{Key: k, Size: 9})
	}
	want := "experiment/left/static/stage/{1}/run/final/export/checkpoints/weights.bin"
	r, e := Compute(context.Background(), fromRows(rows))
	if e != nil || len(r.Top) != 1 || r.Top[0].Template != want || r.Top[0].Measure.Count != 18 {
		t.Fatal(r, e)
	}
	verifyOracle(t, rows)
}

func TestDelimiterGrammar(t *testing.T) {
	for s, w := range map[string]string{"run(001)": "run(001)", "report 012.pdf": "report @n.pdf", "résumé-012.PDF": "résumé-@n.PDF", "a[1]-00.dat": "a[1]-@n.dat", "run-001.data": "run-@n.data"} {
		if got := strings.ReplaceAll(scanSegment(s, false).shape, mark, "@"); got != w {
			t.Fatal(s, got, w)
		}
	}
}

func TestRepeatedLogicalKey(t *testing.T) {
	rows := []Example{{Key: "manual", Size: 1}, {Key: "manual", Size: 4}, {Key: "manual", Size: 3}}
	for range 2 {
		r, e := Compute(context.Background(), fromRows(rows))
		if e != nil || r.Total.Count != 3 || r.Outside.Measure.Size != 8 || len(r.Outside.Sample) != 1 || r.Outside.Sample[0].Size != 4 {
			t.Fatal("C", e, r)
		}
		slices.Reverse(rows)
	}
}

func TestCheckedAccounting(t *testing.T) {
	const largest = int64(1<<63 - 1)
	r, e := Compute(context.Background(), fromRows([]Example{{Key: "huge", Size: largest}, {Key: "one", Size: 1}}))
	if e == nil || r.Version != "" {
		t.Fatal("overflow succeeded")
	}

	r, e = Compute(context.Background(), fromRows([]Example{{Key: "bad", Size: -2}}))
	if e == nil || r.Version != "" {
		t.Fatal("negative size succeeded")
	}
}

func TestFrozenNumberedSuffix(t *testing.T) {
	for _, tc := range []struct{ name, shape string }{
		{"X001_1.filt.fastq.gz", "X@n_@n.filt.fastq.gz"},
		{"report_1.csv", "report_@i.csv"},
		{"X001_1a.csv", "X@n_@ja.csv"},
		{"X001_1.d1", "X@n_@n.d1"},
		{"__7_15.distcp", "__@n_@n.distcp"},
		{"x-3-2.bin", "x-@n-@n.bin"},
	} {
		if got := strings.ReplaceAll(scanSegment(tc.name, false).shape, mark, "@"); got != tc.shape {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.shape)
		}
	}
}

func TestDottedCounterSuffixesDoNotSplit(t *testing.T) {
	cases := []struct {
		name  string
		build func() []Example
		want  string
	}{
		{
			name: "zero-padded part rollover 01..20",
			build: func() []Example {
				var in []Example
				for i := 1; i <= 20; i++ {
					in = append(in, Example{Key: fmt.Sprintf("archive.part%02d", i), Size: 100})
				}
				return in
			},
			want: "20 archive.part{01..20}",
		},
		{
			name: "zero-based shard 0..9",
			build: func() []Example {
				var in []Example
				for i := 0; i <= 9; i++ {
					in = append(in, Example{Key: fmt.Sprintf("model.bin.shard%d", i), Size: 100})
				}
				return in
			},
			want: "10 model.bin.shard{0..9}",
		},
		{
			name: "unpadded chunk 7..25",
			build: func() []Example {
				var in []Example
				for i := 7; i <= 25; i++ {
					in = append(in, Example{Key: fmt.Sprintf("a.bin.chunk%d", i), Size: 100})
				}
				return in
			},
			want: "19 a.bin.chunk{7..25}",
		},
		{
			name: "compressed part rollover 01..20.gz",
			build: func() []Example {
				var in []Example
				for i := 1; i <= 20; i++ {
					in = append(in, Example{Key: fmt.Sprintf("data.part%02d.gz", i), Size: 100})
				}
				return in
			},
			want: "20 data.part{01..20}.gz",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.build()
			s := checkedSummary(t, in)
			checkRows(t, s, tc.want)
			if s.Outside.Measure.Count != 0 {
				t.Fatalf("loose count = %d, want 0", s.Outside.Measure.Count)
			}
			verifyOracle(t, in)
		})
	}
}

func TestAllLetterLeafWordsNotHexID(t *testing.T) {
	var in []Example
	for i := 1; i <= 8; i++ {
		in = append(in,
			Example{Key: fmt.Sprintf("dir/run-%02d/deadbeef.txt", i), Size: 100},
			Example{Key: fmt.Sprintf("dir/run-%02d/cafebabe.txt", i), Size: 100},
		)
	}
	s := checkedSummary(t, in)
	checkRows(t, s,
		"8 dir/run-{01..08}/cafebabe.txt",
		"8 dir/run-{01..08}/deadbeef.txt",
	)
	verifyOracle(t, in)

	// All-letter 8-char folder stays literal too.
	dirIn := keysOf("deadbeef/file-01.txt", "deadbeef/file-02.txt", "deadbeef/file-03.txt")
	sd := checkedSummary(t, dirIn)
	checkRows(t, sd, "3 deadbeef/file-{01,02,03}.txt")
	verifyOracle(t, dirIn)
}

func TestGregorianDatesAndYearRange(t *testing.T) {
	for _, s := range []string{
		"1900-01-01", "2000-02-29", "2024-02-29", "2025-04-30",
		"2100-01-01", "2199-12-31", "20240229", "21000101",
	} {
		if !validDate(s) {
			t.Errorf("validDate(%q) = false, want true", s)
		}
	}
	for _, s := range []string{
		"1899-12-31", "1900-02-29", "2200-01-01", "2025-02-29",
		"2100-02-29", "2025-02-31", "2025-04-31", "2025-13-01",
		"2025-00-10", "20250229", "21000229", "20250231",
	} {
		if validDate(s) {
			t.Errorf("validDate(%q) = true, want false", s)
		}
	}
	if !yearQuarter("2100Q1") || yearQuarter("2200Q1") {
		t.Errorf("yearQuarter bounds mismatch: 2100Q1=%v 2200Q1=%v", yearQuarter("2100Q1"), yearQuarter("2200Q1"))
	}

	// Dates crossing 2100 unify into one DATE_ISO pattern.
	var across2100 []Example
	for y := 2098; y <= 2102; y++ {
		across2100 = append(across2100, Example{Key: fmt.Sprintf("cmip/tas_%d-01-01.nc", y), Size: 1000})
	}
	s := checkedSummary(t, across2100)
	checkRows(t, s, "5 cmip/tas_{2098-01-01..2102-01-01 · 5 values}.nc")
	if got := s.Top[0].Fields[0].Type; got != "DATE_ISO" {
		t.Errorf("field type = %q, want %q", got, "DATE_ISO")
	}
	verifyOracle(t, across2100)

	// Impossible date 2025-02-31 is rejected from the date pattern.
	feb := keysOf(
		"logs/2025-02-26.log",
		"logs/2025-02-27.log",
		"logs/2025-02-28.log",
		"logs/2025-02-31.log",
	)
	sf := checkedSummary(t, feb)
	checkRows(t, sf, "3 logs/{2025-02-26,2025-02-27,2025-02-28}.log")
	if sf.Outside.Measure.Count != 1 {
		t.Fatalf("outside count = %d, want 1", sf.Outside.Measure.Count)
	}
	verifyOracle(t, feb)

	// Compact ISO timestamps before 1900 and crossing 1899/1900 remain TIMESTAMP.
	pre1900 := keysOf(
		"climate/18500101T000000Z.nc",
		"climate/18750101T000000Z.nc",
		"climate/18950101T000000Z.nc",
	)
	sp := checkedSummary(t, pre1900)
	checkRows(t, sp, "3 climate/{1850-01-01T00:00:00Z..1895-01-01T00:00:00Z · 3 values}.nc")
	if got := sp.Top[0].Fields[0].Type; got != "ISO_TIMESTAMP" {
		t.Errorf("pre-1900 field type = %q, want ISO_TIMESTAMP", got)
	}
	verifyOracle(t, pre1900)

	across1900 := keysOf(
		"18991230T120000Z.log",
		"18991231T120000Z.log",
		"19000101T120000Z.log",
	)
	sa := checkedSummary(t, across1900)
	checkRows(t, sa, "3 {1899-12-30T12:00:00Z..1900-01-01T12:00:00Z · 3 values}.log")
	if got := sa.Top[0].Fields[0].Type; got != "ISO_TIMESTAMP" {
		t.Errorf("across-1900 field type = %q, want ISO_TIMESTAMP", got)
	}
	verifyOracle(t, across1900)
}

func TestPrefixedCountersCorroborated(t *testing.T) {
	// Multi-prefix (>=3 prefixes, 2-letter and 4-letter) in folders and leaves with back-ref.
	var multi []Example
	for _, pref := range []string{"US", "EU", "AP"} {
		for n := 1; n <= 3; n++ {
			id := fmt.Sprintf("%s%05d", pref, n)
			multi = append(multi, Example{Key: "regions/" + id + "/" + id + ".parquet", Size: 100})
		}
	}
	s := checkedSummary(t, multi)
	checkRows(t, s, "9 regions/{A=AP,EU,US}{B=00001,00002,00003}/{=A}{=B}.parquet")
	verifyOracle(t, multi)

	var fourLetter []Example
	for _, pref := range []string{"ACCT", "BILL", "USER"} {
		for n := 1; n <= 3; n++ {
			fourLetter = append(fourLetter, Example{Key: fmt.Sprintf("exports/%s%04d.csv", pref, n), Size: 50})
		}
	}
	s4 := checkedSummary(t, fourLetter)
	checkRows(t, s4, "9 exports/{ACCT,BILL,USER}{0001,0002,0003}.csv")
	verifyOracle(t, fourLetter)

	// Two prefixes with <4 distinct counters stay separate rows (DOCS/TODO).
	twoPref := keysOf("DOCS0001.txt", "DOCS0002.txt", "DOCS0003.txt", "TODO0001.txt", "TODO0002.txt", "TODO0003.txt")
	s2p := checkedSummary(t, twoPref)
	checkRows(t, s2p, "3 DOCS{0001,0002,0003}.txt", "3 TODO{0001,0002,0003}.txt")
	verifyOracle(t, twoPref)

	// Two prefixes each with >=4 distinct counters merge by depth (e.g. HG/NA, IS/SS, ERR/SRR).
	twoPrefDeep := keysOf(
		"HG00096.bam", "HG00097.bam", "HG00098.bam", "HG00099.bam",
		"NA06984.bam", "NA06985.bam", "NA06986.bam", "NA06987.bam",
	)
	s2pd := checkedSummary(t, twoPrefDeep)
	checkRows(t, s2pd, "8 {HG,NA}{00096..06987 · 8 values}.bam")
	verifyOracle(t, twoPrefDeep)

	// Hex-letter prefixes (CA, DE) beside non-hex prefixes (NY, TX) stay unified
	// in one prefixed-counter family rather than splitting into {hex}.
	states := keysOf(
		"CA000001.csv", "CA000002.csv",
		"DE000001.csv", "DE000002.csv",
		"NY000001.csv", "NY000002.csv",
		"TX000001.csv", "TX000002.csv",
	)
	sStates := checkedSummary(t, states)
	checkRows(t, sStates, "8 {CA,DE,NY,TX}{000001,000002}.csv")
	verifyOracle(t, states)

	// Single-prefix spells the prefix literally and takes only 1 capture slot.
	var single []Example
	for n := 1; n <= 4; n++ {
		single = append(single, Example{Key: fmt.Sprintf("reads/ERR%06d/out.bam", n), Size: 200})
	}
	ss := checkedSummary(t, single)
	checkRows(t, ss, "4 reads/ERR{000001,000002,000003,000004}/out.bam")
	if got := len(ss.Top[0].Rule.Fixed); got != 1 {
		t.Fatalf("single-prefix Fixed len = %d, want 1 (%+v)", got, ss.Top[0].Rule)
	}
	verifyOracle(t, single)

	// Two singletons stay pinned and abstain; a stray prefix stays outside.
	abstainIn := keysOf("AB00001.txt", "XY00002.txt")
	sa := checkedSummary(t, abstainIn)
	if !sa.Abstain || len(sa.Top) != 0 {
		t.Fatalf("two singletons should abstain, got %v", rowTitles(sa))
	}
	verifyOracle(t, abstainIn)

	var stray []Example
	for n := 1; n <= 6; n++ {
		stray = append(stray, Example{Key: fmt.Sprintf("data/AB%05d.bin", n), Size: 100})
	}
	stray = append(stray, Example{Key: "data/XY00001.bin", Size: 100})
	st := checkedSummary(t, stray)
	checkRows(t, st, "6 data/AB{00001..00006}.bin")
	if st.Outside.Measure.Count != 1 {
		t.Fatalf("stray prefix outside = %d, want 1", st.Outside.Measure.Count)
	}
	verifyOracle(t, stray)

	// Folder with both pinned prefixCode and pinned trailing one-digit counter.
	dirPinned := keysOf(
		"SM00100-1/part-01.dat",
		"SM00101-1/part-02.dat",
		"SM00102-1/part-03.dat",
	)
	sd := checkedSummary(t, dirPinned)
	checkRows(t, sd, "3 SM{00100,00101,00102}-1/part-{01,02,03}.dat")
	verifyOracle(t, dirPinned)

	// 8-char uppercase hex hashes (not prefix+digits) stay HEX_ID in files and folders.
	hexFiles := keysOf("blobs/AB12CD34.bin", "blobs/DEADB001.bin", "blobs/C4FE2024.bin", "blobs/9F8E7D6C.bin")
	sh := checkedSummary(t, hexFiles)
	checkRows(t, sh, "4 blobs/{hex}.bin")
	if got := sh.Top[0].Fields[0].Type; got != "HEX_ID" {
		t.Fatalf("hex file field type = %q, want HEX_ID", got)
	}
	verifyOracle(t, hexFiles)

	hexDirs := keysOf("AB12CD34/out.bin", "DEADB001/out.bin", "C4FE2024/out.bin", "9F8E7D6C/out.bin")
	shd := checkedSummary(t, hexDirs)
	checkRows(t, shd, "4 {hex}/out.bin")
	if got := shd.Top[0].Fields[0].Type; got != "HEX_ID" {
		t.Fatalf("hex dir field type = %q, want HEX_ID", got)
	}
	verifyOracle(t, hexDirs)

	// Pinned AB{n} folders beside width-4 hex shards stay disjoint via HexMask.
	mixedHex := keysOf(
		"AB01/item.bin", "CD02/item.bin", "EF03/item.bin", "9A04/item.bin",
		"AB00001/item.bin", "AB00002/item.bin", "AB00003/item.bin",
	)
	sm := checkedSummary(t, mixedHex)
	checkRows(t, sm, "4 {9A04,AB01,CD02,EF03}/item.bin", "3 AB{00001,00002,00003}/item.bin")
	verifyOracle(t, mixedHex)
}

func TestUpperCodesDelimiterNeutralAndCorroborated(t *testing.T) {
	// Leading and hyphen-delimited 3-letter uppercase codes open at >= 6 distinct.
	leading := keysOf(
		"trades/USD_2025-03-01.parquet",
		"trades/EUR_2025-03-02.parquet",
		"trades/GBP_2025-03-03.parquet",
		"trades/JPY_2025-03-04.parquet",
		"trades/CHF_2025-03-05.parquet",
		"trades/CAD_2025-03-06.parquet",
	)
	sl := checkedSummary(t, leading)
	checkRows(t, sl, "6 trades/{code · 6 values}_{2025-03-01..2025-03-06 · 6 values}.parquet")
	verifyOracle(t, leading)

	hyphen := keysOf(
		"metrics/2025-03-01-NYC-stats.csv",
		"metrics/2025-03-02-SFO-stats.csv",
		"metrics/2025-03-03-LON-stats.csv",
		"metrics/2025-03-04-TYO-stats.csv",
		"metrics/2025-03-05-PAR-stats.csv",
		"metrics/2025-03-06-BER-stats.csv",
	)
	shy := checkedSummary(t, hyphen)
	checkRows(t, shy, "6 metrics/{2025-03-01..2025-03-06 · 6 values}-{code · 6 values}-stats.csv")
	verifyOracle(t, hyphen)

	// 3 distinct codes with >= 2 repeated opens cleanly.
	threeRep := keysOf(
		"fx/2025-03-01_USD.csv", "fx/2025-03-02_USD.csv",
		"fx/2025-03-01_EUR.csv", "fx/2025-03-02_EUR.csv",
		"fx/2025-03-01_GBP.csv",
	)
	sr := checkedSummary(t, threeRep)
	checkRows(t, sr, "5 fx/{2025-03-01,2025-03-02}_{EUR,GBP,USD}.csv")
	verifyOracle(t, threeRep)

	// Two 3-letter prefixes with <4 files each stay separate rows (IMG/LOG do not merge).
	twoCodesSep := keysOf("IMG_0001.dat", "IMG_0002.dat", "IMG_0003.dat", "LOG_0001.dat", "LOG_0002.dat", "LOG_0003.dat")
	sSep := checkedSummary(t, twoCodesSep)
	checkRows(t, sSep, "3 IMG_{0001,0002,0003}.dat", "3 LOG_{0001,0002,0003}.dat")
	verifyOracle(t, twoCodesSep)

	// Two 3-letter codes with >=4 sibling files each in the same folder merge cleanly.
	twoCodesDeep := keysOf(
		"patch_0001_80N_CUR.tif", "patch_0002_80N_CUR.tif", "patch_0003_80N_CUR.tif", "patch_0004_80N_CUR.tif",
		"patch_0001_80N_PRO.tif", "patch_0002_80N_PRO.tif", "patch_0003_80N_PRO.tif", "patch_0004_80N_PRO.tif",
	)
	sDeep := checkedSummary(t, twoCodesDeep)
	checkRows(t, sDeep, "8 patch_{0001,0002,0003,0004}_80N_{CUR,PRO}.tif")
	verifyOracle(t, twoCodesDeep)

	// Four unrelated singletons do not open a code field.
	for _, in := range [][]Example{
		keysOf("CAT_01.jpg", "DOG_02.jpg", "SUN_03.jpg", "MAP_04.jpg"),
		keysOf("2024_API.md", "2024_CLI.md", "2024_FAQ.md", "2024_SDK.md"),
	} {
		s := checkedSummary(t, in)
		if !s.Abstain || len(s.Top) != 0 {
			t.Fatalf("four singletons should abstain, got %v", rowTitles(s))
		}
		verifyOracle(t, in)
	}

	// Lowercase/short siblings at a hyphenated 'e' place keep codeEvidence closed
	// when uppercase siblings are <80% (tmp/a cannot hitchhike on 6 uppercase codes).
	mixedCase := keysOf(
		"data-USA-01.csv", "data-GBR-02.csv", "data-FRA-03.csv",
		"data-DEU-04.csv", "data-JPN-05.csv", "data-CAN-06.csv",
		"data-tmp-01.csv", "data-a-01.csv",
	)
	sMix := checkedSummary(t, mixedCase)
	if !sMix.Abstain || len(sMix.Top) != 0 {
		t.Fatalf("mixed-case hyphenated singletons should abstain, got %v", rowTitles(sMix))
	}
	verifyOracle(t, mixedCase)

	// A large uppercase hyphenated collection with 2-letter uppercase codes and a
	// rare stray lowercase sibling (>=80% uppercase) still unifies cleanly.
	var dominantUpper []Example
	for _, code := range []string{"USA", "GBR", "FRA", "DEU", "JPN", "CAN", "RG", "NA"} {
		for n := 1; n <= 2; n++ {
			dominantUpper = append(dominantUpper, Example{Key: fmt.Sprintf("coll_ARC-%s-%02d.jsonl", code, n), Size: 100})
		}
	}
	dominantUpper = append(dominantUpper, Example{Key: "coll_ARC-tmp-01.jsonl", Size: 100})
	sDom := checkedSummary(t, dominantUpper)
	checkRows(t, sDom, "17 coll_ARC-{code · 9 values}-{01,02}.jsonl")
	verifyOracle(t, dominantUpper)

	// 3 unrelated singletons stay pinned and abstain.
	threeSing := keysOf("logs/2025-03-01_API.log", "logs/2025-03-02_WEB.log", "logs/2025-03-03_SQL.log")
	ssing := checkedSummary(t, threeSing)
	if !ssing.Abstain || len(ssing.Top) != 0 {
		t.Fatalf("3 singletons should abstain, got %v", rowTitles(ssing))
	}
	verifyOracle(t, threeSing)

	// Bare 3-letter uppercase stems stay literal and abstain.
	bare := keysOf("regions/POL.parquet", "regions/LVA.parquet", "regions/DEU.parquet", "regions/FRA.parquet", "regions/ESP.parquet", "regions/ITA.parquet")
	sb := checkedSummary(t, bare)
	if !sb.Abstain || len(sb.Top) != 0 {
		t.Fatalf("bare 3-letter stems should abstain, got %v", rowTitles(sb))
	}
	verifyOracle(t, bare)

	// Pinned one-digit / 'i' captures do not act as anchors to unlock upperCode,
	// and multi-parent matching upperCodes still stay pinned without a leaf anchor.
	for _, in := range [][]Example{
		keysOf("1_ABC.txt", "1_DEF.txt", "1_GHI.txt", "1_JKL.txt", "1_MNO.txt", "1_PQR.txt"),
		keysOf("part-1_ABC.txt", "part-1_DEF.txt", "part-1_GHI.txt", "part-1_JKL.txt", "part-1_MNO.txt", "part-1_PQR.txt"),
	} {
		s := checkedSummary(t, in)
		if !s.Abstain || len(s.Top) != 0 {
			t.Fatalf("pinned digit should not unlock upperCode, got %v", rowTitles(s))
		}
		verifyOracle(t, in)
	}
	multiParentNoAnchor := keysOf(
		"sub01/foo_CUR.tif", "sub01/foo_PRO.tif",
		"sub02/foo_CUR.tif", "sub02/foo_PRO.tif",
	)
	smp := checkedSummary(t, multiParentNoAnchor)
	checkRows(t, smp, "2 sub{01,02}/foo_CUR.tif", "2 sub{01,02}/foo_PRO.tif")
	verifyOracle(t, multiParentNoAnchor)

	// Constant 3-letter uppercase tokens spell literally with 0 capture slots,
	// and round-trip through Rules JSON and Predicate.Matches.
	constTags := keysOf(
		"variants/2025-03-01_GRM_WGS_chr1.vcf.gz",
		"variants/2025-03-01_GRM_WGS_chr2.vcf.gz",
		"variants/2025-03-01_GRM_WGS_chr3.vcf.gz",
		"variants/2025-03-01_GRM_WGS_chr4.vcf.gz",
	)
	sc := checkedSummary(t, constTags)
	checkRows(t, sc, "4 variants/2025-03-01_GRM_WGS_chr{1,2,3,4}.vcf.gz")
	if got := len(sc.Top[0].Rule.Fixed); got != 2 {
		t.Fatalf("constant upperCode tags Fixed len = %d, want 2 (%+v)", got, sc.Top[0].Rule)
	}
	if !sc.Top[0].Rule.Matches("variants/2025-03-01_GRM_WGS_chr9.vcf.gz", 10) || sc.Top[0].Rule.Matches("variants/2025-03-01_ALT_WGS_chr9.vcf.gz", 10) {
		t.Fatalf("pinned upperCode Predicate.Matches mismatch: %+v", sc.Top[0].Rule)
	}
	verifyOracle(t, constTags)

	// Two upperCode places in one filename: one stays pinned, one opens via repetition.
	twoCodes := keysOf(
		"batch/ABC_DEF_01.dat", "batch/ABC_DEF_02.dat",
		"batch/ABC_GHI_01.dat", "batch/ABC_GHI_02.dat",
		"batch/ABC_JKL_01.dat",
	)
	s2 := checkedSummary(t, twoCodes)
	checkRows(t, s2, "5 batch/ABC_{DEF,GHI,JKL}_{01,02}.dat")
	if got := len(s2.Top[0].Rule.Fixed); got != 2 {
		t.Fatalf("mixed pinned/open upperCode Fixed len = %d, want 2 (%+v)", got, s2.Top[0].Rule)
	}
	verifyOracle(t, twoCodes)

	// Mixed-length hyphenated codes (QA alongside DEV/STG) stay unified on 'e'.
	mixedHyphen := keysOf(
		"logs/app-01-QA.log", "logs/app-02-QA.log",
		"logs/app-01-DEV.log", "logs/app-02-DEV.log",
		"logs/app-01-STG.log", "logs/app-02-STG.log",
	)
	smh := checkedSummary(t, mixedHyphen)
	checkRows(t, smh, "6 logs/app-{01,02}-{DEV,QA,STG}.log")
	verifyOracle(t, mixedHyphen)

	// Constant upperCode beside opaque IDs stays literal while IDs unify.
	opaqueWithTag := keysOf(
		"runs/9VXXA7HFT_WGS.dat",
		"runs/3KLMN8PQR_WGS.dat",
		"runs/7BCDE2FGH_WGS.dat",
		"runs/4Z8N1R6T3_WGS.dat",
		"runs/6WXYZ5JKL_WGS.dat",
	)
	so := checkedSummary(t, opaqueWithTag)
	checkRows(t, so, "5 runs/{name · 5 values}_WGS.dat")
	if !so.Top[0].Rule.Matches("runs/8ABCD9EFG_WGS.dat", 10) || so.Top[0].Rule.Matches("runs/8ABCD9EFG_EXM.dat", 10) {
		t.Fatalf("opaque-ID with pinned upperCode Predicate.Matches mismatch: %+v", so.Top[0].Rule)
	}

	// Pinned single-prefix folder rule round-trips through Rules JSON and
	// Predicate.Matches accepts matching prefix while rejecting another prefix.
	pinnedDir := keysOf("reads/ERR000001/out.bam", "reads/ERR000002/out.bam", "reads/ERR000003/out.bam")
	sp2 := checkedSummary(t, pinnedDir)
	if !sp2.Top[0].Rule.Matches("reads/ERR000099/out.bam", 10) || sp2.Top[0].Rule.Matches("reads/SRR000099/out.bam", 10) {
		t.Fatalf("pinned prefixCode Predicate.Matches mismatch: %+v", sp2.Top[0].Rule)
	}
	sampler := NewSampler(InferenceSampleK)
	for _, x := range pinnedDir {
		if err := sampler.Add(x.Key, x.Size); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := Learn(context.Background(), sampler, "")
	if err != nil {
		t.Fatal(err)
	}
	reSum, err := roundTrip(t, rules).Recount(context.Background(), fromRows(pinnedDir), int64(len(pinnedDir)))
	if err != nil {
		t.Fatal(err)
	}
	checkRows(t, reSum, "3 reads/ERR{000001,000002,000003}/out.bam")
}
