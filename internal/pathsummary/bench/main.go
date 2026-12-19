// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build pathsummarybench

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/usage"
)

func main() {
	if len(os.Args) < 2 {
		usageExit()
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "replay":
		err = cmdReplay(os.Args[2:])
	case "sweep":
		err = cmdSweep(os.Args[2:])
	case "profile-one":
		err = cmdProfileOne(os.Args[2:])
	default:
		usageExit()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usageExit() {
	fmt.Fprintf(os.Stderr, "usage: bench <run|replay|sweep|profile-one> [flags]\n")
	os.Exit(2)
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	input := fs.String("input", "", "TSV file")
	columns := fs.String("columns", "size-key", "TSV column order: size-key or key-size")
	synth := fs.String("synthetic", "", "built-in synthetic dataset (mixed|repeated-512x32|genomics|commoncrawl|noise)")
	prefix := fs.String("prefix", "", "scope prefix ending in / or empty")
	sampleK := fs.Int("sample-k", 0, "override InferenceSampleK (0..65536)")
	disableFolders := fs.Bool("disable-folders", false, "disable repeated-folder search")
	workLimit := fs.Int("folder-work-limit", 0, "override folderWorkLimit (0=default, -1=unbounded)")
	noGenomics := fs.Bool("no-genomics", false, "disable genomics accession/population/sidecar priors")
	noFormatVocab := fs.Bool("no-format-vocab", false, "disable format/descriptor/reserved/product vocabularies")
	noPriors := fs.Bool("no-priors", false, "shorthand for --no-genomics --no-format-vocab")
	lanes := fs.Int("lanes", 4, "concurrent CountLane count for verification (must be >= 1 with --verify)")
	verify := fs.Bool("verify", true, "run Rules JSON, storedSummary, WriteTable, and concurrent CountLane checks")
	emitRules := fs.String("emit-rules", "", "write BenchRulesEnvelope JSON to path")
	emitInput := fs.String("emit-input", "", "write input as TSV (size<TAB>key) to path")
	format := fs.String("format", "text", "output format: text or json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if *input != "" && *synth != "" {
		return errors.New("cannot specify both --input and --synthetic")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("unsupported --format %q (want text or json)", *format)
	}

	files, err := loadDataset(*input, *columns, *synth)
	if err != nil {
		return err
	}
	if *emitInput != "" {
		if err := writeTSV(*emitInput, files); err != nil {
			return err
		}
	}

	cfg := pathsummary.ExperimentConfig{
		SampleK:         *sampleK,
		DisableFolders:  *disableFolders,
		FolderWorkLimit: *workLimit,
		NoGenomics:      *noGenomics || *noPriors,
		NoFormatVocab:   *noFormatVocab || *noPriors,
	}
	res, err := pathsummary.RunExperiment(context.Background(), files, pathsummary.RunOptions{
		Prefix: *prefix,
		Config: cfg,
		Lanes:  *lanes,
		Verify: *verify,
	})
	if err != nil {
		return err
	}
	if *emitRules != "" {
		envBytes, err := json.MarshalIndent(pathsummary.BenchRulesEnvelope{
			Config: cfg,
			Rules:  res.RulesJSON,
		}, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*emitRules, envBytes, 0o644); err != nil {
			return err
		}
	}
	if *format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	} else {
		fmt.Printf("files=%d rows=%d (folders=%d leaves=%d) covered=%.1f%% abstain=%v\n",
			res.Summary.Total.Count, len(res.Summary.Top), res.FolderRows, res.LeafRows,
			100*res.Summary.Covered.Count, res.Summary.Abstain)
		fmt.Printf("folder_work=%d/%d exhausted=%v stop=%q\n",
			res.FolderWork.Done, res.FolderWork.Limit, res.FolderWork.Exhausted, res.FolderWork.ExhaustedAt)
		fmt.Printf("timing: sample=%v learn=%v recount=%v parallel=%v verify=%s %s\n",
			res.SampleTime.Round(time.Microsecond), res.LearnTime.Round(time.Microsecond),
			res.RecountTime.Round(time.Microsecond), res.ParallelTime.Round(time.Microsecond),
			res.VerifyStatus, res.VerifyError)
		if res.TableRendered != "" {
			fmt.Println()
			fmt.Print(res.TableRendered)
		}
	}
	if res.VerifyStatus == pathsummary.VerifyFailed {
		return fmt.Errorf("differential verification failed: %s", res.VerifyError)
	}
	return nil
}

func cmdReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	rulesPath := fs.String("rules", "", "path to BenchRulesEnvelope or raw Rules JSON")
	input := fs.String("input", "", "TSV listing file")
	columns := fs.String("columns", "size-key", "TSV column order: size-key or key-size")
	lanes := fs.Int("lanes", 4, "concurrent CountLane count to cross-check (0=skip)")
	noGenomics := fs.Bool("no-genomics", false, "assert rules were learned with --no-genomics")
	noFormatVocab := fs.Bool("no-format-vocab", false, "assert rules were learned with --no-format-vocab")
	noPriors := fs.Bool("no-priors", false, "shorthand for --no-genomics --no-format-vocab")
	strictConfig := fs.Bool("strict-config", false, "require BenchRulesEnvelope and fail if caller ablation flags differ")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if *rulesPath == "" || *input == "" {
		return errors.New("replay requires --rules and --input")
	}
	if *lanes < 0 {
		return fmt.Errorf("--lanes %d must be non-negative", *lanes)
	}
	rulesRaw, err := os.ReadFile(*rulesPath)
	if err != nil {
		return err
	}
	files, err := readTSV(*input, *columns)
	if err != nil {
		return err
	}
	expected := pathsummary.ExperimentConfig{
		NoGenomics:    *noGenomics || *noPriors,
		NoFormatVocab: *noFormatVocab || *noPriors,
	}
	sum, err := pathsummary.ReplayRules(context.Background(), rulesRaw, expected, *strictConfig, files, *lanes)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(sum)
}

