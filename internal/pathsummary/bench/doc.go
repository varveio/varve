// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build pathsummarybench

// Package main implements an internal benchmark, cliff-sweep, and differential
// replay harness for internal/pathsummary.
//
// Build and run with:
//
//	go run -tags pathsummarybench ./internal/pathsummary/bench sweep
//	go run -tags pathsummarybench ./internal/pathsummary/bench run --input list.tsv --emit-rules rules.json
//	go run -tags pathsummarybench ./internal/pathsummary/bench replay --rules rules.json --input list.tsv
package main
