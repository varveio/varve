// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

func TestDecodeAttributeValue(t *testing.T) {
	tests := []struct {
		stored string
		want   storage.AttributeValue
	}{
		{`"a b"`, "a b"},
		{`""`, ""},
		{`true`, true},
		{`false`, false},
		// A store may rewrite a number: jsonb gives 1e-7 back as 0.0000001.
		{`0.0000001`, json.Number("1e-7")},
		{`1.50`, json.Number("1.5")},
		{`-0`, json.Number("0")},
		{`1e2`, json.Number("100")},
		{`["only"]`, []string{"only"}},
		{`["b","a","b"]`, []string{"a", "b"}},
	}
	for _, test := range tests {
		got, err := storage.DecodeAttributeValue(test.stored)
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("DecodeAttributeValue(%s) = %#v, %v; want %#v", test.stored, got, err, test.want)
		}
	}
	for _, stored := range []string{``, `null`, `[]`, `[""]`, `[1]`, `["a",1]`, `[["a"]]`, `{"a":1}`, `1 2`, `1e400`, `"\u0000"`, `["a\u0000b"]`, "\"\xff\""} {
		if got, err := storage.DecodeAttributeValue(stored); err == nil {
			t.Errorf("DecodeAttributeValue(%q) = %#v, want an error", stored, got)
		}
	}
}

func TestCanonicalAttributeValueAndCaps(t *testing.T) {
	ok2048 := strings.Repeat("a", storage.MaxAttributeStringBytes)
	over2048 := strings.Repeat("a", storage.MaxAttributeStringBytes+1)
	ok1024 := strings.Repeat("m", storage.MaxAttributeMemberBytes)
	over1024 := strings.Repeat("m", storage.MaxAttributeMemberBytes+1)
	over4KiBSet := []string{
		strings.Repeat("a", 1024),
		strings.Repeat("b", 1024),
		strings.Repeat("c", 1024),
		strings.Repeat("d", 1024),
		"e",
	}

	valid := []struct {
		name  string
		input storage.AttributeValue
		want  string
	}{
		{"empty scalar string", "", `""`},
		{"scalar string at 2048 B", ok2048, `"` + ok2048 + `"`},
		{"singleton string set", []string{"a"}, `["a"]`},
		{"dedup and sort []string", []string{"z", "a", "m", "a"}, `["a","m","z"]`},
		{"dedup and sort []any", []any{"b", "a", "b"}, `["a","b"]`},
		{"set member at 1024 B", []string{ok1024}, `["` + ok1024 + `"]`},
		{"negative zero", math.Copysign(0, -1), `0`},
		{"1.50 json.Number", json.Number("1.50"), `1.5`},
		{"1e2 json.Number", json.Number("1e2"), `100`},
		{"max safe integer", int64(9007199254740991), `9007199254740991`},
		{"min safe integer", int64(-9007199254740991), `-9007199254740991`},
		{"bool true", true, `true`},
	}
	for _, tc := range valid {
		got, err := storage.CanonicalAttributeValue(tc.input)
		if err != nil || got != tc.want {
			t.Errorf("%s: CanonicalAttributeValue = (%q, %v), want %q", tc.name, got, err, tc.want)
		}
	}

	invalid := []struct {
		name  string
		input storage.AttributeValue
	}{
		{"nil", nil},
		{"empty []string", []string{}},
		{"empty []any", []any{}},
		{"empty set member", []string{""}},
		{"scalar string over 2048 B", over2048},
		{"set member over 1024 B", []string{over1024}},
		{"set over 4 KiB canonical JSON", over4KiBSet},
		{"NUL in scalar", "a\x00b"},
		{"NUL in member", []string{"a\x00b"}},
		{"invalid UTF-8 scalar", "a\xff"},
		{"invalid UTF-8 member", []string{"a\xff"}},
		{"non-string array elem", []any{"a", 1.0}},
		{"nested array", []any{[]any{"a"}}},
		{"object", map[string]any{"a": 1}},
		{"unsafe integer", int64(9007199254740992)},
		{"NaN", math.NaN()},
		{"Inf", math.Inf(1)},
	}
	for _, tc := range invalid {
		if got, err := storage.CanonicalAttributeValue(tc.input); err == nil {
			t.Errorf("%s: CanonicalAttributeValue = %q, want error", tc.name, got)
		}
	}
}