type sweepRow struct {
	Group         string                   `json:"group"`
	Case          string                   `json:"case"`
	Files         int64                    `json:"files"`
	CoveredPct    float64                  `json:"covered_pct"`
	FolderRows    int                      `json:"folder_rows"`
	LeafRows      int                      `json:"leaf_rows"`
	Abstain       bool                     `json:"abstain"`
	WorkDone      int                      `json:"work_done"`
	WorkLimit     int                      `json:"work_limit"`
	WorkExhausted bool                     `json:"work_exhausted"`
	WorkStop      string                   `json:"work_stop,omitempty"`
	Verify        pathsummary.VerifyStatus `json:"verify"`
	VerifyError   string                   `json:"verify_error,omitempty"`
	TopTemplate0  string                   `json:"top_template_0,omitempty"`
	CapReasons    string                   `json:"cap_reasons,omitempty"`
}

type rssRow struct {
	Case             string  `json:"case"`
	Files            int     `json:"files"`
	MaxRSSMB         float64 `json:"max_rss_mb"`
	SampleAllocMB    float64 `json:"sample_alloc_mb"`
	LearnAllocMB     float64 `json:"learn_alloc_mb"`
	RecountAllocMB   float64 `json:"recount_alloc_mb"`
	Parallel4AllocMB float64 `json:"parallel4_alloc_mb"`
	LearnMs          float64 `json:"learn_ms"`
	RecountMs        float64 `json:"recount_ms"`
	Parallel4Ms      float64 `json:"parallel4_ms"`
}

type sweepReport struct {
	GeneratedAt string     `json:"generated_at"`
	Cliffs      []sweepRow `json:"cliffs"`
	RSS         []rssRow   `json:"rss"`
}

