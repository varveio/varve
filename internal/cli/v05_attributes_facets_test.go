// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAttrFlagsStringSetsAndSetOps(t *testing.T) {
	const (
		registerRoute = "POST /api/v1/storage/" + receiptStorage + "/paths"
		editRoute     = "PATCH /api/v1/storage/" + receiptStorage + "/path"
	)

	// Register body: single scalar, literal comma scalar, repeated string set, JSON string array.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"single scalar", []string{"--attr", "format=bam"}, `{"attributes":{"format":"bam"},"path":"runs"}`},
		{"literal comma scalar", []string{"--attr", "format=a,b"}, `{"attributes":{"format":"a,b"},"path":"runs"}`},
		{"repeated attr builds sorted unique array", []string{"--attr", "format=fastq", "--attr", "format=bam", "--attr", "format=bam"}, `{"attributes":{"format":["bam","fastq"]},"path":"runs"}`},
		{"attr-json string array", []string{"--attr-json", `format=["fastq","bam"]`}, `{"attributes":{"format":["fastq","bam"]},"path":"runs"}`},
	} {
		t.Run("register/"+tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				registerRoute:              {standInAnswer{http.StatusCreated, `{"created":true,"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`}},
			})
			got := runAgainst(t, server, append([]string{"register", "work:runs", "-o", "json"}, tc.args...)...)
			if got.exit != exitDone {
				t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
			}
			var sent string
			for _, req := range stand.sent {
				if req.route == registerRoute {
					sent = req.body
				}
			}
			if sent != tc.want {
				t.Errorf("body = %s, want %s", sent, tc.want)
			}
		})
	}

	// Edit body: --add-attr, --remove-attr KEY vs KEY=VALUE, --attr-json k=[].
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"add-attr", []string{"--add-attr", "format=vcf", "--add-attr", "format=cram"}, `{"add_attributes":{"format":["vcf","cram"]}}`},
		{"remove-attr key", []string{"--remove-attr", "stage"}, `{"attributes":{"stage":null}}`},
		{"remove-attr member", []string{"--remove-attr", "format=bam", "--remove-attr", "format=vcf"}, `{"remove_attribute_values":{"format":["bam","vcf"]}}`},
		{"attr-json empty array deletes", []string{"--attr-json", `format=[]`}, `{"attributes":{"format":[]}}`},
		{"mixed different keys", []string{"--attr", "a=1", "--add-attr", "b=x", "--remove-attr", "c", "--remove-attr", "d=y"}, `{"add_attributes":{"b":["x"]},"attributes":{"a":"1","c":null},"remove_attribute_values":{"d":["y"]}}`},
	} {
		t.Run("edit/"+tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				editRoute:                  {ok(`{"created":false,"changed":true,"registration":` + receiptPath + `,"refresh":{"outcome":"skipped"}}`)},
			})
			got := runAgainst(t, server, append([]string{"edit", "work:runs", "-o", "json"}, tc.args...)...)
			if got.exit != exitDone {
				t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
			}
			var sent string
			for _, req := range stand.sent {
				if req.route == editRoute {
					sent = req.body
				}
			}
			if sent != tc.want {
				t.Errorf("body = %s, want %s", sent, tc.want)
			}
		})
	}

	// Mutual exclusion and invalid JSON forms must fail with exit 2 and 0 requests.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"attr and attr-json same key", []string{"edit", "work:runs", "--attr", "k=a", "--attr-json", "k=7"}},
		{"attr and add-attr same key", []string{"edit", "work:runs", "--attr", "k=a", "--add-attr", "k=b"}},
		{"attr-json and add-attr same key", []string{"edit", "work:runs", "--attr-json", "k=7", "--add-attr", "k=b"}},
		{"attr and remove-attr key", []string{"edit", "work:runs", "--attr", "k=a", "--remove-attr", "k"}},
		{"attr and remove-attr member", []string{"edit", "work:runs", "--attr", "k=a", "--remove-attr", "k=a"}},
		{"attr-json and remove-attr member", []string{"edit", "work:runs", "--attr-json", "k=7", "--remove-attr", "k=7"}},
		{"add-attr and remove-attr key", []string{"edit", "work:runs", "--add-attr", "k=a", "--remove-attr", "k"}},
		{"add-attr and remove-attr member", []string{"edit", "work:runs", "--add-attr", "k=a", "--remove-attr", "k=a"}},
		{"remove-attr key and member same key", []string{"edit", "work:runs", "--remove-attr", "k", "--remove-attr", "k=a"}},
		{"attr-json non-string array", []string{"edit", "work:runs", "--attr-json", "k=[1,2]"}},
		{"attr-json nested array", []string{"edit", "work:runs", "--attr-json", `k=[["a"]]`}},
		{"attr-json object", []string{"edit", "work:runs", "--attr-json", `k={"a":1}`}},
		{"attr-json null", []string{"edit", "work:runs", "--attr-json", "k=null"}},
	} {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			got := runAgainst(t, server, tc.args...)
			if got.exit != exitUsage || len(stand.sent) != 0 {
				t.Errorf("exit %d, %d requests, stderr %q; want exit 2 and 0 requests", got.exit, len(stand.sent), got.stderr)
			}
		})
	}
}

