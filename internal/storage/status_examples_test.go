// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// TestStatusExamplesRefusesCondition checks that StatusExamples refuses any
// StatusRequest.Examples filter carrying a Condition before calling read,
// whether SQL could select it as attribute conjuncts or not.
func TestStatusExamplesRefusesCondition(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	nearest := &storage.StatusPlace{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, Path: "runs/"}

	for _, test := range []struct {
		name       string
		expression string
		unselected bool
	}{
		{"AttributeConjunct", "@env:prod", false},
		{"NegatedTag", "-team:ops", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := pathquery.Parse(test.expression, now)
			if err != nil || parsed.Condition == nil {
				t.Fatalf("Parse(%q) = (%v, %v), want a Condition", test.expression, parsed.Condition, err)
			}
			if got := storage.UnselectedCondition(parsed.Condition) != nil; got != test.unselected {
				t.Fatalf("UnselectedCondition(%q) != nil is %t, want %t", test.expression, got, test.unselected)
			}

			result := &storage.StatusSnapshot{Nearest: nearest, LocalExampleCount: 3, MoreExamples: true}
			reads := 0
			examples, err := storage.StatusExamples(
				storage.StatusRequest{Examples: &storage.PathFilter{Condition: parsed.Condition}},
				result,
				func(storage.StatusExampleRead) ([]string, error) {
					reads++
					return []string{"runs/"}, nil
				},
			)
			var refusal *apierr.Error
			if !errors.Is(err, storage.ErrStatusExamplesCondition) || !errors.As(err, &refusal) || refusal.Code() != apierr.CodeNotImplemented {
				t.Fatalf("StatusExamples error = %v, want ErrStatusExamplesCondition (%s)", err, apierr.CodeNotImplemented)
			}
			if examples != nil || reads != 0 || result.LocalExampleCount != 3 || !result.MoreExamples {
				t.Errorf("StatusExamples = (%q, reads=%d, local=%d, more=%t), want nil examples, 0 reads, and unchanged snapshot fields (local=3, more=true)",
					examples, reads, result.LocalExampleCount, result.MoreExamples)
			}
		})
	}
}

// TestStatusExamplesReadFails fails each read a choice makes, in turn: the
// one near the place, the one for the shared example and the one of the
// whole filter. The choice makes no read after it, and returns its error as
// it is and no example, not those read before it.
func TestStatusExamplesReadFails(t *testing.T) {
	failure := errors.New("the read failed")
	nearest := &storage.StatusPlace{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, Path: "runs/"}
	for _, test := range []struct {
		name    string
		nearest *storage.StatusPlace
		// reads are what the reads before the failing one answer.
		reads [][]string
	}{
		{"Near", nearest, nil},
		{"Shared", nearest, [][]string{{"runs/"}}},
		{"BroaderAfterNear", nearest, [][]string{nil}},
		{"Broader", nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := storage.StatusRequest{Examples: &storage.PathFilter{}, ExampleTags: map[string][]string{"team": {"atlas"}}}
			reads := 0
			examples, err := storage.StatusExamples(request, &storage.StatusSnapshot{Nearest: test.nearest}, func(storage.StatusExampleRead) ([]string, error) {
				reads++
				if reads <= len(test.reads) {
					return test.reads[reads-1], nil
				}
				return nil, failure
			})
			if err != failure || examples != nil || reads != len(test.reads)+1 {
				t.Errorf("StatusExamples = (%q, %v) after %d reads, want no example and the failure of read %d", examples, err, reads, len(test.reads)+1)
			}
		})
	}
}