func cmdSweep(args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	format := fs.String("format", "markdown", "output format: markdown or json")
	skipRSS := fs.Bool("skip-rss", false, "skip subprocess RSS profiling runs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if *format != "markdown" && *format != "json" {
		return fmt.Errorf("unsupported --format %q (want markdown or json)", *format)
	}

	ctx := context.Background()
	report := sweepReport{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	var firstErr error

	eval := func(group, name string, files []pathsummary.Example, cfg pathsummary.ExperimentConfig) error {
		res, err := pathsummary.RunExperiment(ctx, files, pathsummary.RunOptions{
			Config: cfg,
			Lanes:  4,
			Verify: true,
		})
		if err != nil {
			return fmt.Errorf("%s/%s: %w", group, name, err)
		}
		top0 := ""
		if len(res.Summary.Top) > 0 {
			top0 = res.Summary.Top[0].Template
		}
		report.Cliffs = append(report.Cliffs, sweepRow{
			Group:         group,
			Case:          name,
			Files:         res.Summary.Total.Count,
			CoveredPct:    100 * res.Summary.Covered.Count,
			FolderRows:    res.FolderRows,
			LeafRows:      res.LeafRows,
			Abstain:       res.Summary.Abstain,
			WorkDone:      res.FolderWork.Done,
			WorkLimit:     res.FolderWork.Limit,
			WorkExhausted: res.FolderWork.Exhausted,
			WorkStop:      res.FolderWork.ExhaustedAt,
			Verify:        res.VerifyStatus,
			VerifyError:   res.VerifyError,
			TopTemplate0:  top0,
			CapReasons:    strings.Join(res.Summary.Inference.Reasons, ","),
		})
		if res.VerifyStatus != pathsummary.VerifyPassed && firstErr == nil {
			firstErr = fmt.Errorf("%s/%s verification %s: %s", group, name, res.VerifyStatus, res.VerifyError)
		}
		return nil
	}

	// A1: identical repeated-folder clustering vs folderWorkLimit.
	for _, spec := range []struct {
		name         string
		siblings     int
		shapes       int
		heteroUnique int
	}{
		{"identical-512x20", 512, 20, 0},
		{"identical-512x32", 512, 32, 0},
		{"identical-449x40", 449, 40, 0},
		{"identical-450x40", 450, 40, 0},
		{"identical-315x80", 315, 80, 0},
		{"identical-316x80", 316, 80, 0},
		{"hetero-256x20+1", 256, 20, 1},
	} {
		if err := eval("A1", spec.name, synthRepeatedFolders("runs", spec.siblings, spec.shapes, spec.heteroUnique), pathsummary.ExperimentConfig{}); err != nil {
			return err
		}
	}

	// A2: sibling cap sweep around 512, the displacing() cliff at 682/683, and 1024.
	for _, sib := range []int{511, 512, 513, 600, 682, 683, 1023, 1024} {
		if err := eval("A2", fmt.Sprintf("siblings-%dx20", sib), synthRepeatedFolders("runs", sib, 20, 0), pathsummary.ExperimentConfig{}); err != nil {
			return err
		}
	}
	for _, sib := range []int{512, 513} {
		if err := eval("A2", fmt.Sprintf("siblings-%dx30", sib), synthRepeatedFolders("runs", sib, 30, 0), pathsummary.ExperimentConfig{}); err != nil {
			return err
		}
	}

	// A3: lexical depth-first budget starvation (aaa/ starves zzz/).
	zzzOnly := synthTwoFolderFamilies("zzz")
	if err := eval("A3", "zzz-alone", zzzOnly, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	aaaIdentical := mergeSorted(synthRepeatedFolders("aaa", 512, 40, 0), zzzOnly)
	if err := eval("A3", "aaa-identical-512x40+zzz", aaaIdentical, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	aaaHetero := mergeSorted(synthRepeatedFolders("aaa", 512, 40, 1), zzzOnly)
	if err := eval("A3", "aaa-hetero-512x40+1+zzz", aaaHetero, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}

	// A4: global 65,536 sample_limit cliff (K-1, K, K+1, 70k) plus a sampled
	// repeated-folder case with equal small sizes (no heavy-slot protection)
	// illustrating p^S core collapse under sampling.
	for _, total := range []int{65535, 65536, 65537, 70000} {
		if err := eval("A4", fmt.Sprintf("word-folders-N=%d", total), synthSampleLimitCliff(total), pathsummary.ExperimentConfig{}); err != nil {
			return err
		}
	}
	for _, sampleK := range []int{0, 1024} {
		label := "repeated-32x20-complete"
		if sampleK > 0 {
			label = fmt.Sprintf("repeated-32x20-sampleK=%d", sampleK)
		}
		// Add 4,000 equal-size unrelated files so sampling rate p ~ 0.22 without heavy-slot bias.
		files := synthSampledRepeatedFolders(32, 20, 4000)
		if err := eval("A4", label, files, pathsummary.ExperimentConfig{SampleK: sampleK}); err != nil {
			return err
		}
	}

	// Metamorphic checks: negative control + genuine input-permutation invariance.
	if err := eval("Meta", "negative-control-noise-2000", synthNoise(2000), pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	if err := checkShuffleMetamorphic(ctx, &report, &firstErr); err != nil {
		return err
	}

	// Split prior ablations (--no-genomics vs --no-format-vocab).
	genomics := synthGenomics()
	if err := eval("Priors", "genomics-default", genomics, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	if err := eval("Priors", "genomics-no-genomics", genomics, pathsummary.ExperimentConfig{NoGenomics: true}); err != nil {
		return err
	}
	if err := eval("Priors", "genomics-no-format-vocab", genomics, pathsummary.ExperimentConfig{NoFormatVocab: true}); err != nil {
		return err
	}
	fmtVocab := synthFormatVocab()
	if err := eval("Priors", "formatvocab-default", fmtVocab, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	if err := eval("Priors", "formatvocab-no-format-vocab", fmtVocab, pathsummary.ExperimentConfig{NoFormatVocab: true}); err != nil {
		return err
	}
	cc := synthCommonCrawl()
	if err := eval("Priors", "commoncrawl-default", cc, pathsummary.ExperimentConfig{}); err != nil {
		return err
	}
	if err := eval("Priors", "commoncrawl-no-format-vocab", cc, pathsummary.ExperimentConfig{NoFormatVocab: true}); err != nil {
		return err
	}

	// Subprocess peak RSS (Linux VmHWM) & streaming per-phase allocation profile.
	if !*skipRSS {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable for subprocess RSS profile: %w", err)
		}
		for _, n := range []int{10000, 100000, 300000} {
			row, err := runSubprocessProfile(ctx, exe, n)
			if err != nil {
				return err
			}
			report.RSS = append(report.RSS, row)
		}
	}

	if *format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		printMarkdown(report)
	}
	return firstErr
}

func checkShuffleMetamorphic(ctx context.Context, report *sweepReport, firstErr *error) error {
	for _, spec := range []struct {
		name    string
		n       int
		sampleK int
	}{
		{"sampler-shuffle-invariance-1000", 1000, 0},
		{"sampler-shuffle-invariance-sampled-2000", 2000, 512},
	} {
		base := synthShuffledCounters(spec.n)
		cfg := pathsummary.ExperimentConfig{SampleK: spec.sampleK}
		resA, err := pathsummary.RunExperiment(ctx, base, pathsummary.RunOptions{Config: cfg, Lanes: 4, Verify: true})
		if err != nil {
			return err
		}
		// Feed Sampler in a shuffled order while recounting in canonical key order:
		// Sampler must produce identical Rules JSON regardless of feed order,
		// both when complete and when SHA-256 priority / heavy-slot eviction runs.
		shuffled := slices.Clone(base)
		rng := rand.New(rand.NewPCG(77, 88))
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		limit := pathsummary.InferenceSampleK
		if spec.sampleK > 0 {
			limit = spec.sampleK
		}
		s := pathsummary.NewSampler(limit)
		for _, f := range shuffled {
			if err := s.Add(f.Key, f.Size); err != nil {
				return err
			}
		}
		rulesB, err := pathsummary.Learn(ctx, s, "")
		if err != nil {
			return err
		}
		rulesBJSON, err := json.Marshal(rulesB)
		if err != nil {
			return err
		}
		status := resA.VerifyStatus
		vErr := resA.VerifyError
		if status != pathsummary.VerifyPassed && *firstErr == nil {
			*firstErr = fmt.Errorf("Meta/%s verification %s: %s", spec.name, status, vErr)
		}
		if string(rulesBJSON) != string(resA.RulesJSON) {
			status = pathsummary.VerifyFailed
			vErr = "shuffled sampler produced different Rules JSON"
			if *firstErr == nil {
				*firstErr = errors.New(vErr)
			}
		}
		top0 := ""
		if len(resA.Summary.Top) > 0 {
			top0 = resA.Summary.Top[0].Template
		}
		report.Cliffs = append(report.Cliffs, sweepRow{
			Group:         "Meta",
			Case:          spec.name,
			Files:         resA.Summary.Total.Count,
			CoveredPct:    100 * resA.Summary.Covered.Count,
			FolderRows:    resA.FolderRows,
			LeafRows:      resA.LeafRows,
			Abstain:       resA.Summary.Abstain,
			WorkDone:      resA.FolderWork.Done,
			WorkLimit:     resA.FolderWork.Limit,
			WorkExhausted: resA.FolderWork.Exhausted,
			Verify:        status,
			VerifyError:   vErr,
			TopTemplate0:  top0,
		})
	}
	return nil
}

func runSubprocessProfile(ctx context.Context, exe string, scale int) (rssRow, error) {
	cmd := exec.CommandContext(ctx, exe, "profile-one", "--scale", strconv.Itoa(scale))
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return rssRow{}, fmt.Errorf("profile-one %d: %v: %s", scale, err, string(ee.Stderr))
		}
		return rssRow{}, fmt.Errorf("profile-one %d: %w", scale, err)
	}
	var row rssRow
	if err := json.Unmarshal(out, &row); err != nil {
		return rssRow{}, fmt.Errorf("decode profile-one %d: %w", scale, err)
	}
	return row, nil
}

// cmdProfileOne streams a deterministic sorted mixed listing of --scale keys
// without holding the input slice in RAM, measuring per-phase TotalAlloc deltas
// and post-exec peak RSS (/proc/self/status VmHWM on Linux).
func cmdProfileOne(args []string) error {
	fs := flag.NewFlagSet("profile-one", flag.ContinueOnError)
	scale := fs.Int("scale", 10000, "exact number of streamed keys")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if *scale <= 0 {
		return errors.New("--scale must be positive")
	}

	ctx := context.Background()
	mb := func(b uint64) float64 { return float64(b) / (1024 * 1024) }
	totalAlloc := func() uint64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.TotalAlloc
	}

	// Stream exact `scale` keys in strict lexicographical order across 5
	// prefixes without materializing an input slice on the heap.
	stream := func(emit func(key string, size int64) error) error {
		n := *scale
		p0 := n / 5
		p1 := n / 5
		p2 := n / 5
		p3 := n / 5
		p4 := n - (p0 + p1 + p2 + p3)
		prev := ""
		send := func(key string, size int64) error {
			if prev != "" && key <= prev {
				return fmt.Errorf("profile-one stream out of order: %q after %q", key, prev)
			}
			prev = key
			return emit(key, size)
		}
		perDay0 := max(1, (p0+27)/28)
		for i := range p0 {
			day := 1 + i/perDay0
			inDay := i % perDay0
			hr := (inDay * 24) / perDay0
			mn := ((inDay * 1440) / perDay0) % 60
			sc := ((inDay * 86400) / perDay0) % 60
			if err := send(fmt.Sprintf("events/2026-01-%02dT%02d:%02d:%02dZ-%07d.json.gz", day, hr, mn, sc, i), int64(300+i%3000)); err != nil {
				return err
			}
		}
		perDay1 := max(1, (p1+27)/28)
		for i := range p1 {
			day := 1 + i/perDay1
			if err := send(fmt.Sprintf("logs/2026-01-%02d/part-%07d.parquet", day, i), int64(1000+i%9000)); err != nil {
				return err
			}
		}
		perSib := max(1, (p2+39)/40)
		perShape := max(1, (perSib+14)/15)
		for i := range p2 {
			sib := i / perSib
			shape := (i % perSib) / perShape
			if err := send(fmt.Sprintf("runs/sample_%s/report_%s_%07d.txt", word(sib), word(shape), i), int64(400+i%2000)); err != nil {
				return err
			}
		}
		perBucket := max(1, (p3+255)/256)
		for i := range p3 {
			bucket := i / perBucket
			if err := send(fmt.Sprintf("shards/%02x/%016x.bin", bucket, uint64(i)*0x10001), int64(500+i%4000)); err != nil {
				return err
			}
		}
		perMonth := max(1, (p4+11)/12)
		for i := range p4 {
			month := 1 + i/perMonth
			if err := send(fmt.Sprintf("warehouse/year=2026/month=%02d/chunk_%07d.snappy.parquet", month, i), int64(2000+i%8000)); err != nil {
				return err
			}
		}
		return nil
	}

	// 1. Sample
	a0 := totalAlloc()
	s := pathsummary.NewSampler(pathsummary.InferenceSampleK)
	if err := stream(func(key string, size int64) error {
		return s.Add(key, size)
	}); err != nil {
		return err
	}
	sampleAlloc := totalAlloc() - a0

	// 2. Learn
	a1 := totalAlloc()
	t1 := time.Now()
	rules, err := pathsummary.Learn(ctx, s, "")
	if err != nil {
		return err
	}
	learnDur := time.Since(t1)
	learnAlloc := totalAlloc() - a1

	// 3. Single-lane Recount
	a2 := totalAlloc()
	t2 := time.Now()
	recountSum, err := rules.Recount(ctx, stream, int64(*scale))
	if err != nil {
		return err
	}
	recountDur := time.Since(t2)
	recountAlloc := totalAlloc() - a2

	// 4. Concurrent 4-lane Count + usage.Tally
	a3 := totalAlloc()
	t3 := time.Now()
	tally := usage.NewTally()
	c := rules.Count(int64(*scale))
	const numLanes = 4
	chs := make([]chan pathsummary.Example, numLanes)
	errs := make([]error, numLanes)
	var wg sync.WaitGroup
	for i := range numLanes {
		chs[i] = make(chan pathsummary.Example, 256)
		wg.Go(func() {
			lane := c.Lane()
			for f := range chs[i] {
				if errs[i] != nil {
					continue // drain channel so producer never deadlocks
				}
				if err := lane.Add(f.Key, f.Size); err != nil {
					errs[i] = err
				}
			}
			if errs[i] == nil {
				if err := c.Fold(lane); err != nil {
					errs[i] = err
				}
			}
		})
	}
	idx := 0
	streamErr := stream(func(key string, size int64) error {
		if err := tally.AddObject([]byte(key), size); err != nil {
			return err
		}
		chs[idx%numLanes] <- pathsummary.Example{Key: key, Size: size}
		idx++
		return nil
	})
	for _, ch := range chs {
		close(ch)
	}
	wg.Wait()
	if streamErr != nil {
		return streamErr
	}
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	figs := tally.Result()
	direct := usage.BucketDirect(figs.Direct, figs.Children)
	parSum, err := c.Summary(ctx, pathsummary.ScopeFigures{
		Total:    pathsummary.Measure{Count: figs.Total.Objects, Size: figs.Total.Bytes, Unsized: figs.Total.Unsized},
		Direct:   pathsummary.Measure{Count: direct.Objects, Size: direct.Bytes, Unsized: direct.Unsized},
		Children: figs.Children,
	})
	if err != nil {
		return err
	}
	parDur := time.Since(t3)
	parAlloc := totalAlloc() - a3

	recRaw, err := pathsummary.EncodeStored(recountSum)
	if err != nil {
		return err
	}
	parRaw, err := pathsummary.EncodeStored(parSum)
	if err != nil {
		return err
	}
	if string(recRaw) != string(parRaw) {
		return errors.New("profile-one: parallel CountLane summary differs from Recount")
	}

	maxRSSMB, err := processPeakRSSMB()
	if err != nil {
		return err
	}

	row := rssRow{
		Case:             fmt.Sprintf("stream-%dk", *scale/1000),
		Files:            *scale,
		MaxRSSMB:         maxRSSMB,
		SampleAllocMB:    mb(sampleAlloc),
		LearnAllocMB:     mb(learnAlloc),
		RecountAllocMB:   mb(recountAlloc),
		Parallel4AllocMB: mb(parAlloc),
		LearnMs:          float64(learnDur.Microseconds()) / 1000,
		RecountMs:        float64(recountDur.Microseconds()) / 1000,
		Parallel4Ms:      float64(parDur.Microseconds()) / 1000,
	}
	return json.NewEncoder(os.Stdout).Encode(row)
}

// processPeakRSSMB returns this process's peak resident set size (VmHWM) in
// MiB after execve on Linux via /proc/self/status. On platforms without
// /proc/self/status it returns 0 without error.
func processPeakRSSMB() (float64, error) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			fields := strings.Fields(rest)
			if len(fields) >= 1 {
				kib, err := strconv.ParseFloat(fields[0], 64)
				if err != nil {
					return 0, fmt.Errorf("parse VmHWM %q: %w", fields[0], err)
				}
				return kib / 1024.0, nil
			}
		}
	}
	return 0, errors.New("VmHWM field not found in /proc/self/status")
}

