// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"strings"
)

func topN[T any](a []T, x T, n int, cmp func(T, T) int, asExample func(T) Example, clone func(T) T) []T {
	if len(a) == n && cmp(x, a[n-1]) > 0 {
		return a
	}
	xe := asExample(x)
	for i, old := range a {
		oe := asExample(old)
		if oe.Key != xe.Key || oe.omitted != xe.omitted {
			continue
		}
		if oe.Size > xe.Size || oe.Size == xe.Size && oe.Length >= xe.Length {
			return a
		}
		a = slices.Delete(a, i, i+1)
		break
	}
	i, found := slices.BinarySearchFunc(a, x, cmp)
	if found || i >= n {
		return a
	}
	if len(a) < n {
		var zero T
		a = append(a, zero)
	}
	copy(a[i+1:], a[i:])
	a[i] = clone(x)
	return a
}

func topEx(a []Example, x Example, n int, cmp func(Example, Example) int) []Example {
	return topN(a, x, n, cmp,
		func(e Example) Example { return e },
		func(e Example) Example { e.Key = strings.Clone(e.Key); return e },
	)
}

// largestEntry pairs a largest-file candidate with its bounded path prefix when
// its name is omitted, so equal-size ties follow path order until publication.
// Two omitted keys sharing the first storedKeyBytes+1 (4,097) bytes fall back
// to digest order.
type largestEntry struct {
	example  Example
	orderKey string
}

func largestPath(x largestEntry) string {
	if x.example.Key != "" {
		return x.example.Key
	}
	return x.orderKey
}

// omitOrderKey retains at most storedKeyBytes+1 bytes of an omitted path. The
// extra byte keeps any truncated key strictly longer than any named prefix
// (at most storedKeyBytes bytes), so a named prefix still sorts before it.
func omitOrderKey(k string) string {
	if len(k) > storedKeyBytes+1 {
		return k[:storedKeyBytes+1]
	}
	return k
}

func byLargestSize(a, b largestEntry) int {
	if a.example.Size > b.example.Size {
		return -1
	}
	if a.example.Size < b.example.Size {
		return 1
	}
	if c := strings.Compare(largestPath(a), largestPath(b)); c != 0 {
		return c
	}
	if a.example.Key == "" && b.example.Key == "" {
		return slices.Compare(a.example.omitted[:], b.example.omitted[:])
	}
	return strings.Compare(a.example.Key, b.example.Key)
}

func topLargest(a []largestEntry, x largestEntry, n int) []largestEntry {
	return topN(a, x, n, byLargestSize,
		func(e largestEntry) Example { return e.example },
		func(e largestEntry) largestEntry {
			e.example.Key = strings.Clone(e.example.Key)
			e.orderKey = strings.Clone(e.orderKey)
			return e
		},
	)
}

// observeLargestCandidate updates the 4-entry largest-file slice while
// skipping SHA-256 hashing for candidates that cannot beat the 4th entry by
// size or path order.
func observeLargestCandidate(a []largestEntry, x Example, omit bool) []largestEntry {
	if len(a) == 4 {
		last := a[3]
		if x.Size < last.example.Size {
			return a
		}
		if x.Size == last.example.Size {
			path := x.Key
			if omit {
				path = omitOrderKey(x.Key)
			}
			if path > largestPath(last) {
				return a
			}
		}
	}
	cand := largestEntry{example: x}
	if omit {
		cand.example.Key = ""
		cand.orderKey = omitOrderKey(x.Key)
		cand.example.omitted = digest(x.Key)
	}
	return topLargest(a, cand, 4)
}

func largestExamples(a []largestEntry) []Example {
	out := make([]Example, len(a))
	for i, x := range a {
		out[i] = x.example
	}
	return out
}

func bySize(a, b Example) int {
	if a.Size > b.Size {
		return -1
	}
	if a.Size < b.Size {
		return 1
	}
	// Kept for defensive safety if unnamed entries ever reach bySize directly.
	if a.Key == "" && b.Key == "" {
		return slices.Compare(a.omitted[:], b.omitted[:])
	}
	return strings.Compare(a.Key, b.Key)
}

func isDesc(s string) bool {
	i := strings.LastIndexByte(s, '/')
	name, _, _ := strings.Cut(s[i+1:], ".")
	return descriptor(name)
}

func byDepth(a, b Example) int {
	if isDesc(a.Key) != isDesc(b.Key) {
		if isDesc(a.Key) {
			return -1
		}
		return 1
	}
	if d := strings.Count(a.Key, "/") - strings.Count(b.Key, "/"); d != 0 {
		return d
	}
	return strings.Compare(a.Key, b.Key)
}

type bags struct{ big, shallow []Example }

func (b *bags) add(x Example) {
	b.big = topEx(b.big, x, LooseSampleSize/2, bySize)
	b.shallow = topEx(b.shallow, x, LooseSampleSize/2, byDepth)
}

// Matched paths all have the predicate's depth. A non-descriptor after
// the lexical cutoff cannot displace a descriptor or an earlier peer.
func (b *bags) addMatched(x Example) {
	b.big = topEx(b.big, x, LooseSampleSize/2, bySize)
	if len(b.shallow) == LooseSampleSize/2 && x.Key > b.shallow[len(b.shallow)-1].Key && !isDesc(x.Key) {
		return
	}
	b.shallow = topEx(b.shallow, x, LooseSampleSize/2, byDepth)
}

func (b *bags) merge(c bags) {
	for _, x := range c.big {
		b.add(x)
	}
	for _, x := range c.shallow {
		b.add(x)
	}
}

func (b bags) list() []Example {
	out := append([]Example{}, b.shallow...)
	for _, x := range b.big {
		if !slices.ContainsFunc(out, func(y Example) bool { return y.Key == x.Key }) {
			out = append(out, x)
		}
	}
	return out
}

func example(a []string, s string) []string {
	i, found := slices.BinarySearch(a, s)
	if found || i >= TemplateExamples {
		return a
	}
	if len(a) < TemplateExamples {
		a = append(a, "")
	}
	copy(a[i+1:], a[i:])
	a[i] = strings.Clone(s)
	return a
}
