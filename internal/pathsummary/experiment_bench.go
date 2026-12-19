// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build pathsummarybench

package pathsummary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/varveio/varve/internal/usage"
)

// ExperimentConfig holds internal ablation knobs compiled only under
// -tags pathsummarybench. Production builds cannot reference or construct it.
type ExperimentConfig struct {
	SampleK         int  `json:"sample_k,omitempty"`
	DisableFolders  bool `json:"disable_folders,omitempty"`
	FolderWorkLimit int  `json:"folder_work_limit,omitempty"`
	NoGenomics      bool `json:"no_genomics,omitempty"`
	NoFormatVocab   bool `json:"no_format_vocab,omitempty"`
}

func (c ExperimentConfig) validate() error {
	if c.SampleK < 0 || c.SampleK > InferenceSampleK {
		return fmt.Errorf("sample_k %d out of range [0, %d]", c.SampleK, InferenceSampleK)
	}
	return nil
}

func (c ExperimentConfig) effectiveSampleK() int {
	if c.SampleK > 0 {
		return c.SampleK
	}
	return InferenceSampleK
}

func (c ExperimentConfig) hasPriorAblation() bool {
	return c.NoGenomics || c.NoFormatVocab
}

var benchPriorsMu sync.RWMutex

func (c ExperimentConfig) withPriors(fn func() error) error {
	if !c.hasPriorAblation() {
		benchPriorsMu.RLock()
		defer benchPriorsMu.RUnlock()
		return fn()
	}
	benchPriorsMu.Lock()
	defer benchPriorsMu.Unlock()

	savedVocab := vocabulary
	savedTokenPriors := domainTokenPriors
	if c.NoGenomics {
		domainTokenPriors = false
		vocabulary.sidecars = nil
	}
	if c.NoFormatVocab {
		vocabulary.descriptors = nil
		vocabulary.reserved = nil
		vocabulary.parquet = nil
		vocabulary.compression = nil
		vocabulary.products = nil
	}
	defer func() {
		vocabulary = savedVocab
		domainTokenPriors = savedTokenPriors
	}()
	return fn()
}

// VerifyStatus reports whether differential verification passed, failed, or was skipped.
type VerifyStatus string

const (
	VerifyPassed  VerifyStatus = "passed"
	VerifyFailed  VerifyStatus = "failed"
	VerifySkipped VerifyStatus = "skipped"
)

// FolderWorkStats reports comparison budget consumption for repeated-folder search.
type FolderWorkStats struct {
	Done        int    `json:"done"`
	Limit       int    `json:"limit"`
	Exhausted   bool   `json:"exhausted"`
	ExhaustedAt string `json:"exhausted_at,omitempty"`
}

// RunOptions configures one benchmark execution.
type RunOptions struct {
	Prefix string
	Config ExperimentConfig
	Lanes  int
	Verify bool
}

// BenchRulesEnvelope pairs serialized Rules JSON with the ExperimentConfig
// active when they were learned, so fresh-process replay can enforce parity.
type BenchRulesEnvelope struct {
	Config ExperimentConfig `json:"config"`
	Rules  json.RawMessage  `json:"rules"`
}

// ExperimentResult captures one Sampler -> Learn -> Rules -> Recount run.
type ExperimentResult struct {
	Summary       Summary          `json:"summary"`
	Config        ExperimentConfig `json:"config"`
	RulesJSON     json.RawMessage  `json:"rules_json,omitempty"`
	FolderWork    FolderWorkStats  `json:"folder_work"`
	SampleTime    time.Duration    `json:"sample_ns"`
	LearnTime     time.Duration    `json:"learn_ns"`
	RecountTime   time.Duration    `json:"recount_ns"`
	ParallelTime  time.Duration    `json:"parallel_ns,omitempty"`
	VerifyStatus  VerifyStatus     `json:"verify_status"`
	VerifyError   string           `json:"verify_error,omitempty"`
	FolderRows    int              `json:"folder_rows"`
	LeafRows      int              `json:"leaf_rows"`
	RulesBytes    int              `json:"rules_bytes"`
	StoredBytes   int              `json:"stored_bytes"`
	TableRendered string           `json:"-"`
}