func printMarkdown(r sweepReport) {
	fmt.Printf("# `pathsummary` Cliff Sweep & Peak RSS Profile (%s)\n\n", r.GeneratedAt)
	fmt.Println("## Cliff, Starvation, Metamorphic & Ablation Matrix")
	fmt.Println()
	fmt.Println("| Group | Case | Files | Covered | Folder rows | Leaf rows | Abstain | Work done / limit | Exhausted | Verify | Top[0] |")
	fmt.Println("|---|---|---:|---:|---:|---:|---|---:|---|---|---|")
	for _, c := range r.Cliffs {
		exh := "no"
		if c.WorkExhausted {
			exh = "YES (" + c.WorkStop + ")"
		}
		fmt.Printf("| %s | `%s` | %d | %.1f%% | %d | %d | %v | %d / %d | %s | %s | `%s` |\n",
			c.Group, c.Case, c.Files, c.CoveredPct, c.FolderRows, c.LeafRows, c.Abstain,
			c.WorkDone, c.WorkLimit, exh, c.Verify, c.TopTemplate0)
	}
	if len(r.RSS) > 0 {
		fmt.Println("\n## Subprocess Peak RSS (VmHWM) & Streaming Per-Phase Allocations")
		fmt.Println()
		fmt.Println("| Scale | Files | VmHWM MB | Sample Alloc MB | Learn Alloc MB | Recount Alloc MB | Parallel4 Alloc MB | Learn ms | Recount ms | Parallel4 ms |")
		fmt.Println("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
		for _, m := range r.RSS {
			fmt.Printf("| `%s` | %d | %.2f | %.2f | %.2f | %.2f | %.2f | %.1f | %.1f | %.1f |\n",
				m.Case, m.Files, m.MaxRSSMB, m.SampleAllocMB, m.LearnAllocMB,
				m.RecountAllocMB, m.Parallel4AllocMB, m.LearnMs, m.RecountMs, m.Parallel4Ms)
		}
	}
}

func word(n int) string {
	b := []byte{'a', 'a', 'a', 'a'}
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = byte('a' + n%26)
		n /= 26
	}
	return string(b)
}