func TestOptionCEncodeDecodeAttributeRows(t *testing.T) {
	negZero := math.Copysign(0, -1)
	input := map[string]storage.AttributeValue{
		"empty":     "",
		"scalar":    "hello",
		"flag":      true,
		"off":       false,
		"neg_zero":  negZero,
		"decimal":   json.Number("1.50"),
		"sci":       json.Number("1e2"),
		"singleton": []string{"a"},
		"formats":   []string{"vcf", "bam", "vcf", "fastq"},
		"varve.id":  "inv_123",
	}

	var allRows []storage.AttributeRow
	for key, val := range input {
		rows, err := storage.EncodeAttributeRows(key, val)
		if err != nil {
			t.Fatalf("EncodeAttributeRows(%q): %v", key, err)
		}
		if key == "neg_zero" {
			if len(rows) != 1 || rows[0].Kind != storage.AttributeKindNumber || rows[0].Value != "0" || rows[0].Num == nil || *rows[0].Num != 0 || math.Signbit(*rows[0].Num) {
				t.Fatalf("neg_zero row = %+v, want kind='n', value='0', num=+0", rows)
			}
		}
		if key == "decimal" {
			if len(rows) != 1 || rows[0].Kind != storage.AttributeKindNumber || rows[0].Value != "1.5" || rows[0].Num == nil || *rows[0].Num != 1.5 {
				t.Fatalf("decimal row = %+v, want kind='n', value='1.5', num=1.5", rows)
			}
		}
		if key == "sci" {
			if len(rows) != 1 || rows[0].Kind != storage.AttributeKindNumber || rows[0].Value != "100" || rows[0].Num == nil || *rows[0].Num != 100 {
				t.Fatalf("sci row = %+v, want kind='n', value='100', num=100", rows)
			}
		}
		if key == "singleton" {
			if len(rows) != 1 || rows[0].Kind != storage.AttributeKindMember || rows[0].Value != "a" || rows[0].Num != nil {
				t.Fatalf("singleton row = %+v, want kind='m', value='a', num=nil", rows)
			}
		}
		allRows = append(allRows, rows...)
	}

	decoded, err := storage.DecodeAttributeRows(allRows)
	if err != nil {
		t.Fatalf("DecodeAttributeRows: %v", err)
	}

	want := map[string]storage.AttributeValue{
		"empty":     "",
		"scalar":    "hello",
		"flag":      true,
		"off":       false,
		"neg_zero":  json.Number("0"),
		"decimal":   json.Number("1.5"),
		"sci":       json.Number("100"),
		"singleton": []string{"a"},
		"formats":   []string{"bam", "fastq", "vcf"},
		"varve.id":  "inv_123",
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("DecodeAttributeRows =\n%#v\nwant\n%#v", decoded, want)
	}

	// Empty rows return non-nil empty map.
	empty, err := storage.DecodeAttributeRows(nil)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("DecodeAttributeRows(nil) = (%#v, %v), want non-nil empty map", empty, err)
	}

	// Corrupted rows must be rejected.
	one := 1.0
	two := 2.0
	nan := math.NaN()
	corrupt := []struct {
		name string
		rows []storage.AttributeRow
	}{
		{"empty key", []storage.AttributeRow{{Key: "", Kind: storage.AttributeKindString, Value: "a"}}},
		{"mixed scalar and member", []storage.AttributeRow{
			{Key: "k", Kind: storage.AttributeKindString, Value: "a"},
			{Key: "k", Kind: storage.AttributeKindMember, Value: "b"},
		}},
		{"mixed member then scalar", []storage.AttributeRow{
			{Key: "k", Kind: storage.AttributeKindMember, Value: "b"},
			{Key: "k", Kind: storage.AttributeKindBool, Value: "true"},
		}},
		{"duplicate scalar", []storage.AttributeRow{
			{Key: "k", Kind: storage.AttributeKindString, Value: "a"},
			{Key: "k", Kind: storage.AttributeKindString, Value: "b"},
		}},
		{"duplicate member", []storage.AttributeRow{
			{Key: "k", Kind: storage.AttributeKindMember, Value: "a"},
			{Key: "k", Kind: storage.AttributeKindMember, Value: "a"},
		}},
		{"empty member", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindMember, Value: ""}}},
		{"string with num", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindString, Value: "a", Num: &one}}},
		{"bool with num", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindBool, Value: "true", Num: &one}}},
		{"member with num", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindMember, Value: "a", Num: &one}}},
		{"number with nil num", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindNumber, Value: "1"}}},
		{"number with NaN", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindNumber, Value: "1", Num: &nan}}},
		{"number value/num mismatch", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindNumber, Value: "1", Num: &two}}},
		{"invalid bool text", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindBool, Value: "yes"}}},
		{"unknown kind", []storage.AttributeRow{{Key: "k", Kind: "x", Value: "a"}}},
		{"NUL in value", []storage.AttributeRow{{Key: "k", Kind: storage.AttributeKindString, Value: "a\x00b"}}},
	}
	for _, tc := range corrupt {
		if got, err := storage.DecodeAttributeRows(tc.rows); err == nil {
			t.Errorf("%s: DecodeAttributeRows = %#v, want error", tc.name, got)
		}
	}
}

