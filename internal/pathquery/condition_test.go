// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/usage"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern string
		text    string
		want    bool
	}{
		{pattern: "*", text: "", want: true},
		{pattern: "*", text: "a/b", want: true},
		{pattern: "runs/*", text: "runs/a/b", want: true},
		{pattern: "runs/*", text: "run", want: false},
		{pattern: "*.log", text: "a/b.log", want: true},
		{pattern: "*.log", text: "a/b.log.gz", want: false},
		{pattern: "*tmp*", text: "a/tmp/b", want: true},
		{pattern: "runs/*/work/*.log", text: "runs/a/b/work/c/d.log", want: true},
		{pattern: "runs/*/work/*.log", text: "runs/work/d.log", want: false},
		{pattern: "a*a", text: "a", want: false},
		{pattern: "a*a", text: "aa", want: true},
		{pattern: "ab*ba", text: "aba", want: false},
		{pattern: "a**b", text: "ab", want: true},
		{pattern: "*a*b*", text: "ba", want: false},
		{pattern: "*a*b*", text: "bab", want: true},
		{pattern: "é*ö", text: "éxö", want: true},
	}
	for _, test := range cases {
		if got := newGlob(strings.Split(test.pattern, "*")).matches(test.text); got != test.want {
			t.Errorf("%q matches %q = %v, want %v", test.pattern, test.text, got, test.want)
		}
	}
}

// TestGlobAgreesWithRegexp checks the glob against the equivalent regular
// expression, over every short pattern and text of a small alphabet.
func TestGlobAgreesWithRegexp(t *testing.T) {
	words := []string{"", "a", "b", "/", "ab", "ba", "aa", "a/"}
	texts := []string{""}
	shorter := texts
	for range 5 {
		var longer []string
		for _, text := range shorter {
			longer = append(longer, text+"a", text+"b", text+"/")
		}
		texts, shorter = append(texts, longer...), longer
	}

	var patterns [][]string
	for _, first := range words {
		for _, last := range words {
			patterns = append(patterns, []string{first, last})
			for _, middle := range words {
				patterns = append(patterns, []string{first, middle, last})
				for _, second := range words {
					patterns = append(patterns, []string{first, middle, second, last})
				}
			}
		}
	}

	for _, parts := range patterns {
		quoted := make([]string, len(parts))
		for index, part := range parts {
			quoted[index] = regexp.QuoteMeta(part)
		}
		expression := regexp.MustCompile("(?s)^" + strings.Join(quoted, ".*") + "$")
		pattern := newGlob(parts)
		for _, text := range texts {
			if got, want := pattern.matches(text), expression.MatchString(text); got != want {
				t.Fatalf("%q matches %q = %v, the regexp %v", strings.Join(parts, "*"), text, got, want)
			}
		}
	}
}

// TestGlobIsLinear matches patterns that would take a backtracking
// matcher exponential time; the test would time out.
func TestGlobIsLinear(t *testing.T) {
	text := strings.Repeat("a", 4096)
	stars := strings.Split(strings.Repeat("a*", 200)+"a", "*")
	if !newGlob(stars).matches(text) {
		t.Error("a*…*a does not match a…a")
	}
	stars = strings.Split("*"+strings.Repeat("a*", 200)+"b*", "*")
	if newGlob(stars).matches(text) {
		t.Error("*a*…*b* matches a…a")
	}
}

