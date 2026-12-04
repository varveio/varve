// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"fmt"
	"math/bits"
	"slices"
)

const microsecondsPerDay = 24 * 60 * 60 * 1_000_000

var sizeLabels = [...]string{"0 B", "<16 KiB", "16 KiB-1 MiB", "1-64 MiB", ">=64 MiB"}

// SizeBandLabels are the labels of the size bands in the order of
// Result.Sizes: Filter.Size names a band by one of them.
func SizeBandLabels() []string {
	return slices.Clone(sizeLabels[:])
}

// sizeBand returns the index in sizeLabels of a size in bytes.
//
// DuckDB sizes:
//
//	SELECT
//	  CASE
//	    WHEN size = 0 THEN '0 B'
//	    WHEN size < 16384 THEN '<16 KiB'
//	    WHEN size < 1048576 THEN '16 KiB-1 MiB'
//	    WHEN size < 67108864 THEN '1-64 MiB'
//	    ELSE '>=64 MiB'
//	  END AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM objects
//	GROUP BY label;
func sizeBand(size int64) int {
	switch {
	case size == 0:
		return 0
	case size < 16<<10:
		return 1
	case size < 1<<20:
		return 2
	case size < 64<<20:
		return 3
	}

	return 4
}

const (
	ageUnknown = 5
	ageFuture  = 6
)

var ageLabels = [...]string{"0-7 days", "7-30 days", "30-90 days", "90-180 days", ">=180 days", "unknown", "future"}

// ageDays returns whole days from a modification to reference, both in Unix
// microseconds. Age is time since modification, never time since last read. The
// scan calls this for every object, so it stays in integers.
func ageDays(modified, reference int64) int {
	return int((reference - modified) / microsecondsPerDay)
}

// ageBand returns the index in ageLabels of an age in whole days.
//
// DuckDB ages:
//
//	SELECT
//	  CASE
//	    WHEN last_modified IS NULL THEN 'unknown'
//	    WHEN age_days < 0 THEN 'future'
//	    WHEN age_days < 7 THEN '0-7 days'
//	    WHEN age_days < 30 THEN '7-30 days'
//	    WHEN age_days < 90 THEN '30-90 days'
//	    WHEN age_days < 180 THEN '90-180 days'
//	    ELSE '>=180 days'
//	  END AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM objects
//	GROUP BY label;
func ageBand(days int) int {
	switch {
	case days < 7:
		return 0
	case days < 30:
		return 1
	case days < 90:
		return 2
	case days < 180:
		return 3
	}

	return 4
}

// ErrUnknownSizeBand reports a filter that names an unknown size band.
var ErrUnknownSizeBand = fmt.Errorf("%w: unknown size band", ErrInvalidRequest)

// Validate reports a Filter that names no band of a Result.
func (filter Filter) Validate() error {
	if filter.Size != nil && !slices.Contains(sizeLabels[:], *filter.Size) {
		return ErrUnknownSizeBand
	}
	if filter.ModifiedFrom != nil && filter.ModifiedBefore != nil && !filter.ModifiedFrom.Before(*filter.ModifiedBefore) {
		return fmt.Errorf("%w: empty modification range", ErrInvalidRequest)
	}

	return nil
}

// IsEmpty reports whether the filter keeps every object.
func (filter Filter) IsEmpty() bool {
	return len(filter.Tags) == 0 && filter.Size == nil && filter.ModifiedFrom == nil && filter.ModifiedBefore == nil && filter.Type == nil
}

// histogramBuckets holds every int64 size at subBuckets steps per power of two.
const (
	subBucketBits = 5
	subBuckets    = 1 << subBucketBits
	histogramSize = subBuckets * 60
)

// histogram counts sizes in logarithmic buckets, so a median needs no list of
// every size. A size under subBuckets is exact. A bucket spans about 3% of its
// sizes, which bounds both estimates: MedianSize is its midpoint, within about 1.6%,
// and TopPercentBytes takes a partly used bucket at its average, within about 3%.
//
// DuckDB gives exact answers with no histogram; TestDuckDBParity checks these
// within that error.
type histogram struct {
	objects [histogramSize]int64
	bytes   [histogramSize]int64
}

func histogramBucket(size int64) int {
	if size < subBuckets {
		return int(size)
	}

	exponent := bits.Len64(uint64(size)) - 1
	shift := exponent - subBucketBits
	offset := int(size>>shift) & (subBuckets - 1)

	return subBuckets + shift*subBuckets + offset
}

// bucketMidpoint returns the middle of a bucket's range of sizes.
func bucketMidpoint(bucket int) int64 {
	if bucket < subBuckets {
		return int64(bucket)
	}

	shift := (bucket - subBuckets) / subBuckets
	offset := int64(bucket % subBuckets)
	low := (subBuckets + offset) << shift

	return low + (int64(1)<<shift)/2
}

func (counts *histogram) add(size int64) {
	bucket := histogramBucket(size)
	counts.objects[bucket]++
	counts.bytes[bucket] += size
}

func (counts *histogram) merge(other *histogram) {
	for index := range counts.objects {
		counts.objects[index] += other.objects[index]
		counts.bytes[index] += other.bytes[index]
	}
}

// median returns the approximate lower median of total objects.
//
// DuckDB median:
//
//	SELECT quantile_disc(size, 0.5) AS median_size FROM objects;
func (counts *histogram) median(total int64) int64 {
	if total == 0 {
		return 0
	}

	var seen int64
	for bucket, objects := range counts.objects {
		seen += objects
		if seen*2 >= total {
			return bucketMidpoint(bucket)
		}
	}

	return 0
}

// topPercentBytes returns the approximate bytes held by the largest 1% of total
// objects, at least one object. A partly taken bucket contributes its average.
//
// DuckDB top_percent:
//
//	SELECT sum(size) AS top_percent_bytes
//	FROM (
//	  SELECT size, row_number() OVER (ORDER BY size DESC) AS position
//	  FROM objects
//	)
//	WHERE position <= greatest(1, (SELECT count(*) FROM objects) // 100);
func (counts *histogram) topPercentBytes(total int64) int64 {
	remaining := max(total/100, 1)

	var result int64
	for bucket := len(counts.objects) - 1; bucket >= 0 && remaining > 0 && total > 0; bucket-- {
		objects := counts.objects[bucket]
		if objects == 0 {
			continue
		}

		taken := min(objects, remaining)
		result += counts.bytes[bucket] / objects * taken
		if taken == objects {
			result += counts.bytes[bucket] % objects
		}
		remaining -= taken
	}

	return result
}
