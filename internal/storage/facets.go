// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/pathcond"
)

const (
	// MaxFacetKeys is the most unique attribute keys one path query may facet by.
	MaxFacetKeys = 32
	// DefaultFacetLimit is the default maximum buckets returned per facet key.
	DefaultFacetLimit = 50
	// MaxFacetLimit is the maximum allowed buckets returned per facet key.
	MaxFacetLimit = 500
)

// PathFacetBucket is one typed attribute value and how many distinct matching
// paths carry it. Scalar strings and string-array members share string buckets;
// numbers and booleans stay in distinct buckets from same-spelled strings.
type PathFacetBucket struct {
	Value     AttributeValue
	PathCount int64
}

// PathAttributeFacet holds the typed value buckets for one requested facet key.
type PathAttributeFacet struct {
	Key       string
	Buckets   []PathFacetBucket
	Truncated bool
}

// ValidateFacetRequest validates facet query parameters from an API or CLI
// request (where absent vs empty facets and absent vs zero facet_limit are
// distinct). It returns the resolved bucket limit (0 when includeFacets is
// false).
func ValidateFacetRequest(includeFacets bool, facets *[]string, facetLimit *int) (int, error) {
	if !includeFacets {
		if facets != nil {
			return 0, apierr.New(apierr.CodeInvalidRequest, `"facets" requires "facets" in include`, map[string]any{"field": "facets"})
		}
		if facetLimit != nil {
			return 0, apierr.New(apierr.CodeInvalidRequest, `"facet_limit" requires "facets" in include`, map[string]any{"field": "facet_limit"})
		}
		return 0, nil
	}

	if facets == nil || len(*facets) == 0 {
		return 0, apierr.New(apierr.CodeInvalidRequest, `"facets" is required when include contains "facets"`, map[string]any{"field": "facets"})
	}
	if err := validateFacetKeys(*facets); err != nil {
		return 0, err
	}

	limit := DefaultFacetLimit
	if facetLimit != nil {
		if *facetLimit < 1 || *facetLimit > MaxFacetLimit {
			return 0, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"facet_limit" must be between 1 and %d`, MaxFacetLimit), map[string]any{"field": "facet_limit"})
		}
		limit = *facetLimit
	}
	return limit, nil
}

// ValidateFacets validates query.IncludeFacets, query.Facets, and
// query.FacetLimit, returning the resolved bucket limit (DefaultFacetLimit when
// FacetLimit is 0 and IncludeFacets is true; 0 when IncludeFacets is false).
func (query PathQuery) ValidateFacets() (int, error) {
	if !query.IncludeFacets {
		if len(query.Facets) > 0 {
			return 0, apierr.New(apierr.CodeInvalidRequest, `"facets" requires IncludeFacets`, map[string]any{"field": "facets"})
		}
		if query.FacetLimit != 0 {
			return 0, apierr.New(apierr.CodeInvalidRequest, `"facet_limit" requires IncludeFacets`, map[string]any{"field": "facet_limit"})
		}
		return 0, nil
	}

	if len(query.Facets) == 0 {
		return 0, apierr.New(apierr.CodeInvalidRequest, `"facets" is required when IncludeFacets is set`, map[string]any{"field": "facets"})
	}
	if err := validateFacetKeys(query.Facets); err != nil {
		return 0, err
	}

	limit := query.FacetLimit
	if limit == 0 {
		return DefaultFacetLimit, nil
	}
	if limit < 1 || limit > MaxFacetLimit {
		return 0, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"facet_limit" must be between 1 and %d`, MaxFacetLimit), map[string]any{"field": "facet_limit"})
	}
	return limit, nil
}

func validateFacetKeys(keys []string) error {
	if len(keys) > MaxFacetKeys {
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"facets" may name at most %d keys`, MaxFacetKeys), map[string]any{"field": "facets"})
	}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if err := pathcond.CheckReadKey(key); err != nil {
			return err
		}
		if seen[key] {
			return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"facets" names key %q more than once`, key), map[string]any{"field": "facets"})
		}
		seen[key] = true
	}
	return nil
}

// SortFacetBuckets sorts buckets in place by PathCount descending, then by
// typed value ascending with type precedence number < string < boolean.
func SortFacetBuckets(buckets []PathFacetBucket) {
	slices.SortFunc(buckets, compareFacetBuckets)
}