func TestConditionHolds(t *testing.T) {
	tag := func(key string) field { return field{kind: fieldTag, key: key} }
	attribute := func(key string) field { return field{kind: fieldAttribute, key: key} }
	path := field{kind: fieldPath}
	row := &pathcond.ConditionRow{
		Path:       "runs/a/task-17",
		Tags:       map[string]string{"folder.kind": "task", "pipeline": "sigma", "size": "big"},
		Attributes: map[string]any{"task.exit-code": 137.0, "name": "align", "cached": true, "labels": []any{"x"}, "mixed": []any{"x", 1.0}},
	}

	cases := []struct {
		node    node
		printed string
		holds   bool
	}{
		{&presence{tag("pipeline")}, `pipeline exists`, true},
		{&presence{tag("owner")}, `owner exists`, false},
		{&presence{path}, `path exists`, true},
		{&oneOf{tag("size"), []any{"big"}}, `"size" = "big"`, true},
		{&oneOf{attribute("task.exit-code"), []any{137.0, "137"}}, `@task.exit-code in [137, "137"]`, true},
		{&oneOf{attribute("task.exit-code"), []any{"137"}}, `@task.exit-code = "137"`, false},
		{&oneOf{attribute("name"), []any{150.0, "150"}}, `@name in [150, "150"]`, false},
		{&oneOf{attribute("cached"), []any{true, "true"}}, `@cached in [true, "true"]`, true},
		{&oneOf{attribute("labels"), []any{"x", 1.0, true}}, `@labels in ["x", 1, true]`, true},
		{&oneOf{attribute("mixed"), []any{"x", 1.0, true}}, `@mixed in ["x", 1, true]`, false},
		{&oneOf{attribute("task.exit-code"), []any{newGlob([]string{"1", ""})}}, `@task.exit-code = glob "1*"`, false},
		{&oneOf{attribute("name"), []any{newGlob([]string{"a", "n"})}}, `@name = glob "a*n"`, true},
		{&oneOf{path, []any{newGlob([]string{"runs/", "/task-", ""})}}, `path = glob "runs/*/task-*"`, true},
		{&oneOf{path, []any{newGlob([]string{`a*\`, ""})}}, `path = glob "a\\*\\\\*"`, false},
		{&comparison{attribute("task.exit-code"), ">", 100.0}, `@task.exit-code > 100`, true},
		{&comparison{attribute("task.exit-code"), "<=", 137.5}, `@task.exit-code <= 137.5`, true},
		{&comparison{attribute("task.exit-code"), "<", 137.0}, `@task.exit-code < 137`, false},
		{&comparison{attribute("name"), ">", 100.0}, `@name > 100`, false},
		{&comparison{attribute("name"), ">=", "a"}, `@name >= "a"`, true},
		{&comparison{attribute("task.exit-code"), ">=", "1"}, `@task.exit-code >= "1"`, false},
		{&comparison{attribute("missing"), "<", 1.0}, `@missing < 1`, false},

		// A key the row lacks meets no leaf, and so meets its negation.
		{&oneOf{tag("owner"), []any{"x"}}, `owner = "x"`, false},
		{&negation{&oneOf{tag("owner"), []any{"x"}}}, `NOT owner = "x"`, true},
		{&negation{&presence{attribute("owner")}}, `NOT @owner exists`, true},

		{
			&junction{or: true, items: []node{&oneOf{tag("owner"), []any{"x"}}, &oneOf{tag("pipeline"), []any{"sigma"}}}},
			`owner = "x" OR pipeline = "sigma"`, true,
		},
		{
			&junction{items: []node{&oneOf{tag("pipeline"), []any{"sigma"}}, &oneOf{tag("owner"), []any{"x"}}}},
			`pipeline = "sigma" AND owner = "x"`, false,
		},
		{
			&negation{&junction{items: []node{&presence{tag("pipeline")}, &presence{tag("owner")}}}},
			`NOT (pipeline exists AND owner exists)`, true,
		},
		{
			&junction{items: []node{
				&junction{or: true, items: []node{&presence{tag("owner")}, &presence{tag("folder.kind")}}},
				&comparison{attribute("task.exit-code"), ">=", 10.0},
			}},
			`(owner exists OR folder.kind exists) AND @task.exit-code >= 10`, true,
		},
	}
	for _, test := range cases {
		condition := newCondition([]node{test.node})
		if got := printed(condition); got != test.printed {
			t.Errorf("printed %s, want %s", got, test.printed)
		}
		if got := test.node.holds((*pathRow)(row)); got != test.holds {
			t.Errorf("%s holds = %v, want %v", test.printed, got, test.holds)
		}
	}
}

// TestConditionMatches reads queries against one path: a key the path
// lacks meets no term on it, and a value of another type is no match,
// never an error.
func TestConditionMatches(t *testing.T) {
	path := goldenPathOf{
		Path:       "runs/a/task-17",
		Tags:       map[string]string{"folder.kind": "task", "pipeline": "sigma", "reads": "10000000000000000001"},
		Attributes: map[string]any{"task.exit-code": 137.0, "name": "align", "cached": true},
	}

	cases := []struct {
		query   string
		matched bool
	}{
		{query: `folder.kind:task @task.exit-code:137,143`, matched: true},
		{query: `@task.exit-code:>100 @task.exit-code:<137.5`, matched: true},
		{query: `@task.exit-code:137`, matched: true},
		{query: `@cached:true`, matched: true},
		{query: `@cached:false`},
		{query: `pipeline:sigma OR pipeline:rnaseq`, matched: true},
		{query: `-pipeline:rnaseq`, matched: true},
		{query: `path:runs/* path:*/task-*`, matched: true},

		// A key the path lacks.
		{query: `owner:x`},
		{query: `-owner:x`, matched: true},
		{query: `owner:* -owner:x`},
		{query: `owner:x OR pipeline:sigma`, matched: true},
		{query: `pipeline:sigma OR owner:x`, matched: true},
		{query: `@owner:*`},

		// A value of another type.
		{query: `@name:>100`},
		{query: `owner:* OR @name:>100`},
		{query: `@name:150`},
		{query: `@task.exit-code:"137"`},
		{query: `@task.exit-code:>=100`, matched: true},
		{query: `@name:>=100`},
		{query: `@name:>=a`, matched: true},
		{query: `@name:al*`, matched: true},
		{query: `@task.exit-code:13*`},

		// A tag's number compares exactly, past what a float64 holds.
		{query: `reads:>9999999999999999999`, matched: true},
		{query: `reads:<=10000000000000000000`},
		{query: `reads:10000000000000000001..1e20`, matched: true},
	}
	for _, test := range cases {
		query, err := Parse(test.query, time.Now())
		if err != nil {
			t.Fatalf("Parse(%s): %v", test.query, err)
		}
		if matched := holds(query, path); matched != test.matched {
			t.Errorf("%s = %v, want %v", test.query, matched, test.matched)
		}
	}
}

func TestConditionKeys(t *testing.T) {
	query, err := Parse(`-b:x a:y* @n:>1 -@m:*`, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := query.Condition.TagKeys(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("TagKeys = %v", got)
	}
	if got := query.Condition.AttributeKeys(); !slices.Equal(got, []string{"m", "n"}) {
		t.Errorf("AttributeKeys = %v", got)
	}

	if query.Condition.ReadsFacts() || len(query.Condition.DirectTagKeys()) > 0 {
		t.Errorf("the condition reads facts or direct tags")
	}

	query, err = Parse(`-direct:c:x (direct:"size":y OR -size:>1G)`, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := query.Condition.DirectTagKeys(); !slices.Equal(got, []string{"c", "size"}) || !query.Condition.ReadsFacts() || len(query.Condition.TagKeys()) > 0 {
		t.Errorf("DirectTagKeys = %v, ReadsFacts = %v", got, query.Condition.ReadsFacts())
	}

	query, err = Parse(`a:x`, time.Now())
	if err != nil || query.Condition != nil {
		t.Errorf("a:x has the condition %v, %v; want it lowered to Tags", query.Condition, err)
	}
}

func TestAttributeConjuncts(t *testing.T) {
	cases := []struct {
		query string
		terms []pathcond.AttributeTerm
		whole bool
	}{
		{`@n:>1`, []pathcond.AttributeTerm{{Key: "n", Operator: ">", Bound: 1.0}}, true},
		{`@n:1..5 @m:* @label:"x",a*b`, []pathcond.AttributeTerm{
			{Key: "n", Lower: 1.0, Upper: 5.0},
			{Key: "m"},
			{Key: "label", Values: []any{"x"}, Globs: [][]string{{"a", "b"}}},
		}, true},
		{`@k:b..y`, []pathcond.AttributeTerm{{Key: "k", Lower: "b", Upper: "y"}}, true},
		{`-@k:v`, []pathcond.AttributeTerm{{Key: "k", Negated: true, Values: []any{"v"}}}, true},
		{`-@k:b..y`, []pathcond.AttributeTerm{{Key: "k", Negated: true, Lower: "b", Upper: "y"}}, true},
		{`-@k:a,b`, []pathcond.AttributeTerm{{Key: "k", Negated: true, Values: []any{"a", "b"}}}, true},
		{`-@k:geo*`, []pathcond.AttributeTerm{{Key: "k", Negated: true, Globs: [][]string{{"geo", ""}}}}, true},
		{`-@k:*`, []pathcond.AttributeTerm{{Key: "k", Negated: true}}, true},
		{`-@n:>1 @m:x`, []pathcond.AttributeTerm{
			{Key: "n", Negated: true, Operator: ">", Bound: 1.0},
			{Key: "m", Values: []any{"x"}},
		}, true},
		{`-(@n:>1 @m:x) @k:v`, []pathcond.AttributeTerm{{Key: "k", Values: []any{"v"}}}, false},
		{`@cached:true`, []pathcond.AttributeTerm{{Key: "cached", Values: []any{true, "true"}}}, true},
		{`@n:>1 (a:x OR @m:2)`, []pathcond.AttributeTerm{{Key: "n", Operator: ">", Bound: 1.0}}, false},
		{`@n:>1 path:a*`, []pathcond.AttributeTerm{{Key: "n", Operator: ">", Bound: 1.0}}, false},
		{`@n:>1 OR @m:2`, nil, false},
	}
	for _, test := range cases {
		query, err := Parse(test.query, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		terms, whole := query.Condition.AttributeConjuncts()
		if fmt.Sprint(terms) != fmt.Sprint(test.terms) || whole != test.whole {
			t.Errorf("%s: AttributeConjuncts = %v, %v; want %v, %v", test.query, terms, whole, test.terms, test.whole)
		}
	}
}

// TestQueryRefusesManyKeys counts the keys of the whole query, however
// each term is read: a key once however often it is named, and once as
// an effective tag, once set on the path and once as an attribute.
func TestQueryRefusesManyKeys(t *testing.T) {
	for _, test := range []struct {
		forms []string
		// shared names each key in every form in turn.
		shared bool
	}{
		{forms: []string{"-k%d:x"}},
		{forms: []string{"k%d:x"}},
		{forms: []string{"direct:k%d:x"}},
		{forms: []string{"-k%d:*"}},
		{forms: []string{"@k%d:x"}},
		{forms: []string{"k%d:x", "-k%d:*", "k%d:x*"}},
		{forms: []string{"k%d:x", "direct:k%d:x", "@k%d:x"}, shared: true},
	} {
		forms := test.forms
		var terms []string
		for index := range maxKeys + 1 {
			key := index
			if test.shared {
				key = index / len(forms)
			}
			term := fmt.Sprintf(forms[index%len(forms)], key)
			terms = append(terms, term, term)
		}
		var named []string
		for _, term := range terms {
			if !slices.Contains(named, term) {
				named = append(named, term)
			}
		}
		if len(named) != maxKeys+1 {
			t.Fatalf("%v names %d keys", forms, len(named))
		}

		if _, err := Parse(strings.Join(terms[:2*maxKeys], " "), time.Now()); err != nil {
			t.Errorf("%v, %d keys: %v", forms, maxKeys, err)
		}
		_, err := Parse(strings.Join(terms, " "), time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.start != -1 || !strings.Contains(invalid.message, fmt.Sprintf("at most %d keys, not %d", maxKeys, maxKeys+1)) {
			t.Errorf("%v, %d keys: %v; want an *Error with no offsets", forms, maxKeys+1, err)
		}
	}
}

// TestConditionPrintsTagNumbersExactly prints a tag's bound as the exact
// number it is compared to, not as the nearest float64.
func TestConditionPrintsTagNumbersExactly(t *testing.T) {
	for query, want := range map[string]string{
		"reads:>9999999999999999999": "reads > 9999999999999999999",
		"reads:>1e19":                "reads > 10000000000000000000",
		"reads:>=0.1":                "reads >= 0.1",
		"reads:<1.25e-3":             "reads < 0.00125",
		"reads:<-7":                  "reads < -7",
	} {
		read, err := Parse(query, time.Now())
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if got := printed(read.Condition); got != want {
			t.Errorf("%s prints %q, want %q", query, got, want)
		}
	}
}

// TestConditionMatchesAFile reads a usage report's conditions against
// one file: a figure, time or extension the file has none of meets no
// term on it, so a negated term keeps the file.
func TestConditionMatchesAFile(t *testing.T) {
	size, modified := int64(2048), time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	bam := usage.FileRow{Tags: map[string]string{"owner": "ana"}, FileSize: &size, Size: &size, Modified: &modified, Ext: "bam"}
	bare := usage.FileRow{}
	for _, test := range []struct {
		query     string
		bam, bare bool
	}{
		{"(ext:bam OR owner:bo)", true, false},
		{"(ext:BA* OR -owner:*)", true, true},
		{"(ext:* OR file_size:>1G)", true, false},
		{"-(on_disk:* OR modified:<2026-03-02)", false, true},
		{"(file_size:2KiB OR size:0)", true, false},
		{"(-file_size:<1K OR -ext:bam)", true, true},
	} {
		query, err := ParseFiles(test.query, time.Now())
		if err != nil {
			t.Fatalf("%s: %v", test.query, err)
		}
		if got := query.Condition.MatchesFile(bam); got != test.bam {
			t.Errorf("%s on a BAM file: %t", test.query, got)
		}
		if got := query.Condition.MatchesFile(bare); got != test.bare {
			t.Errorf("%s on a file with nothing known: %t", test.query, got)
		}
	}
}

// TestConditionMatchesWithout leaves out of a match, for a key's group
// under group_unfiltered_keys, each condition joined at the top level
// that reads that key alone, effective or set on the path, however it is
// written; it keeps a condition on the key that also reads another.
// Parentheses around conditions joined by AND change nothing at any depth,
// so a condition on team inside them stays. Each form is joined to a
// condition on team that no form lowers to a filter member, so a row on
// team core meets what is left whatever its project, and a row on another
// team does not.
func TestConditionMatchesWithout(t *testing.T) {
	rows := []struct {
		tags map[string]string
		want bool
	}{
		{map[string]string{"project": "alpha", "team": "core"}, true},
		{map[string]string{"project": "beta", "team": "core"}, true},
		{map[string]string{"team": "core"}, true},
		{map[string]string{"project": "alpha", "team": "other"}, false},
	}
	for _, own := range []string{
		"project:alpha",
		"project:alpha,zeta",
		"project:al*",
		"-project:beta",
		"project:*",
		"-project:*",
		"project:>b",
		"project:a..alz",
		"(project:alpha OR project:zeta)",
		"-(project:beta OR project:gamma)",
		"project:alpha project:beta",
		"project:al* -project:alpha",
		"direct:project:alpha",
		"direct:project:al*",
		"(project:alpha OR direct:project:beta)",
		"((project:al*) -project:beta)",
		"(project:alpha team:core)",
		"(project:alpha AND (team:core))",
		"((project:al* team:core) -project:beta)",
	} {
		query, err := Parse(own+" (team:core OR team:lab)", time.Now())
		if err != nil || query.Condition == nil {
			t.Fatalf("Parse(%s) = %+v, %v; want a condition", own, query, err)
		}
		for _, row := range rows {
			matched := query.Condition.MatchesWithout(pathcond.ConditionRow{Tags: row.tags, DirectTags: row.tags}, "project")
			if matched != row.want {
				t.Errorf("%s without project, row %v = %t, want %t", own, row.tags, matched, row.want)
			}
		}
	}

	// A condition that reads project and team is not project's alone.
	query, err := Parse("(project:alpha OR team:other) (team:core OR team:lab)", time.Now())
	if err != nil || query.Condition == nil {
		t.Fatalf("Parse = %+v, %v; want a condition", query, err)
	}
	if query.Condition.MatchesWithout(pathcond.ConditionRow{Tags: map[string]string{"project": "beta", "team": "core"}}, "project") {
		t.Error("a condition on project and team was left out of project's group")
	}
}

func TestConditionMatchesStringSetAttributes(t *testing.T) {
	row := pathcond.ConditionRow{
		Path: "runs/sample",
		Attributes: map[string]any{
			"formats":    []string{"bam", "fastq", "vcf"},
			"any_set":    []any{"geo-1", "geo-2"},
			"singleton":  []string{"only"},
			"num_str":    []string{"1.50", "137", "1e2", "true"},
			"score":      json.Number("1.5"),
			"hundred":    json.Number("100"),
			"zero":       json.Number("0"),
			"exit_code":  137.0,
			"flag":       true,
			"scalar_str": "1.50",
			"empty_str":  "",
		},
	}

	cases := []struct {
		query string
		want  bool
	}{
		// String set equality & quoted strings
		{`@formats:bam`, true},
		{`@formats:"fastq"`, true},
		{`@formats:cram`, false},
		{`@formats:cram,vcf`, true},
		{`@any_set:geo-2`, true},
		{`@singleton:only`, true},
		{`@singleton:"only"`, true},

		// Globs on string sets and scalar strings
		{`@formats:f*`, true},
		{`@formats:*sq`, false},
		{`@formats:*stq`, true},
		{`@any_set:geo-*`, true},
		{`@exit_code:13*`, false},

		// Unquoted numeric literals match normalized numbers OR exact literal string/member
		{`@score:1.50`, true},
		{`@score:1.5`, true},
		{`@score:"1.50"`, false},
		{`@scalar_str:1.50`, true},
		{`@scalar_str:1.5`, false},
		{`@num_str:1.50`, true},
		{`@num_str:1.5`, false},
		{`@hundred:1e2`, true},
		{`@hundred:100`, true},
		{`@num_str:1e2`, true},
		{`@num_str:100`, false},
		{`@num_str:137`, true},
		{`@num_str:"137"`, true},
		{`@exit_code:137`, true},
		{`@exit_code:"137"`, false},
		{`@zero:-0`, true},

		// Unquoted booleans match bool OR exact literal "true"/"false" scalar/member
		{`@flag:true`, true},
		{`@flag:"true"`, false},
		{`@num_str:true`, true},
		{`@num_str:"true"`, true},
		{`@num_str:false`, false},

		// Numeric ranges match numbers only, never string sets
		{`@score:>1`, true},
		{`@score:1..2`, true},
		{`@num_str:>1`, false},
		{`@num_str:100..200`, false},
		{`@formats:>0`, false},

		// Text comparisons match scalar strings and string-set members
		{`@formats:>u`, true},
		{`@formats:>"w"`, false},
		{`@formats:<="bam"`, true},
		{`@score:>="1"`, false},

		// Negation: path-level NOT EXISTS (true if missing OR no member matches)
		{`-@formats:cram`, true},
		{`-@formats:bam`, false},
		{`-@formats:f*`, false},
		{`-@formats:z*`, true},
		{`-@missing:bam`, true},
		{`-@missing:*`, true},
		{`-@formats:*`, false},
		{`-@num_str:137`, false},
		{`-@num_str:143`, true},
		{`-@empty_str:""`, false},
		{`@empty_str:""`, true},
	}

	for _, tc := range cases {
		query, err := Parse(tc.query, time.Now())
		if err != nil {
			t.Fatalf("Parse(%s): %v", tc.query, err)
		}
		if query.Condition == nil {
			t.Fatalf("Parse(%s): nil condition", tc.query)
		}
		if got := query.Condition.Matches(row); got != tc.want {
			t.Errorf("%s: Matches = %t, want %t", tc.query, got, tc.want)
		}
	}
}

func TestStringSetAtomicRanges(t *testing.T) {
	straddling := pathcond.ConditionRow{
		Path: "runs/straddle",
		Attributes: map[string]any{
			"k":       []string{"a", "z"},
			"k_any":   []any{"a", "z"},
			"n_str":   []string{"5"},
			"n_num":   json.Number("5"),
			"n_float": 5.0,
		},
	}
	containing := pathcond.ConditionRow{
		Path: "runs/contain",
		Attributes: map[string]any{
			"k":     []string{"a", "m", "z"},
			"k_any": []any{"a", "m", "z"},
		},
	}
	missing := pathcond.ConditionRow{
		Path:       "runs/missing",
		Attributes: map[string]any{},
	}

	cases := []struct {
		name  string
		query string
		row   pathcond.ConditionRow
		want  bool
	}{
		{"straddling set fails range", `@k:b..y`, straddling, false},
		{"straddling set passes negated range", `-@k:b..y`, straddling, true},
		{"straddling []any fails range", `@k_any:b..y`, straddling, false},
		{"straddling []any passes negated range", `-@k_any:b..y`, straddling, true},
		{"straddling set fails inverted range", `@k:z..a`, straddling, false},
		{"straddling set passes negated inverted range", `-@k:z..a`, straddling, true},
		{"straddling set matches inclusive lower bound", `@k:a..b`, straddling, true},
		{"straddling set matches inclusive upper bound", `@k:y..z`, straddling, true},
		{"containing set matches range", `@k:b..y`, containing, true},
		{"containing set fails negated range", `-@k:b..y`, containing, false},
		{"containing []any matches range", `@k_any:b..y`, containing, true},
		{"containing []any fails negated range", `-@k_any:b..y`, containing, false},
		{"containing set matches exact middle upper", `@k:b..m`, containing, true},
		{"containing set matches exact middle lower", `@k:m..y`, containing, true},
		{"missing key fails range", `@k:b..y`, missing, false},
		{"missing key passes negated range", `-@k:b..y`, missing, true},
		{"numeric range matches json.Number", `@n_num:1..10`, straddling, true},
		{"numeric range matches float64", `@n_float:1..10`, straddling, true},
		{"negated numeric range rejects matching number", `-@n_num:1..10`, straddling, false},
		{"numeric range never matches string set", `@n_str:1..10`, straddling, false},
		{"negated numeric range keeps string set", `-@n_str:1..10`, straddling, true},
		{"numeric inverted range fails", `@n_num:10..1`, straddling, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query, err := Parse(tc.query, time.Now())
			if err != nil {
				t.Fatalf("Parse(%s): %v", tc.query, err)
			}
			if query.Condition == nil {
				t.Fatalf("Parse(%s): nil condition", tc.query)
			}
			if got := query.Condition.Matches(tc.row); got != tc.want {
				t.Errorf("%s on %s: Matches = %t, want %t", tc.query, tc.row.Path, got, tc.want)
			}
		})
	}
}
