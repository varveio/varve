// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"math"
)

func ptr(n int64) *int64 { return &n }

// MarshalJSON encodes unavailable measurements or omitted names as null where applicable.
func (m Measure) MarshalJSON() ([]byte, error) {
	x := struct {
		Count int64  `json:"file_count"`
		Size  *int64 `json:"size_bytes"`
	}{m.Count, nil}
	if !m.Sizeless() {
		x.Size = ptr(m.Size)
	}
	return json.Marshal(x)
}

// MarshalJSON encodes unavailable measurements or omitted names as null where applicable.
func (s Shares) MarshalJSON() ([]byte, error) {
	var b *float64
	if !s.unknown {
		b = &s.Size
	}
	return json.Marshal(struct {
		Count float64  `json:"file_count"`
		Size  *float64 `json:"size_bytes"`
	}{s.Count, b})
}

// MarshalJSON encodes unavailable measurements or omitted names as null where applicable.
func (x Example) MarshalJSON() ([]byte, error) {
	var key *string
	if x.Key != "" {
		key = &x.Key
	}
	var n *int64
	if x.Size >= 0 {
		n = &x.Size
	}
	return json.Marshal(struct {
		Key      *string `json:"key"`
		Size     *int64  `json:"size_bytes"`
		Omitted  bool    `json:"name_omitted,omitempty"`
		Modified *string `json:"modified_at"`
	}{key, n, key == nil, nil})
}

// example is the Example of the file of key that m counts.
func (m Measure) example(key string) Example {
	x := Example{Key: key, Size: m.Size, Length: m.Length}
	if m.Partial() {
		x.Size = -1
	}
	if m.Unlengthed > 0 {
		x.Length = -1
	}
	return x
}

func addM(a *Measure, b Measure) {
	if b.Size > math.MaxInt64-a.Size || b.Length > math.MaxInt64-a.Length || b.Count > math.MaxInt64-a.Count {
		a.bad = true
		return
	}
	a.Size += b.Size
	a.Length += b.Length
	a.Count += b.Count
	a.Unsized += b.Unsized
	a.Unlengthed += b.Unlengthed
	a.bad = a.bad || b.bad
}