// RunExperiment runs Sampler -> Learn -> Rules.MarshalJSON -> Recount and,
// when opts.Verify is true, cross-checks reloaded Rules JSON, storedSummary
// round-trip, and concurrent multi-lane CountLane parity.
func RunExperiment(ctx context.Context, files []Example, opts RunOptions) (ExperimentResult, error) {
	if err := opts.Config.validate(); err != nil {
		return ExperimentResult{}, err
	}
	res := ExperimentResult{
		Config:       opts.Config,
		VerifyStatus: VerifySkipped,
	}
	err := opts.Config.withPriors(func() error {
		t0 := time.Now()
		s := NewSampler(opts.Config.effectiveSampleK())
		for _, f := range files {
			if err := s.Add(f.Key, f.Size); err != nil {
				return err
			}
		}
		res.SampleTime = time.Since(t0)

		t1 := time.Now()
		rules, work, err := learnWithWork(ctx, s, opts.Prefix, opts.Config.FolderWorkLimit, opts.Config.DisableFolders)
		if err != nil {
			return err
		}
		res.LearnTime = time.Since(t1)
		res.FolderWork = FolderWorkStats{
			Done:        work.Done,
			Limit:       work.Limit,
			Exhausted:   work.Exhausted,
			ExhaustedAt: string(work.ExhaustedAt),
		}

		rulesRaw, err := json.Marshal(rules)
		if err != nil {
			return err
		}
		res.RulesJSON = rulesRaw
		res.RulesBytes = len(rulesRaw)

		scan := scanExamples(files)
		t2 := time.Now()
		sum, err := rules.Recount(ctx, scan, int64(len(files)))
		if err != nil {
			return err
		}
		res.RecountTime = time.Since(t2)
		res.Summary = sum
		for _, row := range sum.Top {
			if row.Rule != nil && row.Rule.Folder != nil {
				res.FolderRows++
			} else {
				res.LeafRows++
			}
		}

		storedRaw, err := EncodeStored(sum)
		if err != nil {
			return err
		}
		res.StoredBytes = len(storedRaw)

		var tb strings.Builder
		if err := WriteTable(&tb, sum, "bench:", "bench", TableOptions{View: ViewLayouts}); err != nil {
			return fmt.Errorf("render table: %w", err)
		}
		res.TableRendered = tb.String()

		if opts.Verify {
			parDur, vErr := verifyExperiment(ctx, rules, rulesRaw, storedRaw, sum, res.TableRendered, files, opts.Prefix, opts.Lanes)
			res.ParallelTime = parDur
			if vErr != nil {
				res.VerifyStatus = VerifyFailed
				res.VerifyError = vErr.Error()
			} else {
				res.VerifyStatus = VerifyPassed
			}
		}
		return nil
	})
	return res, err
}

func verifyExperiment(ctx context.Context, rules *Rules, rulesRaw, storedRaw []byte, sum Summary, tableRendered string, files []Example, prefix string, lanes int) (time.Duration, error) {
	if lanes <= 0 {
		return 0, errors.New("verify requires lanes >= 1")
	}

	var reloaded Rules
	if err := json.Unmarshal(rulesRaw, &reloaded); err != nil {
		return 0, fmt.Errorf("unmarshal rules: %w", err)
	}
	if !rules.Equal(&reloaded) {
		return 0, errors.New("reloaded rules do not equal learned rules")
	}
	reSum, err := reloaded.Recount(ctx, scanExamples(files), int64(len(files)))
	if err != nil {
		return 0, fmt.Errorf("reloaded recount: %w", err)
	}
	if err := checkSummaryParity("reloaded", sum, reSum); err != nil {
		return 0, err
	}

	decoded, err := DecodeStored(storedRaw)
	if err != nil {
		return 0, fmt.Errorf("decode stored: %w", err)
	}
	reStored, err := EncodeStored(decoded)
	if err != nil {
		return 0, fmt.Errorf("re-encode stored: %w", err)
	}
	if string(reStored) != string(storedRaw) {
		return 0, fmt.Errorf("stored round-trip mismatch: %s", firstDiff(string(storedRaw), string(reStored)))
	}
	var decodedTable strings.Builder
	if err := WriteTable(&decodedTable, decoded, "bench:", "bench", TableOptions{View: ViewLayouts}); err != nil {
		return 0, fmt.Errorf("render decoded table: %w", err)
	}
	if decodedTable.String() != tableRendered {
		return 0, fmt.Errorf("decoded WriteTable mismatch: %s", firstDiff(tableRendered, decodedTable.String()))
	}

	t0 := time.Now()
	parSum, err := runConcurrentCount(ctx, &reloaded, files, prefix, lanes)
	parDur := time.Since(t0)
	if err != nil {
		return parDur, fmt.Errorf("parallel count: %w", err)
	}
	if err := checkSummaryParity("parallel", sum, parSum); err != nil {
		return parDur, err
	}
	return parDur, nil
}