func TestApplyAttributeMutations(t *testing.T) {
	t.Run("set add remove and empty array delete", func(t *testing.T) {
		existing := map[string]storage.AttributeValue{
			"scalar":   "bam",
			"set":      []string{"a", "b"},
			"single":   []string{"only"},
			"drop_nil": "old",
			"drop_arr": []string{"x"},
			"varve.id": "inv_1",
		}
		next, changed, err := storage.ApplyAttributeMutations(
			existing,
			map[string]storage.AttributeValue{
				"drop_nil": nil,
				"drop_arr": []string{},
				"new_num":  json.Number("1.50"),
			},
			false,
			map[string][]string{
				"scalar":  {"fastq"},       // promotes non-empty scalar -> set
				"created": {"z", "a", "z"}, // creates new set
			},
			map[string][]string{
				"set":     {"b"},     // leaves singleton ["a"]
				"single":  {"only"},  // deletes key when last member removed
				"missing": {"ghost"}, // no-op on absent key
			},
		)
		if err != nil {
			t.Fatalf("ApplyAttributeMutations: %v", err)
		}

		want := map[string]storage.AttributeValue{
			"scalar":   []string{"bam", "fastq"},
			"set":      []string{"a"},
			"created":  []string{"a", "z"},
			"new_num":  json.Number("1.5"),
			"varve.id": "inv_1",
		}
		if !reflect.DeepEqual(next, want) {
			t.Errorf("next =\n%#v\nwant\n%#v", next, want)
		}
		wantChanged := []string{"created", "drop_arr", "drop_nil", "new_num", "scalar", "set", "single"}
		if !slices.Equal(changed, wantChanged) {
			t.Errorf("changed = %v, want %v", changed, wantChanged)
		}
	})

	t.Run("removeAll preserves varve namespace", func(t *testing.T) {
		existing := map[string]storage.AttributeValue{
			"user":     "v",
			"varve.id": "inv_1",
		}
		next, changed, err := storage.ApplyAttributeMutations(existing, nil, true, nil, nil)
		if err != nil {
			t.Fatalf("removeAll: %v", err)
		}
		if !reflect.DeepEqual(next, map[string]storage.AttributeValue{"varve.id": "inv_1"}) {
			t.Errorf("next = %#v, want only varve.id", next)
		}
		if !slices.Equal(changed, []string{"user"}) {
			t.Errorf("changed = %v, want [user]", changed)
		}
	})

	t.Run("promoting scalar to same-value singleton counts as changed", func(t *testing.T) {
		next, changed, err := storage.ApplyAttributeMutations(
			map[string]storage.AttributeValue{"k": "a"},
			nil, false,
			map[string][]string{"k": {"a"}},
			nil,
		)
		if err != nil {
			t.Fatalf("promote: %v", err)
		}
		if !reflect.DeepEqual(next, map[string]storage.AttributeValue{"k": []string{"a"}}) {
			t.Errorf("next = %#v, want singleton []string{a}", next)
		}
		if !slices.Equal(changed, []string{"k"}) {
			t.Errorf("changed = %v, want [k]", changed)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		existing := map[string]storage.AttributeValue{
			"empty":    "",
			"num":      json.Number("42"),
			"flag":     true,
			"str":      "hello",
			"long_str": strings.Repeat("x", 1500),
		}
		cases := []struct {
			name         string
			set          map[string]storage.AttributeValue
			removeAll    bool
			add          map[string][]string
			removeValues map[string][]string
			wantCode     apierr.Code
			wantField    string
		}{
			{"removeAll + set", map[string]storage.AttributeValue{"a": "1"}, true, nil, nil, apierr.CodeInvalidRequest, "attributes"},
			{"removeAll + add", nil, true, map[string][]string{"a": {"1"}}, nil, apierr.CodeInvalidRequest, "add_attributes"},
			{"removeAll + removeValues", nil, true, nil, map[string][]string{"a": {"1"}}, apierr.CodeInvalidRequest, "remove_attribute_values"},
			{"set + add same key", map[string]storage.AttributeValue{"a": "1"}, false, map[string][]string{"a": {"2"}}, nil, apierr.CodeInvalidRequest, "add_attributes.a"},
			{"set + removeValues same key", map[string]storage.AttributeValue{"a": "1"}, false, nil, map[string][]string{"a": {"2"}}, apierr.CodeInvalidRequest, "remove_attribute_values.a"},
			{"add + removeValues same key", nil, false, map[string][]string{"a": {"1"}}, map[string][]string{"a": {"2"}}, apierr.CodeInvalidRequest, "remove_attribute_values.a"},
			{"add on empty string scalar", nil, false, map[string][]string{"empty": {"a"}}, nil, apierr.CodeInvalidRequest, "add_attributes.empty"},
			{"add on number", nil, false, map[string][]string{"num": {"a"}}, nil, apierr.CodeInvalidRequest, "add_attributes.num"},
			{"add on bool", nil, false, map[string][]string{"flag": {"a"}}, nil, apierr.CodeInvalidRequest, "add_attributes.flag"},
			{"add promoting >1024 B scalar", nil, false, map[string][]string{"long_str": {"a"}}, nil, apierr.CodeInvalidRequest, "add_attributes.long_str"},
			{"removeValues on string scalar", nil, false, nil, map[string][]string{"str": {"hello"}}, apierr.CodeInvalidRequest, "remove_attribute_values.str"},
			{"removeValues on empty string scalar", nil, false, nil, map[string][]string{"empty": {"a"}}, apierr.CodeInvalidRequest, "remove_attribute_values.empty"},
			{"removeValues on number", nil, false, nil, map[string][]string{"num": {"42"}}, apierr.CodeInvalidRequest, "remove_attribute_values.num"},
			{"removeValues on bool", nil, false, nil, map[string][]string{"flag": {"true"}}, apierr.CodeInvalidRequest, "remove_attribute_values.flag"},
			{"reserved varve.* in set", map[string]storage.AttributeValue{"varve.x": "1"}, false, nil, nil, apierr.CodeInvalidKey, ""},
			{"reserved varve.* in add", nil, false, map[string][]string{"varve.x": {"1"}}, nil, apierr.CodeInvalidKey, ""},
			{"reserved varve.* in removeValues", nil, false, nil, map[string][]string{"varve.x": {"1"}}, apierr.CodeInvalidKey, ""},
			{"empty slice in add", nil, false, map[string][]string{"k": {}}, nil, apierr.CodeInvalidRequest, "add_attributes.k"},
			{"empty string member in add", nil, false, map[string][]string{"k": {""}}, nil, apierr.CodeInvalidRequest, "add_attributes.k"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := storage.ApplyAttributeMutations(existing, tc.set, tc.removeAll, tc.add, tc.removeValues)
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != tc.wantCode {
					t.Fatalf("got %v, want code %s", err, tc.wantCode)
				}
				if tc.wantField != "" {
					gotField, _ := failure.Details()["field"].(string)
					if gotField != tc.wantField {
						t.Errorf("field = %q, want %q", gotField, tc.wantField)
					}
				}
			})
		}
	})

	t.Run("64 KiB whole-map budget", func(t *testing.T) {
		set := map[string]storage.AttributeValue{}
		val := strings.Repeat("v", 2000)
		for i := range 35 {
			set["k"+string(rune('a'+i/26))+string(rune('a'+i%26))] = val
		}
		_, _, err := storage.ApplyAttributeMutations(nil, set, false, nil, nil)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
			t.Fatalf("got %v, want INVALID_REQUEST", err)
		}
		if gotField, _ := failure.Details()["field"].(string); gotField != "attributes" {
			t.Errorf("field = %q, want attributes", gotField)
		}
	})
}