// DecodeFacetBucketValue decodes a stored (kind, value) pair from
// path_attributes into its typed AttributeValue: string for 's'/'m',
// canonical json.Number for 'n', or bool for 'b'.
func DecodeFacetBucketValue(kind AttributeKind, value string) (AttributeValue, error) {
	switch kind {
	case AttributeKindString, AttributeKindMember:
		return value, nil
	case AttributeKindBool:
		switch value {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return nil, fmt.Errorf("database contains invalid boolean facet value %q", value)
		}
	case AttributeKindNumber:
		decoded, err := DecodeAttributeValue(value)
		if err != nil {
			return nil, err
		}
		num, ok := decoded.(json.Number)
		if !ok {
			return nil, fmt.Errorf("database contains non-numeric facet value %q", value)
		}
		return num, nil
	default:
		return nil, fmt.Errorf("database contains unknown facet bucket kind %q", kind)
	}
}

type facetBucketKey struct {
	kind  AttributeKind
	value string
}

// FacetAccumulator merges typed facet bucket counts across one or more store
// query batches and produces sorted, truncated PathAttributeFacet slices in
// request key order.
type FacetAccumulator struct {
	keys   []string
	counts map[string]map[facetBucketKey]int64
}

// NewFacetAccumulator returns an accumulator initialized for keys in request
// order.
func NewFacetAccumulator(keys []string) *FacetAccumulator {
	counts := make(map[string]map[facetBucketKey]int64, len(keys))
	for _, key := range keys {
		counts[key] = map[facetBucketKey]int64{}
	}
	return &FacetAccumulator{
		keys:   slices.Clone(keys),
		counts: counts,
	}
}

// Add merges count matching paths for (key, kind, value). String-set members
// ('m') are merged into scalar string ('s') buckets. Unknown keys are ignored.
func (acc *FacetAccumulator) Add(key string, kind AttributeKind, value string, count int64) {
	buckets := acc.counts[key]
	if buckets == nil {
		return
	}
	if kind == AttributeKindMember {
		kind = AttributeKindString
	}
	buckets[facetBucketKey{kind: kind, value: value}] += count
}

// Build decodes, sorts, and truncates accumulated buckets to limit per key,
// returning one PathAttributeFacet per requested key in request order.
func (acc *FacetAccumulator) Build(limit int) ([]PathAttributeFacet, error) {
	facets := make([]PathAttributeFacet, len(acc.keys))
	for i, key := range acc.keys {
		counts := acc.counts[key]
		buckets := make([]PathFacetBucket, 0, len(counts))
		for bk, count := range counts {
			val, err := DecodeFacetBucketValue(bk.kind, bk.value)
			if err != nil {
				return nil, fmt.Errorf("facet %q: %w", key, err)
			}
			buckets = append(buckets, PathFacetBucket{
				Value:     val,
				PathCount: count,
			})
		}
		SortFacetBuckets(buckets)
		truncated := false
		if limit > 0 && len(buckets) > limit {
			truncated = true
			buckets = buckets[:limit]
		}
		facets[i] = PathAttributeFacet{
			Key:       key,
			Buckets:   buckets,
			Truncated: truncated,
		}
	}
	return facets, nil
}

func compareFacetBuckets(left, right PathFacetBucket) int {
	if order := cmp.Compare(right.PathCount, left.PathCount); order != 0 {
		return order
	}
	leftRank, leftNum, leftStr, leftBool := facetBucketSortParts(left.Value)
	rightRank, rightNum, rightStr, rightBool := facetBucketSortParts(right.Value)
	if order := cmp.Compare(leftRank, rightRank); order != 0 {
		return order
	}
	switch leftRank {
	case 0:
		return cmp.Compare(leftNum, rightNum)
	case 1:
		return strings.Compare(leftStr, rightStr)
	case 2:
		if leftBool == rightBool {
			return 0
		}
		if !leftBool {
			return -1
		}
		return 1
	default:
		return strings.Compare(leftStr, rightStr)
	}
}

func facetBucketSortParts(value AttributeValue) (rank int, num float64, str string, b bool) {
	switch typed := value.(type) {
	case json.Number:
		if n, err := typed.Float64(); err == nil {
			if n == 0 {
				n = 0
			}
			return 0, n, "", false
		}
		return 3, 0, string(typed), false
	case float64:
		if typed == 0 {
			typed = 0
		}
		return 0, typed, "", false
	case float32:
		n := float64(typed)
		if n == 0 {
			n = 0
		}
		return 0, n, "", false
	case int:
		return 0, float64(typed), "", false
	case int64:
		return 0, float64(typed), "", false
	case int32:
		return 0, float64(typed), "", false
	case uint:
		return 0, float64(typed), "", false
	case uint64:
		return 0, float64(typed), "", false
	case string:
		return 1, 0, typed, false
	case bool:
		return 2, 0, "", typed
	default:
		encoded, _ := json.Marshal(value)
		return 3, 0, string(encoded), false
	}
}