// ReplayRules loads either a BenchRulesEnvelope or raw Rules JSON and recounts
// files in a fresh process. When enforceConfig is true, raw Rules JSON without
// a BenchRulesEnvelope is rejected, and any mismatch between the envelope's
// recorded prior ablations and expected returns an error.
func ReplayRules(ctx context.Context, raw []byte, expected ExperimentConfig, enforceConfig bool, files []Example, lanes int) (Summary, error) {
	if lanes < 0 {
		return Summary{}, fmt.Errorf("lanes %d must be non-negative", lanes)
	}
	cfg := expected
	rulesBytes := raw

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Summary{}, fmt.Errorf("decode rules input: %w", err)
	}
	if probe == nil {
		return Summary{}, errors.New("decode rules input: expected JSON object, got null")
	}
	_, hasRulesKey := probe["rules"]
	_, hasConfigKey := probe["config"]
	isEnvelope := hasRulesKey || hasConfigKey

	if isEnvelope {
		var env BenchRulesEnvelope
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			return Summary{}, fmt.Errorf("decode BenchRulesEnvelope: %w", err)
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			return Summary{}, errors.New("decode BenchRulesEnvelope: unexpected trailing data")
		}
		if len(env.Rules) == 0 || bytes.Equal(bytes.TrimSpace(env.Rules), []byte("null")) {
			return Summary{}, errors.New("BenchRulesEnvelope has empty or null rules")
		}
		if enforceConfig && (env.Config.NoGenomics != expected.NoGenomics || env.Config.NoFormatVocab != expected.NoFormatVocab) {
			return Summary{}, fmt.Errorf("replay prior config mismatch: rules recorded no_genomics=%v no_format_vocab=%v, caller passed no_genomics=%v no_format_vocab=%v",
				env.Config.NoGenomics, env.Config.NoFormatVocab, expected.NoGenomics, expected.NoFormatVocab)
		}
		cfg = env.Config
		rulesBytes = env.Rules
	} else if enforceConfig {
		return Summary{}, errors.New("strict replay requires a BenchRulesEnvelope (got raw Rules JSON)")
	}
	if bytes.Equal(bytes.TrimSpace(rulesBytes), []byte("null")) {
		return Summary{}, errors.New("rules JSON is null")
	}

	var out Summary
	err := cfg.withPriors(func() error {
		var rules Rules
		if err := json.Unmarshal(rulesBytes, &rules); err != nil {
			return err
		}
		sum, err := rules.Recount(ctx, scanExamples(files), int64(len(files)))
		if err != nil {
			return err
		}
		if lanes > 0 {
			parSum, err := runConcurrentCount(ctx, &rules, files, rules.prefix, lanes)
			if err != nil {
				return err
			}
			if err := checkSummaryParity("parallel-replay", sum, parSum); err != nil {
				return err
			}
		}
		out = sum
		return nil
	})
	return out, err
}

// RunConcurrentCount runs Rules.Count across lanes goroutines with random batch
// splits and periodic Fold calls, matching production concurrent counting.
func RunConcurrentCount(ctx context.Context, rules *Rules, files []Example, prefix string, lanes int) (Summary, error) {
	if lanes <= 0 {
		return Summary{}, fmt.Errorf("lanes %d must be positive", lanes)
	}
	return runConcurrentCount(ctx, rules, files, prefix, lanes)
}

func runConcurrentCount(ctx context.Context, rules *Rules, files []Example, prefix string, lanes int) (Summary, error) {
	c := rules.Count(int64(len(files)))
	rng := rand.New(rand.NewPCG(19, 2026))
	batches := make([][][]Example, lanes)
	for start := 0; start < len(files); {
		end := min(len(files), start+1+rng.IntN(64))
		i := rng.IntN(lanes)
		batches[i] = append(batches[i], files[start:end])
		start = end
	}

	var wg sync.WaitGroup
	errs := make([]error, lanes)
	for i, mine := range batches {
		foldBetween := i%2 == 1
		wg.Go(func() {
			lane := c.Lane()
			for _, batch := range mine {
				for _, f := range batch {
					if err := lane.Add(f.Key, f.Size); err != nil {
						errs[i] = err
						return
					}
				}
				if foldBetween {
					if err := c.Fold(lane); err != nil {
						errs[i] = err
						return
					}
					lane = c.Lane()
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return Summary{}, err
		}
	}

	tally := usage.NewTally()
	for _, f := range files {
		if rel, ok := strings.CutPrefix(f.Key, prefix); ok {
			if err := tally.AddObject([]byte(rel), f.Size); err != nil {
				return Summary{}, err
			}
		}
	}
	figs := tally.Result()
	return c.Summary(ctx, ScopeFigures{
		Total:    measured(figs.Total, false),
		Direct:   measured(usage.BucketDirect(figs.Direct, figs.Children), false),
		Children: figs.Children,
	})
}

func scanExamples(files []Example) Scan {
	return func(emit func(string, int64) error) error {
		for _, f := range files {
			if err := emit(f.Key, f.Size); err != nil {
				return err
			}
		}
		return nil
	}
}

func checkSummaryParity(label string, want, got Summary) error {
	wj, err := json.Marshal(want)
	if err != nil {
		return err
	}
	gj, err := json.Marshal(got)
	if err != nil {
		return err
	}
	if string(wj) != string(gj) {
		return fmt.Errorf("%s summary JSON differs: %s", label, firstDiff(string(wj), string(gj)))
	}
	ws, err := EncodeStored(want)
	if err != nil {
		return err
	}
	gs, err := EncodeStored(got)
	if err != nil {
		return err
	}
	if string(ws) != string(gs) {
		return fmt.Errorf("%s stored summary differs: %s", label, firstDiff(string(ws), string(gs)))
	}
	return nil
}

func firstDiff(a, b string) string {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	lo := max(0, i-24)
	hiA := min(len(a), i+40)
	hiB := min(len(b), i+40)
	return fmt.Sprintf("at byte %d: want %q, got %q", i, a[lo:hiA], b[lo:hiB])
}