func TestStorageContainerAttributesCLI(t *testing.T) {
	const archive = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-archive","live_listing":true,"inventory_retention":"two","anonymous":false,"reader":"server","tags":{},"attributes":{"formats":["bam","fastq"],"publisher":"nf-core"},"options":{"region":"us-east-1"},"created_at":"2026-11-19T11:41:37Z","updated_at":"2026-11-19T11:41:37Z"}`

	t.Run("storage add sends container attributes", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/storage": {standInAnswer{http.StatusCreated, `{"created":true,"storage":` + archive + `}`}},
		})
		got := runAgainst(t, server, "storage", "add", "s3://example-archive", "--s3-region", "us-east-1",
			"--attr", "publisher=nf-core", "--attr", "formats=fastq", "--attr", "formats=bam", "--attr-json", "version=2", "-o", "json")
		if got.exit != exitDone || len(stand.sent) != 1 {
			t.Fatalf("exit %d, %d requests, stderr %q", got.exit, len(stand.sent), got.stderr)
		}
		var body struct {
			Attributes map[string]any `json:"attributes"`
		}
		if err := json.Unmarshal([]byte(stand.sent[0].body), &body); err != nil {
			t.Fatal(err)
		}
		if body.Attributes["publisher"] != "nf-core" || body.Attributes["version"] != float64(2) {
			t.Errorf("attributes = %#v", body.Attributes)
		}
		formats, _ := body.Attributes["formats"].([]any)
		if len(formats) != 2 || formats[0] != "bam" || formats[1] != "fastq" {
			t.Errorf("formats = %#v, want [bam fastq]", body.Attributes["formats"])
		}
	})

	t.Run("storage edit sends container attribute patch", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"PATCH /api/v1/storage/archive": {ok(archive)},
		})
		got := runAgainst(t, server, "storage", "edit", "archive",
			"--attr", "publisher=example-org", "--add-attr", "formats=vcf", "--remove-attr", "old=x", "--remove-attr", "obsolete", "-o", "json")
		if got.exit != exitDone || len(stand.sent) != 1 {
			t.Fatalf("exit %d, %d requests, stderr %q", got.exit, len(stand.sent), got.stderr)
		}
		want := `{"add_attributes":{"formats":["vcf"]},"attributes":{"obsolete":null,"publisher":"example-org"},"remove_attribute_values":{"old":["x"]}}`
		if stand.sent[0].body != want {
			t.Errorf("body = %s, want %s", stand.sent[0].body, want)
		}
	})

	t.Run("storage show displays container attributes", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive": {ok(archive)},
		})
		got := runAgainst(t, server, "storage", "show", "archive")
		if got.exit != exitDone {
			t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
		}
		if !strings.Contains(got.stdout, "Attributes:") || !strings.Contains(got.stdout, `formats=["bam","fastq"]`) || !strings.Contains(got.stdout, "publisher=nf-core") {
			t.Errorf("storage show stdout missing attributes:\n%s", got.stdout)
		}
	})
}

