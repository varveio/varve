// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

// Literal vocabularies used by discovery and presentation.
var vocabulary = struct {
	descriptors, reserved, parquet, compression, sidecars, products []string
}{
	descriptors: []string{"README", "LICENSE", "COPYING", "manifest", "dataset_config", "dataset_description"},
	reserved:    []string{"docs", "metadata"},
	parquet:     []string{".snappy.parquet", ".zstd.parquet", ".gz.parquet", ".lz4.parquet"},
	compression: []string{".gz", ".zst", ".bz2", ".xz", ".snappy"},
	sidecars:    []string{".crai", ".bai", ".bas", ".tbi"},
	products:    []string{"warc", "wat", "wet"},
}
