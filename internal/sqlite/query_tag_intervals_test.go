// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// TestIntervalsAgreeWithNearestAncestor checks, over generated trees of
// both storage kinds, that a key's intervals cover the path order in
// order and give every path the value of its nearest tagged ancestor:
// that the places they break at are all the places it changes.
func TestIntervalsAgreeWithNearestAncestor(t *testing.T) {
	parts := []string{"a", "b", "a-b", "a.b", "a0", "ab", ""}
	for seed := range 400 {
		random := rand.New(rand.NewPCG(uint64(seed), 7))
		for _, resourceType := range []extid.Type{extid.Filesystem, extid.Bucket} {
			paths := map[string]bool{"": true}
			for range 1 + random.IntN(40) {
				components := make([]string, 1+random.IntN(4))
				for index := range components {
					components[index] = parts[random.IntN(len(parts)-1)]
					if resourceType == extid.Bucket {
						components[index] = parts[random.IntN(len(parts))]
					}
				}
				path := strings.Join(components, "/")
				if resourceType == extid.Bucket && random.IntN(3) == 0 {
					path += "/"
				}
				paths[path] = true
			}
			direct := directTagIndex{}
			for path := range paths {
				if random.IntN(3) == 0 {
					direct.add(path, "k", []string{"x", "y", "z"}[random.IntN(3)])
				}
			}
			tags := &storageTags{resourceType: resourceType, keys: []string{"k"}, direct: direct}
			tagged, _ := tags.tagged("k", len(direct), everyValue)
			intervals := tags.intervals("k", tagged)

			describe := fmt.Sprintf("seed %d, %s, tags %v", seed, resourceType, direct)
			if intervals[0].Low != "" || intervals[len(intervals)-1].High != "" {
				t.Fatalf("%s: intervals %+v do not cover the order", describe, intervals)
			}
			for index := 1; index < len(intervals); index++ {
				if intervals[index-1].High != intervals[index].Low || intervals[index].Low <= intervals[index-1].Low {
					t.Fatalf("%s: intervals %+v are not consecutive", describe, intervals)
				}
			}
			probes := slices.Sorted(func(yield func(string) bool) {
				for path := range paths {
					for _, probe := range []string{path, path + "/", path + "/x", path + "-", path + "0", path + "/a/b/"} {
						if !yield(probe) {
							return
						}
					}
				}
			})
			for _, probe := range probes {
				wantValue, wantFound := effectiveTagValue(resourceType, probe, direct, "k")
				interval := intervals[sort.Search(len(intervals), func(index int) bool { return intervals[index].Low > probe })-1]
				if interval.Value != wantValue || interval.Set != wantFound {
					t.Fatalf("%s: %q has %q %v, want %q %v; intervals %+v", describe, probe, interval.Value, interval.Set, wantValue, wantFound, intervals)
				}
			}
		}
	}
}

func TestIntersectSpans(t *testing.T) {
	span := func(low, high string) tagInterval { return tagInterval{Low: low, High: high} }
	cases := []struct {
		left, right, want []tagInterval
	}{
		{[]tagInterval{span("", "")}, []tagInterval{span("a", "b"), span("c", "")}, []tagInterval{span("a", "b"), span("c", "")}},
		{[]tagInterval{span("a", "c"), span("d", "f")}, []tagInterval{span("b", "e")}, []tagInterval{span("b", "c"), span("d", "e")}},
		{[]tagInterval{span("a", "b")}, []tagInterval{span("b", "c")}, nil},
		{[]tagInterval{span("a", "c")}, []tagInterval{span("a", "b"), span("b", "c")}, []tagInterval{span("a", "c")}},
		{[]tagInterval{span("", "")}, []tagInterval{span("", "a"), span("b", "")}, []tagInterval{span("", "a"), span("b", "")}},
	}
	for _, test := range cases {
		if got := intersectSpans(test.left, test.right); !slices.Equal(got, test.want) {
			t.Errorf("intersectSpans(%+v, %+v) = %+v, want %+v", test.left, test.right, got, test.want)
		}
	}
}