func synthRepeatedFolders(root string, siblings, shapes, uniquePerSibling int) []pathsummary.Example {
	out := make([]pathsummary.Example, 0, siblings*(shapes+uniquePerSibling))
	for s := range siblings {
		sibName := "sample_" + word(s)
		for t := range shapes {
			out = append(out, pathsummary.Example{
				Key:  fmt.Sprintf("%s/%s/report_%s.txt", root, sibName, word(t)),
				Size: 100,
			})
		}
		for u := range uniquePerSibling {
			out = append(out, pathsummary.Example{
				Key:  fmt.Sprintf("%s/%s/extra_%s_%s.dat", root, sibName, word(s), word(u)),
				Size: 100,
			})
		}
	}
	sortExamples(out)
	return out
}

func synthSampledRepeatedFolders(siblings, shapes, background int) []pathsummary.Example {
	out := synthRepeatedFolders("runs", siblings, shapes, 0)
	for i := range background {
		out = append(out, pathsummary.Example{
			Key:  fmt.Sprintf("events/item-%06d.json", i),
			Size: 100, // identical size to repeated-folder files -> no heavy-slot protection
		})
	}
	sortExamples(out)
	return out
}

func synthTwoFolderFamilies(root string) []pathsummary.Example {
	var out []pathsummary.Example
	for _, family := range []string{"alpha", "beta"} {
		for s := range 8 {
			sibName := "run_" + word(s)
			for t := range 20 {
				out = append(out, pathsummary.Example{
					Key:  fmt.Sprintf("%s/%s/%s/metric_%s.csv", root, family, sibName, word(t)),
					Size: 500,
				})
			}
		}
	}
	sortExamples(out)
	return out
}

