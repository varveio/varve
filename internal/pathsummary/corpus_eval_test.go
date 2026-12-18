// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestCorpusEvaluate runs the engine over a corpus of cached folders and
// writes one JSON line per folder: its answer and the figures that the
// corpus metrics read. It is a measuring tool, not a check: it is skipped
// unless VARVE_LAYOUT_CORPUS names a manifest, a JSON object whose folders
// each carry an id, with a gzip TSV of sizes and keys, relative to the
// folder, at VARVE_LAYOUT_CACHE/<id>.tsv.gz. It writes to
// VARVE_LAYOUT_OUT. VARVE_LAYOUT_LIMIT sets the sample of each folder
// (4,096, a stored path's most); 0 runs Compute instead. VARVE_LAYOUT_ONLY
// keeps the folders whose ids it lists, comma separated, and
// VARVE_LAYOUT_WORKERS sets how many folders run at once. The corpus and
// the results stay outside the repository.
func TestCorpusEvaluate(t *testing.T) {
	manifest := os.Getenv("VARVE_LAYOUT_CORPUS")
	if manifest == "" {
		t.Skip("set VARVE_LAYOUT_CORPUS to evaluate a corpus")
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Folders []struct {
			ID string `json:"id"`
		} `json:"folders"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	number := func(name string, least, unset int) int {
		s := os.Getenv(name)
		if s == "" {
			return unset
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < least {
			t.Fatalf("%s=%q is not a number of at least %d", name, s, least)
		}
		return n
	}
	limit := number("VARVE_LAYOUT_LIMIT", 0, 4096)
	workers := number("VARVE_LAYOUT_WORKERS", 1, runtime.GOMAXPROCS(0))
	only := map[string]bool{}
	for id := range strings.SplitSeq(os.Getenv("VARVE_LAYOUT_ONLY"), ",") {
		if id != "" {
			only[id] = true
		}
	}
	cache, outName := os.Getenv("VARVE_LAYOUT_CACHE"), os.Getenv("VARVE_LAYOUT_OUT")
	if cache == "" || outName == "" {
		t.Fatal("set VARVE_LAYOUT_CACHE and VARVE_LAYOUT_OUT with VARVE_LAYOUT_CORPUS")
	}
	out, err := os.Create(outName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			t.Error(err)
		}
	}()

	var mu sync.Mutex
	evaluated := 0
	work := make(chan string)
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for id := range work {
				rows, err := readCorpusFolder(filepath.Join(cache, id+".tsv.gz"))
				if errors.Is(err, fs.ErrNotExist) {
					// A folder whose listing was not cached is left out.
					t.Log(id, err)
					continue
				}
				if err != nil {
					t.Error(id, err)
					continue
				}
				line, err := evaluateFolder(id, rows, limit)
				if err != nil {
					t.Error(id, err)
					continue
				}
				mu.Lock()
				_, err = out.Write(append(line, '\n'))
				evaluated++
				mu.Unlock()
				if err != nil {
					t.Error(id, err)
				}
			}
		})
	}
	listed := map[string]bool{}
	for _, f := range m.Folders {
		listed[f.ID] = true
	}
	for id := range only {
		if !listed[id] {
			t.Errorf("VARVE_LAYOUT_ONLY names %q, which the manifest does not list", id)
		}
	}
	for _, f := range m.Folders {
		if len(only) == 0 || only[f.ID] {
			work <- f.ID
		}
	}
	close(work)
	group.Wait()
	if evaluated == 0 {
		t.Error("no folder was evaluated")
	}
}

// readCorpusFolder reads a folder's cached listing: a gzip TSV of a size
// and a key a line, keys of up to a mebibyte.
func readCorpusFolder(name string) ([]Example, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	lines := bufio.NewScanner(z)
	lines.Buffer(make([]byte, 1<<20), 1<<20)
	var rows []Example
	for lines.Scan() {
		raw, key, ok := strings.Cut(lines.Text(), "\t")
		if !ok {
			return nil, fmt.Errorf("%s: a line with no tab", name)
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		rows = append(rows, Example{Key: key, Size: n})
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	return rows, z.Close()
}

type corpusField struct {
	Type     string `json:"type"`
	Name     string `json:"name,omitempty"`
	Distinct int    `json:"distinct"`
	More     int    `json:"more,omitempty"`
	Width    int    `json:"width,omitempty"`
	Same     int    `json:"same,omitempty"`
}

type corpusRow struct {
	Template string        `json:"template"`
	Display  string        `json:"display"`
	Count    int64         `json:"count"`
	Size     int64         `json:"size"`
	Group    int           `json:"group"`
	Folder   bool          `json:"folder,omitempty"`
	Fields   []corpusField `json:"fields"`
	Examples []string      `json:"examples"`
	// Spread is log10 of the 90th over the 10th percentile of the sizes of
	// the sampled files the row's rule matches, and Exts the distinct
	// final extensions among them.
	Spread float64 `json:"spread"`
	Exts   int     `json:"exts"`
}

type corpusAnswer struct {
	ID          string      `json:"id"`
	Files       int64       `json:"files"`
	Bytes       int64       `json:"bytes"`
	Abstain     bool        `json:"abstain"`
	CovFiles    float64     `json:"cov_files"`
	CovBytes    float64     `json:"cov_bytes"`
	OutFiles    int64       `json:"out_files"`
	OutBytes    int64       `json:"out_bytes"`
	Distinct    int         `json:"distinct"`
	Reasons     []string    `json:"reasons"`
	Descriptors []string    `json:"descriptors"`
	Rows        []corpusRow `json:"rows"`
	Omitted     int         `json:"omitted"`
	LearnNs     int64       `json:"learn_ns"`
	CountNs     int64       `json:"count_ns"`
	Outside     []string    `json:"outside"`
}

func evaluateFolder(id string, rows []Example, limit int) ([]byte, error) {
	ctx := context.Background()
	var s Summary
	var err error
	a := corpusAnswer{ID: id}
	start := time.Now()
	if limit == 0 {
		s, err = Compute(ctx, fromRows(rows))
		a.CountNs = time.Since(start).Nanoseconds()
	} else {
		sampler := NewSampler(limit)
		for _, x := range rows {
			if err := sampler.Add(x.Key, x.Size); err != nil {
				return nil, err
			}
		}
		var r *Rules
		r, err = Learn(ctx, sampler, "")
		if err != nil {
			return nil, err
		}
		a.LearnNs = time.Since(start).Nanoseconds()
		start = time.Now()
		s, err = r.Recount(ctx, fromRows(rows), int64(len(rows)))
		a.CountNs = time.Since(start).Nanoseconds()
	}
	if err != nil {
		return nil, err
	}
	a.Files, a.Bytes, a.Abstain = s.Total.Count, s.Total.Size, s.Abstain
	a.CovFiles, a.CovBytes = s.Covered.Count, s.Covered.Size
	a.OutFiles, a.OutBytes = s.Loose.Measure.Count, s.Loose.Measure.Size
	a.Distinct, a.Reasons, a.Omitted = s.Distinct, s.Inference.Reasons, len(s.Omitted)
	for _, d := range s.DescriptorFiles {
		a.Descriptors = append(a.Descriptors, d.Name)
	}
	for _, x := range s.Loose.Sample {
		a.Outside = append(a.Outside, x.Key)
	}
	// At most 2,000 files, evenly spaced, for the spread of each row.
	step := max(1, (len(rows)+1999)/2000)
	for _, row := range s.Top {
		cr := corpusRow{Template: row.Template, Display: row.Display(), Count: row.Measure.Count, Size: row.Measure.Size, Group: row.Group, Examples: row.Examples}
		cr.Folder = row.Rule != nil && row.Rule.Folder != nil
		for _, f := range row.Fields {
			cf := corpusField{Type: f.Type, Same: f.SameAsField}
			if f.Name != nil {
				cf.Name = *f.Name
			}
			if st := f.Statistics; st != nil {
				cf.Distinct, cf.More, cf.Width = st.Distinct, st.MoreThan, st.Width
			}
			cr.Fields = append(cr.Fields, cf)
		}
		if row.Rule != nil && row.Measure.Count >= 10 {
			var sizes []float64
			exts := map[string]bool{}
			for i := 0; i < len(rows); i += step {
				if row.Rule.Matches(rows[i].Key, rows[i].Size) {
					sizes = append(sizes, float64(rows[i].Size))
					exts[path.Ext(rows[i].Key)] = true
				}
			}
			if len(sizes) >= 10 {
				slices.Sort(sizes)
				lo, hi := sizes[len(sizes)/10], sizes[len(sizes)*9/10]
				cr.Spread = math.Log10(max(hi, 1) / max(lo, 1))
			}
			cr.Exts = len(exts)
		}
		a.Rows = append(a.Rows, cr)
	}
	return json.Marshal(a)
}
