// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build pathsummarybench

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestBenchAblationsAndReplayEnvelope(t *testing.T) {
	ctx := context.Background()

	var genomics []Example
	prefixes := []string{"HG", "NA"}
	pops := []string{"GBR", "CEU"}
	for i := range 20 {
		base := fmt.Sprintf("alignments/%s%05d.%s.final.cram", prefixes[i%2], i+1, pops[i%2])
		genomics = append(genomics, Example{Key: base, Size: 50000}, Example{Key: base + ".crai", Size: 500})
	}
	slices.SortFunc(genomics, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })

	defRes, err := RunExperiment(ctx, genomics, RunOptions{Lanes: 4, Verify: true})
	if err != nil || defRes.VerifyStatus != VerifyPassed {
		t.Fatalf("default run: err=%v status=%s %s", err, defRes.VerifyStatus, defRes.VerifyError)
	}
	if len(defRes.Summary.Top) != 2 || defRes.Summary.Top[0].Group != defRes.Summary.Top[1].Group {
		t.Fatalf("expected 2 grouped genomics rows, got %v", templates(defRes.Summary.Top))
	}

	// Verify:true with Lanes:0 must not silently report VerifyPassed.
	badLanes, err := RunExperiment(ctx, genomics, RunOptions{Lanes: 0, Verify: true})
	if err != nil {
		t.Fatalf("unexpected run error: %v", err)
	}
	if badLanes.VerifyStatus != VerifyFailed {
		t.Fatalf("expected VerifyFailed when Lanes=0, got %s", badLanes.VerifyStatus)
	}

	// NoGenomics isolates genomics accession/population/sidecar priors without touching format vocab.
	noGenCfg := ExperimentConfig{NoGenomics: true}
	noGenRes, err := RunExperiment(ctx, genomics, RunOptions{Config: noGenCfg, Lanes: 4, Verify: true})
	if err != nil || noGenRes.VerifyStatus != VerifyPassed {
		t.Fatalf("no-genomics run: err=%v status=%s %s", err, noGenRes.VerifyStatus, noGenRes.VerifyError)
	}
	if len(noGenRes.Summary.Top) <= len(defRes.Summary.Top) {
		t.Fatalf("expected NoGenomics to split genomics rows, default=%d noGenomics=%d",
			len(defRes.Summary.Top), len(noGenRes.Summary.Top))
	}

	// NoFormatVocab isolates descriptor/codec/format vocabularies independently of NoGenomics.
	var withDesc []Example
	withDesc = append(withDesc,
		Example{Key: "LICENSE", Size: 1200},
		Example{Key: "README.md", Size: 2400},
	)
	for i := range 20 {
		withDesc = append(withDesc, Example{Key: fmt.Sprintf("data/part-%05d.snappy.parquet", i), Size: 4096})
	}
	slices.SortFunc(withDesc, func(a, b Example) int { return strings.Compare(a.Key, b.Key) })

	descDef, err := RunExperiment(ctx, withDesc, RunOptions{Lanes: 4, Verify: true})
	if err != nil || descDef.VerifyStatus != VerifyPassed {
		t.Fatalf("descriptor default run: err=%v status=%s %s", err, descDef.VerifyStatus, descDef.VerifyError)
	}
	descNoGen, err := RunExperiment(ctx, withDesc, RunOptions{Config: ExperimentConfig{NoGenomics: true}, Lanes: 4, Verify: true})
	if err != nil || descNoGen.VerifyStatus != VerifyPassed {
		t.Fatalf("descriptor no-genomics run: err=%v status=%s %s", err, descNoGen.VerifyStatus, descNoGen.VerifyError)
	}
	descNoFmt, err := RunExperiment(ctx, withDesc, RunOptions{Config: ExperimentConfig{NoFormatVocab: true}, Lanes: 4, Verify: true})
	if err != nil || descNoFmt.VerifyStatus != VerifyPassed {
		t.Fatalf("descriptor no-format-vocab run: err=%v status=%s %s", err, descNoFmt.VerifyStatus, descNoFmt.VerifyError)
	}
	if len(descDef.Summary.DescriptorFiles) != 2 || len(descNoGen.Summary.DescriptorFiles) != 2 || len(descNoFmt.Summary.DescriptorFiles) != 0 {
		t.Fatalf("expected DescriptorFiles default=2 noGenomics=2 noFormatVocab=0, got %d / %d / %d",
			len(descDef.Summary.DescriptorFiles), len(descNoGen.Summary.DescriptorFiles), len(descNoFmt.Summary.DescriptorFiles))
	}

	// Replay with envelope restores exact summary and refuses mismatched strict config,
	// raw Rules JSON under strict-config, and unknown fields in the envelope.
	envRaw, err := json.Marshal(BenchRulesEnvelope{Config: noGenCfg, Rules: noGenRes.RulesJSON})
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := ReplayRules(ctx, envRaw, noGenCfg, true, genomics, 4)
	if err != nil {
		t.Fatalf("ReplayRules(matching): %v", err)
	}
	if err := checkSummaryParity("replay-no-genomics", noGenRes.Summary, replayed); err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayRules(ctx, envRaw, ExperimentConfig{}, true, genomics, 4); err == nil {
		t.Fatal("expected strict ReplayRules to reject mismatched ablation config")
	}
	if _, err := ReplayRules(ctx, noGenRes.RulesJSON, ExperimentConfig{}, true, genomics, 4); err == nil {
		t.Fatal("expected strict ReplayRules to reject raw Rules JSON without envelope")
	}
	unknownFieldEnv := []byte(`{"config":{"no_genomics":true,"bogus_flag":true},"rules":` + string(noGenRes.RulesJSON) + `}`)
	if _, err := ReplayRules(ctx, unknownFieldEnv, noGenCfg, true, genomics, 4); err == nil {
		t.Fatal("expected ReplayRules to reject unknown fields in BenchRulesEnvelope")
	}
	if _, err := ReplayRules(ctx, []byte(`null`), ExperimentConfig{}, false, genomics, 4); err == nil {
		t.Fatal("expected ReplayRules to reject top-level null")
	}
	if _, err := ReplayRules(ctx, []byte(`{"config":{},"rules":null}`), ExperimentConfig{}, false, genomics, 4); err == nil {
		t.Fatal("expected ReplayRules to reject envelope with null rules")
	}
	if _, err := ReplayRules(ctx, append(slices.Clone(envRaw), []byte(" {}")...), noGenCfg, true, genomics, 4); err == nil {
		t.Fatal("expected ReplayRules to reject trailing data after envelope")
	}
	if _, err := RunExperiment(ctx, genomics, RunOptions{Prefix: "alignments", Lanes: 4, Verify: true}); err == nil {
		t.Fatal("expected RunExperiment to reject non-folder prefix without trailing slash")
	}
	var parsed Rules
	if err := json.Unmarshal(defRes.RulesJSON, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, err := RunConcurrentCount(ctx, &parsed, genomics, "", 0); err == nil {
		t.Fatal("expected RunConcurrentCount to reject lanes <= 0")
	}

	// Concurrent default and ablation runs must not race under -race.
	errCh := make(chan error, 2)
	go func() {
		_, err := RunExperiment(ctx, genomics, RunOptions{Lanes: 2, Verify: true})
		errCh <- err
	}()
	go func() {
		_, err := RunExperiment(ctx, genomics, RunOptions{Config: noGenCfg, Lanes: 2, Verify: true})
		errCh <- err
	}()
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent RunExperiment failed: %v", err)
		}
	}
}