func TestStorageClassAndTagCaps(t *testing.T) {
	if err := storage.ValidateStorageClass(""); err != nil {
		t.Errorf("empty storage class should be allowed (unknown): %v", err)
	}
	if err := storage.ValidateStorageClass(strings.Repeat("S", storage.MaxStorageClassBytes)); err != nil {
		t.Errorf("256 B storage class should be allowed: %v", err)
	}
	if err := storage.ValidateStorageClass(strings.Repeat("S", storage.MaxStorageClassBytes+1)); err == nil {
		t.Error("257 B storage class should be rejected")
	}
	if err := storage.ValidateStorageClass("BAD\x00CLASS"); err == nil {
		t.Error("NUL storage class should be rejected")
	}
	if err := storage.ValidateOwnFigures(usage.OwnFigures{
		Classes: []usage.OwnClass{usage.NewOwnClass(strings.Repeat("X", storage.MaxStorageClassBytes+1), 1, 10, 0, 10, 0, 0)},
	}); err == nil {
		t.Error("ValidateOwnFigures should reject >256 B class")
	}

	// Tag value > 2048 B refused on path write.
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	service, _, id := lookingService(t, &lookDisk{t: t}, &now)
	okTag := strings.Repeat("t", storage.MaxTagValueBytes)
	overTag := strings.Repeat("t", storage.MaxTagValueBytes+1)
	if _, err := service.CreatePath(ctx, id, "tag-ok", storage.PathPatch{Tags: map[string]*string{"k": &okTag}}); err != nil {
		t.Fatalf("2048 B tag refused: %v", err)
	}
	_, err := service.CreatePath(ctx, id, "tag-over", storage.PathPatch{Tags: map[string]*string{"k": &overTag}})
	assertCode(t, err, apierr.CodeInvalidRequest)
}