func TestFindFacetsCLI(t *testing.T) {
	const answer = `{"items":[],"total":3,"omitted_automatic_count":0,"next_cursor":null,"groups":{},"facets":[` +
		`{"key":"format","buckets":[{"value":"bam","path_count":2},{"value":"fastq","path_count":2}],"truncated":true},` +
		`{"key":"code","buckets":[{"value":137,"path_count":2},{"value":"137","path_count":1}],"truncated":false},` +
		`{"key":"flag","buckets":[{"value":"true","path_count":1},{"value":true,"path_count":1}],"truncated":false}]}`

	t.Run("table strips @ and prints quoted strings, unquoted numbers/booleans, and truncation note", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			"POST /api/v1/paths/query": {ok(answer)},
		})
		got := runAgainst(t, server, "find", "work:", "--facet", "@format", "--facet", "@code", "--facet", "@flag", "--facet-limit", "2")
		if got.exit != exitDone {
			t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
		}
		var queryBody string
		for _, req := range stand.sent {
			if req.route == "POST /api/v1/paths/query" {
				queryBody = req.body
			}
		}
		for _, want := range []string{`"include":["facets"]`, `"facets":["format","code","flag"]`, `"facet_limit":2`} {
			if !strings.Contains(queryBody, want) {
				t.Errorf("query = %s, want %s", queryBody, want)
			}
		}
		wantStdout := "KEY     VALUE    PATHS\nformat  \"bam\"        2\nformat  \"fastq\"      2\ncode    137          2\ncode    \"137\"        1\nflag    \"true\"       1\nflag    true         1\n"
		if got.stdout != wantStdout {
			t.Errorf("stdout =\n%s\nwant:\n%s", got.stdout, wantStdout)
		}
		if !strings.Contains(got.stderr, "note: 2 values of format shown; more exist") {
			t.Errorf("stderr = %q, want truncation note", got.stderr)
		}
	})

	t.Run("tsv prints key type value path_count", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			"POST /api/v1/paths/query": {ok(answer)},
		})
		got := runAgainst(t, server, "find", "work:", "--facet", "@format", "--facet", "@code", "--facet", "@flag", "-o", "tsv")
		if got.exit != exitDone {
			t.Fatalf("exit %d, stderr %q", got.exit, got.stderr)
		}
		want := "key\ttype\tvalue\tpath_count\nformat\tstring\tbam\t2\nformat\tstring\tfastq\t2\ncode\tnumber\t137\t2\ncode\tstring\t137\t1\nflag\tstring\ttrue\t1\nflag\tboolean\ttrue\t1\n"
		if got.stdout != want {
			t.Errorf("tsv stdout =\n%s\nwant:\n%s", got.stdout, want)
		}
	})

	t.Run("json prints raw answer without notes", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			"POST /api/v1/paths/query": {ok(answer)},
		})
		got := runAgainst(t, server, "find", "work:", "--facet", "@format", "-o", "json")
		if got.exit != exitDone || got.stderr != "" || !strings.Contains(got.stdout, `"facets"`) {
			t.Fatalf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
	})

	const (
		noValues = `{"items":[],"total":3,"omitted_automatic_count":0,"next_cursor":null,"groups":{},"facets":[{"key":"env","buckets":[],"truncated":false}]}`
		nothing  = `{"items":[],"total":0,"omitted_automatic_count":0,"next_cursor":null,"groups":{},"facets":[{"key":"env","buckets":[],"truncated":false}]}`
		envTag   = `{"items":[],"total":3,"omitted_automatic_count":0,"next_cursor":null,"groups":{"env":{"values":[{"value":null,"path_count":2},{"value":"prod","path_count":1}],"total_values":2}}}`
		noTag    = `{"items":[],"total":3,"omitted_automatic_count":0,"next_cursor":null,"groups":{"env":{"values":[{"value":null,"path_count":3}],"total_values":1}}}`
	)
	for _, tc := range []struct {
		name    string
		args    []string
		answers []standInAnswer
		stdout  string
		stderr  string
	}{
		{"a tag key", nil, []standInAnswer{ok(noValues), ok(envTag)}, "", "note: no matching path has the attribute \"env\", which is a tag key\n  to count its values: varve find --group-by env\n"},
		{"a tag key, and a tag that may hold a credential", []string{"--tag", "k=KEY:SECRET@bucket"}, []standInAnswer{ok(noValues), ok(envTag)}, "", "note: no matching path has the attribute \"env\", which is a tag key\n"},
		{"a tag key, and a query, which prints as typed", []string{"-q", `size:>1 "KEY:name@bucket"`}, []standInAnswer{ok(noValues), ok(envTag)}, "", "note: no matching path has the attribute \"env\", which is a tag key\n  to count its values: varve find --query 'size:>1 \"KEY:name@bucket\"' --group-by env\n"},
		{"a tag key, and a tag whose value is a target", []string{"--tag", "ref=archive:report@v2"}, []standInAnswer{ok(noValues), ok(envTag)}, "", "note: no matching path has the attribute \"env\", which is a tag key\n  to count its values: varve find --tag ref=archive:report@v2 --group-by env\n"},
		{"a key of no path", nil, []standInAnswer{ok(noValues), ok(noTag)}, "", "note: no matching path has the attribute \"env\"\n"},
		{"no path", nil, []standInAnswer{ok(nothing)}, "", "note: no registered paths match\n"},
		{"no path has it, as TSV", []string{"-o", "tsv"}, []standInAnswer{ok(noValues)}, "key\ttype\tvalue\tpath_count\n", ""},
	} {
		t.Run("without a value/"+tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{"POST /api/v1/paths/query": tc.answers})
			got := runAgainst(t, server, append([]string{"find", "--facet", "@env"}, tc.args...)...)
			if want := (commandRun{stdout: tc.stdout, stderr: tc.stderr}); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if len(stand.sent) != len(tc.answers) {
				t.Errorf("%d requests, want %d", len(stand.sent), len(tc.answers))
			}
		})
	}

	for _, tc := range []struct {
		name    string
		command []string
		args    []string
	}{
		{"a target", []string{"work:", "--group-by", "env"}, []string{"find", "work:", "--facet", "@env"}},
		{"the flags that match paths, and no other", []string{"work:", "--include-automatic", "--min-size", "1KiB", "--tag", "a=b", "--tag", "c=d e", "--query", "size:>1", "--group-by", "env"},
			[]string{"find", "work:", "--facet", "@env", "--facet-limit", "5", "--tag", "a=b", "--tag", "c=d e", "--min-size", "1KiB", "--include-automatic", "-q", "size:>1", "--no-header"}},
		{"a search of plain words", []string{"work:", "--query", "lab runs", "--group-by", "env"}, []string{"search", "lab", "runs", "--in", "work:", "--facet", "@env"}},
		{"a search", []string{"work:", "--query", `lab "OR" runs7 size:>1`, "--group-by", "env"}, []string{"search", "lab", "OR", "runs7", "--in", "work:", "-q", "size:>1", "--facet", "@env"}},
	} {
		t.Run("a tag key counted over the same paths/"+tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"POST /api/v1/paths/query": {ok(noValues), ok(envTag)},
			})
			want := "note: no matching path has the attribute \"env\", which is a tag key\n  to count its values: " + thisHost().commandLine("varve find", tc.command...) + "\n"
			if got := runAgainst(t, server, tc.args...); got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
		})
	}

	t.Run("a bare key names a tag", func(t *testing.T) {
		for _, tc := range []struct {
			args   []string
			stderr string
		}{
			{[]string{"find", "work:", "--facet", "env", "--facet", "@format", "--tag", "a=b"}, "error: --facet needs @KEY, got \"env\"\n" +
				"  to count the values of an attribute: " + thisHost().commandLine("--facet", "@env") + "\n" +
				"  to count the values of a tag: varve find work: --tag a=b --group-by env\n" +
				"  see: varve find --help\n"},
			{[]string{"search", "lab", "--in", "work:", "--facet", "env"}, "error: --facet needs @KEY, got \"env\"\n" +
				"  to count the values of an attribute: " + thisHost().commandLine("--facet", "@env") + "\n" +
				"  to count the values of a tag: varve find work: --query lab --group-by env\n" +
				"  see: varve search --help\n"},
			{[]string{"find", "--facet", "@"}, "error: --facet needs @KEY, got \"@\"\n  see: varve find --help\n"},
			{[]string{"find", "--facet", "Env"}, "error: --facet needs @KEY, got \"Env\"\n  see: varve find --help\n"},
		} {
			server, stand := serveRoutes(t, nil)
			got := runAgainst(t, server, tc.args...)
			if want := (commandRun{stderr: tc.stderr, exit: exitUsage}); got != want || len(stand.sent) != 0 {
				t.Errorf("%v: got %+v and %d requests, want %+v and none", tc.args, got, len(stand.sent), want)
			}
		}
	})

	t.Run("flag exclusions", func(t *testing.T) {
		for _, args := range [][]string{
			{"find", "--facet", "@format", "--group-by", "team"},
			{"find", "--facet", "@format", "--limit", "5"},
			{"find", "--facet", "@format", "--all"},
			{"find", "--facet", "@format", "--sort", "size"},
			{"find", "--facet-limit", "5"},
		} {
			server, stand := serveRoutes(t, nil)
			got := runAgainst(t, server, args...)
			if got.exit != exitUsage || len(stand.sent) != 0 {
				t.Errorf("%v: exit %d, %d requests; want exit 2 and 0 requests", args, got.exit, len(stand.sent))
			}
		}
	})
}