func synthSampleLimitCliff(total int) []pathsummary.Example {
	names := []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliet"}
	out := make([]pathsummary.Example, 0, total)
	for _, dir := range names {
		for i := range 5 {
			out = append(out, pathsummary.Example{
				Key:  fmt.Sprintf("regions/%s/summary_%02d.parquet", dir, i),
				Size: 100, // equal size so heavy slots do not protect regions/
			})
		}
	}
	rem := max(0, total-len(out))
	for i := range rem {
		out = append(out, pathsummary.Example{
			Key:  fmt.Sprintf("events/batch-%06d.json", i),
			Size: 100,
		})
	}
	sortExamples(out)
	return out
}

func synthNoise(n int) []pathsummary.Example {
	r := rand.New(rand.NewPCG(42, 99))
	const letters = "abcdefghijklmnopqrstuvwxyz"
	out := make([]pathsummary.Example, 0, n)
	for range n {
		depth := 1 + r.IntN(3)
		parts := make([]string, depth)
		for d := range depth {
			ln := 5 + r.IntN(8)
			buf := make([]byte, ln)
			for j := range buf {
				buf[j] = letters[r.IntN(len(letters))]
			}
			parts[d] = string(buf)
		}
		out = append(out, pathsummary.Example{Key: strings.Join(parts, "/"), Size: int64(10 + r.IntN(5000))})
	}
	sortExamples(out)
	return compactExamples(out)
}

