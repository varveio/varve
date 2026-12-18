// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"fmt"
	"slices"
)

// Ranges divides the rows into at most n ranges of about as many rows, in
// key order, each scanned as ScanBatches scans a shard: in batches of at
// most 1,024 lent rows.
func (rows memoryRun) Ranges(_ context.Context, n int) ([]OrderedRange, error) {
	size := max(1, (len(rows)+n-1)/n)
	var cuts []int
	for at := size; at < len(rows); at += size {
		cuts = append(cuts, at)
	}
	return cutRun{rows: rows, cuts: cuts}.Ranges(context.Background(), 0)
}

// cutRun is rows read in ranges that end before each of cuts, indexes of
// rows in ascending order, whatever the number of ranges asked for.
type cutRun struct {
	rows []testRow
	cuts []int
}

func (run cutRun) Ranges(context.Context, int) ([]OrderedRange, error) {
	var ranges []OrderedRange
	start := 0
	for _, cut := range append(slices.Clone(run.cuts), len(run.rows)) {
		if cut > len(run.rows) {
			return nil, fmt.Errorf("a cut at %d of %d rows", cut, len(run.rows))
		}
		if cut > start {
			ranges = append(ranges, memoryRange(run.rows[start:cut]))
			start = cut
		}
	}
	return ranges, nil
}

// memoryRange is one range of rows, scanned in key order.
type memoryRange []testRow

func (rows memoryRange) Scan(ctx context.Context, fn func(Batch) error) error {
	return scanShard(ctx, rows, fn)
}