func TestFindZeroMatchTagAsAttributeHint(t *testing.T) {
	const (
		empty    = `{"items":[],"total":0,"omitted_automatic_count":0,"next_cursor":null,"groups":{}}`
		attrKeys = `{"items":[],"total":2,"omitted_automatic_count":0,"next_cursor":null,"groups":{},"attribute_keys":[{"key":"format","path_count":2,"number_count":0,"string_count":1,"array_count":1,"min":null,"max":null}]}`
	)

	t.Run("emits warning in table mode when tag filter matches attribute key", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			"POST /api/v1/paths/query": {ok(empty), ok(attrKeys)},
		})
		got := runAgainst(t, server, "find", "work:", "--tag", "format=bam")
		if got.exit != exitDone || got.stdout != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
		}
		wantWarning := `warning: "format" is an attribute key, not a tag; filter attributes with @format`
		if !strings.Contains(got.stderr, wantWarning) {
			t.Errorf("stderr = %q, want %q", got.stderr, wantWarning)
		}
	})

	t.Run("omitted in json and tsv without extra request", func(t *testing.T) {
		for _, format := range []string{"json", "tsv"} {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"POST /api/v1/paths/query": {ok(empty), ok(attrKeys)},
			})
			got := runAgainst(t, server, "find", "work:", "--tag", "format=bam", "-o", format)
			if got.exit != exitDone || got.stderr != "" {
				t.Errorf("%s: exit %d, stderr %q", format, got.exit, got.stderr)
			}
			var queries int
			for _, req := range stand.sent {
				if req.route == "POST /api/v1/paths/query" {
					queries++
				}
			}
			if queries != 1 {
				t.Errorf("%s: sent %d path queries, want 1", format, queries)
			}
		}
	})
}

func TestAttributeTextFormatting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"scalar string", "a,b", "a,b"},
		{"string slice", []string{"bam", "fastq"}, `["bam","fastq"]`},
		{"singleton string slice", []string{"bam"}, `["bam"]`},
		{"any slice from json", []any{"bam", "fastq"}, `["bam","fastq"]`},
		{"float64", 1.5, "1.5"},
		{"json.Number", json.Number("137"), "137"},
		{"bool", true, "true"},
		{"nil", nil, "null"},
	} {
		if got := attributeText(tc.value); got != tc.want {
			t.Errorf("%s: attributeText(%#v) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}