func synthShuffledCounters(n int) []pathsummary.Example {
	out := make([]pathsummary.Example, 0, n)
	for i := range n {
		out = append(out, pathsummary.Example{
			Key:  fmt.Sprintf("data/part-%05d.parquet", i),
			Size: int64(1000 + (i*37)%500),
		})
	}
	sortExamples(out)
	return out
}

func synthGenomics() []pathsummary.Example {
	var out []pathsummary.Example
	prefixes := []string{"HG", "NA"}
	pops := []string{"GBR", "CEU", "YRI", "CHB"}
	for i := range 80 {
		acc := fmt.Sprintf("%s%05d", prefixes[i%len(prefixes)], i+1)
		pop := pops[i%len(pops)]
		base := fmt.Sprintf("alignments/%s.%s.final.cram", acc, pop)
		out = append(out,
			pathsummary.Example{Key: base, Size: 500_000},
			pathsummary.Example{Key: base + ".crai", Size: 2_000},
		)
	}
	out = append(out, pathsummary.Example{Key: "README.md", Size: 1024})
	sortExamples(out)
	return out
}

func synthCommonCrawl() []pathsummary.Example {
	var out []pathsummary.Example
	for i := range 60 {
		for _, prod := range []string{"warc", "wat", "wet"} {
			ext := ".warc.gz"
			if prod != "warc" {
				ext = ".warc." + prod + ".gz"
			}
			out = append(out, pathsummary.Example{
				Key:  fmt.Sprintf("crawl-data/CC-MAIN-2025-10/segments/1700000000000.1/%s/CC-MAIN-20250301000000-20250301010000-%05d%s", prod, i, ext),
				Size: 100_000,
			})
		}
	}
	sortExamples(out)
	return out
}

func synthMixedScale(n int) []pathsummary.Example {
	out := make([]pathsummary.Example, 0, n)
	r := rand.New(rand.NewPCG(7, 11))
	for i := range n {
		switch i % 5 {
		case 0:
			out = append(out, pathsummary.Example{Key: fmt.Sprintf("logs/2026-01-%02d/part-%06d.parquet", 1+i%28, i), Size: int64(1000 + r.IntN(9000))})
		case 1:
			out = append(out, pathsummary.Example{Key: fmt.Sprintf("shards/%02x/%016x.bin", i%256, r.Uint64()), Size: int64(500 + r.IntN(4000))})
		case 2:
			out = append(out, pathsummary.Example{Key: fmt.Sprintf("warehouse/year=2026/month=%02d/chunk_%06d.snappy.parquet", 1+i%12, i), Size: int64(2000 + r.IntN(8000))})
		case 3:
			out = append(out, pathsummary.Example{Key: fmt.Sprintf("runs/sample_%s/report_%s.txt", word(i%40), word((i/40)%15)), Size: int64(400 + r.IntN(2000))})
		default:
			out = append(out, pathsummary.Example{Key: fmt.Sprintf("events/2026-01-%02dT%02d:%02d:%02dZ-%06d.json.gz", 1+i%28, i%24, (i/24)%60, (i/1440)%60, i), Size: int64(300 + r.IntN(3000))})
		}
	}
	sortExamples(out)
	return compactExamples(out)
}

