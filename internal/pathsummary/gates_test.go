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
		false: {"v2": "v@n", "s3": "s@n", "md5": "md@n", "utf8": "utf@n", "x86_64": "x@n_@n", "h264": "h@n", "2024": "@y", "2100": "@y", "part-0001": "part-@n", "20250307": "@D", "2025-03-07": "@d", "2024-02-29": "@d", "2025-02-29": "@y-@n-@n", "2100-01-01": "@d", "deadbeef": "deadbeef", "550E8400-E29B-41D4-A716-446655440000": "@u", "ERR000001": "@c@n", "run-001": "run-@n", "step1000": "step@n", "a.tar.gz": "a.tar.gz", "x.snappy.parquet": "x.snappy.parquet", "part-00000-550e8400-e29b-41d4-a716-446655440000-c000.snappy.parquet": "part-@n-@u-c@n.snappy.parquet", "syslog.1.gz": "syslog.@i.gz", "a.7z.001": "a.@jz.@n", ".bashrc": ".bashrc", ".env": ".env", "name.": "name.", "README": "README", "file{1}.txt": "file{1}.txt", "2025-02-31T03:04:05Z.log": "@y-@n-31T03:04:05Z.log"},
		true:  {"key=": "key=", "a=b=c": "a=@p", "a-b=7": "a-b=@p", "9bad=x": "9bad=x", "𐐀=x": "𐐀=x"},
	} {
		for s, want := range cases {
			if got := strings.ReplaceAll(scanSegment(s, dir).shape, mark, "@"); got != want {
				t.Errorf("%s: %s want %s", s, got, want)
			}
		}
	}
	for s, want := range map[string]string{"x.zstd.parquet": ".zstd.parquet", "x.gz.parquet": ".gz.parquet", "x.lz4.parquet": ".lz4.parquet", "x.tsv.zst": ".tsv.zst", "x.7z": ".7z", "x.7z.001": "", "x.123456789": "", "x.ABCDEFGHI": "", "x.vcf.gz.tbi": ".tbi", "x.JPG": ".JPG", "x.tar.gz.sha256": ".sha256", "x.tar.gz.sha512": ".sha512", "x.sqlite3": ".sqlite3", "x.blake2b": ".blake2b", "x.part01": "", "x.a1b2c3": "", "x.run2025": "", "x.01part": ""} {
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
		if e != nil || len(r.Top) != 1 || r.Top[0].Measure.Count != 5000 || r.Loose.Measure.Count != 16 {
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
	if e != nil || len(r.Top) != 1 || r.Top[0].Measure.Count != 5000 || r.Loose.Measure.Count != 1 {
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
	if e != nil || r.Total.Count != 1<<24 || r.Loose.Measure.Count != 1<<24 {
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
	if e != nil || len(r.Top) != 1 || len(r.Top[0].Fields) != 1 || r.Top[0].Fields[0].Complete || r.Loose.Measure.Size != 5 || !r.Inference.Capped {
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
	if e != nil || len(r.Largest) == 0 || r.Largest[0].Key != "unexpected.dump" || r.Loose.Measure.Size != 1<<50 || r.Loose.Sample[0].Key != "unexpected.dump" {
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
	if !r.Abstain || r.Loose.Measure.Count != 7 {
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
		if e != nil || r.Total.Count != 3 || r.Loose.Measure.Size != 8 || len(r.Loose.Sample) != 1 || r.Loose.Sample[0].Size != 4 {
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
