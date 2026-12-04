// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"strings"
)

func topEx(a []Example, x Example, n int, cmp func(Example, Example) int) []Example {
	if len(a) == n && cmp(x, a[n-1]) > 0 {
		return a
	}
	for i, old := range a {
		if old.Key != x.Key || old.omitted != x.omitted {
			continue
		}
		if old.Size > x.Size || old.Size == x.Size && old.Length >= x.Length {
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
		a = append(a, Example{})
	}
	copy(a[i+1:], a[i:])
	x.Key = strings.Clone(x.Key)
	a[i] = x
	return a
}

func bySize(a, b Example) int {
	if a.Size > b.Size {
		return -1
	}
	if a.Size < b.Size {
		return 1
	}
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
