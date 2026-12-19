// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !pathsummarybench

package pathsummary

// domainTokenPriors is a compile-time constant in production builds so domain
// token heuristics incur zero runtime toggle or synchronization overhead.
const domainTokenPriors = true
