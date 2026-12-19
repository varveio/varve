// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build pathsummarybench

package pathsummary

// domainTokenPriors is mutable only in -tags pathsummarybench builds for the
// genomics prior ablation harness.
var domainTokenPriors = true