func sortExamples(a []pathsummary.Example) {
	slices.SortFunc(a, func(x, y pathsummary.Example) int { return strings.Compare(x.Key, y.Key) })
}

func compactExamples(a []pathsummary.Example) []pathsummary.Example {
	return slices.CompactFunc(a, func(x, y pathsummary.Example) bool { return x.Key == y.Key })
}

func mergeSorted(a, b []pathsummary.Example) []pathsummary.Example {
	out := make([]pathsummary.Example, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch c := strings.Compare(a[i].Key, b[j].Key); {
		case c < 0:
			out = append(out, a[i])
			i++
		case c > 0:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}

func synthFormatVocab() []pathsummary.Example {
	out := []pathsummary.Example{
		{Key: "LICENSE", Size: 1200},
		{Key: "README.md", Size: 2400},
	}
	// Reserved folders (docs, metadata) stay separate under default format
	// vocabularies and collapse into {1} under --no-format-vocab.
	for _, dir := range []string{"alpha", "beta", "gamma", "docs", "metadata"} {
		for i := range 20 {
			out = append(out, pathsummary.Example{
				Key:  fmt.Sprintf("dataset/%s/part-%05d.snappy.parquet", dir, i),
				Size: int64(4000 + i),
			})
		}
	}
	sortExamples(out)
	return out
}

func loadDataset(inputPath, columns, synth string) ([]pathsummary.Example, error) {
	if inputPath != "" {
		return readTSV(inputPath, columns)
	}
	switch synth {
	case "", "mixed":
		return synthMixedScale(10000), nil
	case "repeated-512x32":
		return synthRepeatedFolders("runs", 512, 32, 0), nil
	case "genomics":
		return synthGenomics(), nil
	case "commoncrawl":
		return synthCommonCrawl(), nil
	case "noise":
		return synthNoise(2000), nil
	default:
		return nil, fmt.Errorf("unknown synthetic dataset %q", synth)
	}
}

func readTSV(path, columns string) ([]pathsummary.Example, error) {
	if columns != "size-key" && columns != "key-size" {
		return nil, fmt.Errorf("unsupported --columns %q (want size-key or key-size)", columns)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []pathsummary.Example
	seen := map[string]bool{}
	br := bufio.NewReaderSize(f, 64*1024)
	lineNo := 0
	for {
		line, rErr := br.ReadString('\n')
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			return nil, rErr
		}
		if line == "" && errors.Is(rErr, io.EOF) {
			break
		}
		lineNo++
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			if errors.Is(rErr, io.EOF) {
				break
			}
			continue
		}
		if strings.ContainsRune(line, '\r') {
			return nil, fmt.Errorf("%s:%d: contains carriage return (convert CRLF to LF)", path, lineNo)
		}
		a, b, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("%s:%d: missing tab separator", path, lineNo)
		}
		if strings.ContainsRune(b, '\t') {
			return nil, fmt.Errorf("%s:%d: expected exactly two tab-separated columns", path, lineNo)
		}
		var key, sizeStr string
		if columns == "size-key" {
			sizeStr, key = a, b
		} else {
			key, sizeStr = a, b
		}
		if key == "" {
			return nil, fmt.Errorf("%s:%d: empty key", path, lineNo)
		}
		if strings.HasPrefix(sizeStr, "+") {
			return nil, fmt.Errorf("%s:%d: invalid size %q (leading plus not allowed)", path, lineNo, sizeStr)
		}
		size, err := strconv.ParseInt(sizeStr, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: invalid size %q: %w", path, lineNo, sizeStr, err)
		}
		if size < pathsummary.UnknownLength {
			return nil, fmt.Errorf("%s:%d: invalid size %d (must be >= %d)", path, lineNo, size, pathsummary.UnknownLength)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s:%d: duplicate key %q", path, lineNo, key)
		}
		seen[key] = true
		out = append(out, pathsummary.Example{Key: key, Size: size})
		if errors.Is(rErr, io.EOF) {
			break
		}
	}
	sortExamples(out)
	return out, nil
}

func writeTSV(path string, files []pathsummary.Example) (retErr error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cErr := f.Close(); cErr != nil && retErr == nil {
			retErr = cErr
		}
	}()
	bw := bufio.NewWriter(f)
	for _, x := range files {
		if strings.ContainsAny(x.Key, "\t\r\n") {
			return fmt.Errorf("key %q contains tab or newline and cannot be encoded as TSV", x.Key)
		}
		if _, err := fmt.Fprintf(bw, "%d\t%s\n", x.Size, x.Key); err != nil {
			return err
		}
	}
	return bw.Flush()
}
