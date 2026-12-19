// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestCalendarFieldDetails(t *testing.T) {
	// The wire counts integers. None of the 8,869 between December 31
	// and January 1 is a missing day.
	for _, field := range []Evidence{
		{Type: "DATE_COMPACT", Min: "20261231", Max: "20270101"},
		{Type: "COUNTER", Min: "20261231235959", Max: "20270101000000"},
	} {
		field.Complete = true
		field.Statistics = &FieldStatistics{Timestamp: field.Type == "COUNTER", Range: "incomplete", Distinct: 2, Missing: new(int64(8869))}
		detail, _ := fieldDetail(field, 2)
		if strings.Contains(detail, "missing") || !strings.Contains(detail, field.Min+".."+field.Max) {
			t.Errorf("calendar field: %s", detail)
		}
	}
}

func TestMixedFieldExtrema(t *testing.T) {
	for _, tc := range []struct {
		name, pattern, kind, first, last string
		values                           []string
	}{
		{"hex", "part-%s.bin", "HEX_ID", "0000000a", "99999999", []string{"99999999", "0000000a", "0000000b", "00000100"}},
		{"short and hex", "part-%s.bin", "HEX_ID", "0000000a", "99", []string{"99", "0000000a", "0000000b", "01"}},
		{"partition", "id=%s/file.bin", "VAR", "00098", "9999", []string{"01", "9999", "000ab", "00098"}},
		{"digits only", "id=%s/file.bin", "VAR", "01", "9999", []string{"01", "9999", "00098"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rows []Example
			for _, value := range tc.values {
				rows = append(rows, Example{Key: fmt.Sprintf(tc.pattern, value), Size: 1})
			}
			result, err := Compute(t.Context(), fromRows(rows))
			if err != nil || len(result.Top) != 1 || len(result.Top[0].Fields) != 1 {
				t.Fatal(err, result.Top)
			}
			f := result.Top[0].Fields[0]
			if f.Type != tc.kind || f.Min != tc.first || f.Max != tc.last {
				t.Errorf("got %s %s..%s, want %s %s..%s", f.Type, f.Min, f.Max, tc.kind, tc.first, tc.last)
			}
		})
	}
}

// Lanes that see only numbers of one width keep no byte order of their
// own, and each passes the distinct cap before the merge. Merged with the
// lane of a hexadecimal value, the field still has its byte extremes.
func TestMixedFieldAfterDistinctCap(t *testing.T) {
	files := []file{{"part-0000000a.bin", 1}, {"part-99999999.bin", 1}}
	for n := range 8 * (distinctCap + 1) {
		files = append(files, file{fmt.Sprintf("part-%08d.bin", 100+n), 1})
	}
	files = sortedFiles(files)
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, lanes := range []int{1, 4} {
		for seed := range uint64(4) {
			result := countOnLanes(t, rules, files, lanes, seed)
			if len(result.Top) != 1 || len(result.Top[0].Fields) != 1 {
				t.Fatal(result.Top)
			}
			f := result.Top[0].Fields[0]
			if f.Min != "0000000a" || f.Max != "99999999" || f.Statistics.MoreThan != distinctCap {
				t.Errorf("%d lanes, seed %d: %s..%s, want 0000000a..99999999", lanes, seed, f.Min, f.Max)
			}
		}
	}
}

// A folder of ids, a fifth of them digits alone, below one-digit folders:
// the ids are a field of the id reading and the digit a oneDigit field.
// On any split into lanes, each past the distinct cap, the count gives
// what one lane gives, and the ids keep their byte extremes, which no
// ordering that puts digits first gives.
func TestIDAndOneDigitFieldsOnLanes(t *testing.T) {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	random := rand.New(rand.NewPCG(1, 2))
	id := func(n int) string {
		b := make([]byte, 20)
		for i := range b {
			if n%5 == 0 {
				b[i] = alphabet[random.IntN(10)]
			} else {
				b[i] = alphabet[random.IntN(len(alphabet))]
			}
		}
		return string(b)
	}
	files := []file{{"set-0/000AB3K7Q9M2X5T8W1ZC/part-0.bin", 1}, {"set-1/99999999999999999999/part-0.bin", 1}}
	for n := range 8 * (distinctCap + 1) {
		files = append(files, file{fmt.Sprintf("set-%d/%s/part-%d.bin", n%4, id(n), n%7), 1})
	}
	files = sortedFiles(files)
	s := NewSampler(InferenceSampleK)
	feed(t, s, files)
	rules, err := Learn(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	one := countOnLanes(t, rules, files, 1, 0)
	if len(one.Top) != 1 || one.Top[0].Display() != "set-{0,1,2,3}/{name · >256 values}/part-{0..6}.bin" {
		t.Fatalf("rows %v", one.Top)
	}
	digit, ids := one.Top[0].Fields[0], one.Top[0].Fields[1]
	if digit.Type != "COUNTER" || digit.Min != "0" || digit.Max != "3" || ids.Type != "VAR" || ids.Min != "000AB3K7Q9M2X5T8W1ZC" || ids.Max < "Z" {
		t.Fatalf("fields %+v and %+v", digit, ids)
	}
	want := everything(t, one)
	for seed, lanes := range []int{2, 3, 4, 8} {
		if got := everything(t, countOnLanes(t, rules, files, lanes, uint64(seed))); got != want {
			t.Fatalf("on %d lanes:\n%s\n%s", lanes, got, want)
		}
	}
}
