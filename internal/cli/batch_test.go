// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestPathFileBody checks the body register -f sends for FILE: only a
// path written as a JSON string is joined to the target's path, and any
// other value, items that are null or hold a null item included, is sent
// as written for the operation to refuse (cli.yaml, register -f). FILE is
// one JSON object, and a newline after it is not a second value.
func TestPathFileBody(t *testing.T) {
	parent := resolved{storage: apiv1.Storage{Kind: apiv1.StorageKindFilesystem}, path: "parent"}
	for _, tc := range []struct {
		name, input string
		at          resolved
		want        string
	}{
		{
			"paths joined",
			`{"items":[{"path":"child"},{"path":null,"description":"changed"},{"path":7},{"description":"no path"}]}`,
			parent,
			`{"items":[{"path":"parent/child"},{"path":null,"description":"changed"},{"path":7},{"description":"no path"}]}`,
		},
		{"null items", `{"items":null}`, resolved{}, `{"items":null}`},
		{"a null item", `{"items":[null]}`, resolved{}, `{"items":[null]}`},
		{"one object and a newline", "{\"items\":[{\"path\":\"child\"}]}\n", parent, `{"items":[{"path":"parent/child"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "paths.json")
			if err := os.WriteFile(name, []byte(tc.input), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := readPathFile(name, nil)
			if err != nil {
				t.Fatal(err)
			}
			body, err := file.body(tc.at, false, false, false)
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSON(t, string(body), tc.want) {
				t.Errorf("body %s, want %s", body, tc.want)
			}
		})
	}
}

// TestRegisterFileRefused checks that register -f refuses FILE when it is
// not one JSON object of UTF-8 text, or gives a member twice, as a mistake
// of the command line before any request: the text names FILE, or standard
// input, and the member; the JSON error carries the member in
// details.field, present and empty for an empty name
// (api/v1/spec/cli/errors.md, *The command line's own mistakes*).
func TestRegisterFileRefused(t *testing.T) {
	const notOne = "it is not one JSON object"
	for _, tc := range []struct {
		name, content string
		// file names FILE by a path rather than - for standard input.
		file bool
		// sentence follows FILE's name; details are the JSON error's.
		sentence, details string
	}{
		{"a closing bracket after the object", `{"items":[{"path":"child"}]}]`, false, notOne, `{}`},
		{"a closing brace after the object", `{"items":[{"path":"child"}]}}`, false, notOne, `{}`},
		{"a second object", `{"items":[{"path":"child"}]} {"items":[]}`, false, notOne, `{}`},
		{"not UTF-8", "{\"items\":[{\"path\":\"b\",\"description\":\"a\x9bb\"}]}", false, notOne, `{}`},
		{"a file not UTF-8", "{\"items\":[{\"path\":\"b\",\"description\":\"a\x9bb\"}]}", true, notOne, `{}`},
		{"an item's member twice", `{"items":[{"path":"first","path":"last"}]}`, false, "items[0].path is given twice", `{"field": "items[0].path"}`},
		{"a tag twice", `{"items":[{"path":"a"},{"path":"b","tags":{"team":"x","team":"y"}}]}`, false, "items[1].tags.team is given twice", `{"field": "items[1].tags.team"}`},
		{"items twice", `{"bogus":0,"items":[],"items":[]}`, false, "items is given twice", `{"field": "items"}`},
		{"the first of two repeats, path first", `{"items":[{"path":"a","path":"b","tags":{"t":"x","t":"y"}}]}`, false, "items[0].path is given twice", `{"field": "items[0].path"}`},
		{"the first of two repeats, tags first", `{"items":[{"tags":{"t":"x","t":"y"},"path":"a","path":"b"}]}`, false, "items[0].tags.t is given twice", `{"field": "items[0].tags.t"}`},
		{"an empty name twice", `{"":0,"":1,"items":[]}`, false, " is given twice", `{"field": ""}`},
		{"a name twice under an empty name", `{"":{"x":0,"x":1}}`, false, ".x is given twice", `{"field": ".x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			name, label, stdin := "-", "standard input", tc.content
			if tc.file {
				name = filepath.Join(t.TempDir(), "paths.json")
				if err := os.WriteFile(name, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
				label, stdin = name, ""
			}
			message := label + ": " + tc.sentence

			runAgainstInput(t, server, stdin, "register", "archive:", "-f", name, "-v").check(t, commandRun{
				stderr: "error: " + message + "\n  see: varve register --help\n",
				exit:   exitUsage,
			})

			got := runAgainstInput(t, server, stdin, "register", "archive:", "-f", name, "--dry-run", "-o", "json")
			want := `{"error": {"code": "INVALID_REQUEST", "message": ` + quoteJSON(t, message) + `, "details": ` + tc.details + `, "request_id": null}}`
			if got.exit != exitUsage || got.stdout != "" || !sameJSON(t, got.stderr, want) {
				t.Errorf("-o json: exit %d, stdout %q, stderr %s; want exit %d and %s", got.exit, got.stdout, got.stderr, exitUsage, want)
			}

			if len(stand.sent) != 0 {
				t.Errorf("sent %d requests, want none", len(stand.sent))
			}
		})
	}
}

// TestRegisterFileOutput checks what register -f prints of the batch the
// server answers, and the body it sends: a line per item, an invalid
// item's reason with a control character escaped; exit 1 where an item is
// not written; with -o tsv the registered rows alone; with -o json the
// answer. The note of a plain-HTTP endpoint follows the lines once where
// any item's first reading was live or failed, and never in JSON.
func TestRegisterFileOutput(t *testing.T) {
	const (
		id         = "bk_d6jc2u0fctc5g3p2m7hg"
		batchRoute = "POST /api/v1/storage/" + id + "/paths/batch"
		plainHTTP  = `{"id":"` + id + `","slug":"work","kind":"bucket","reader":"server","protocol":"s3","uri":"s3://work","options":{"endpoint_url":"http://minio.lab.example:9000"}}`
		note       = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n  endpoint: http://minio.lab.example:9000\n"
		live       = `{"path":"atlas","status":"created","result":{"refresh":{"outcome":"succeeded","source":"live"}}}`
		failed     = `{"path":"backup","status":"created","result":{"refresh":{"outcome":"failed","source":null}}}`
		skipped    = `{"path":"atlas","status":"created","result":{"refresh":{"outcome":"skipped","source":null}}}`
		inventory  = `{"path":"backup","status":"created","result":{"refresh":{"outcome":"succeeded","source":"inventory"}}}`
		unwritten  = `{"path":"other","status":"failed","result":null}`
		lines      = "created work:atlas\ncreated work:backup\nfailed work:other\n"
		manifest   = `{"items":[{"path":"atlas","refresh":true},{"path":"backup","refresh":true},{"path":"other","refresh":true}]}`
		// invalid is the answer the record gives for a path holding U+0000.
		invalid = `{"items":[{"error":{"code":"INVALID_PATH","details":{"path":"keyx\u0000y"},"message":"\"keyx\u0000y\" is not a valid path for this storage","request_id":null},"path":"keyx\u0000y","result":null,"status":"invalid"}],"storage_id":"` + id + `"}`
		nul     = `{"items": [{"path": "x\u0000y"}]}`
		tsvIn   = `{"items":[{"path":"first"},{"path":"missing"},{"path":"second"}]}`
	)
	tsvAnswer := `{"items":[` +
		`{"status":"created","result":{"registration":` + answeredPath("second") + `}},` +
		`{"status":"invalid","result":null},` +
		`{"status":"created","result":{"registration":` + answeredPath("first") + `}}]}`
	tsvRows := wantedPathRow("second") + wantedPathRow("first")
	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	batch := func(items ...string) string {
		body := `{"storage_id":"` + id + `","items":[`
		for i, item := range items {
			if i > 0 {
				body += ","
			}
			body += item
		}
		return body + `]}`
	}

	for _, tc := range []struct {
		name   string
		args   []string
		stdin  string
		answer string
		sent   string
		want   commandRun
		// asJSON compares standard output as JSON with answer.
		asJSON bool
	}{
		{"live and failed reads, one note", []string{"work:", "-f", file}, "", batch(live, failed, unwritten), manifest, commandRun{stdout: lines, stderr: note, exit: 1}, false},
		{"live read alone", []string{"work:", "-f", file}, "", batch(live, inventory, unwritten), manifest, commandRun{stdout: lines, stderr: note, exit: 1}, false},
		{"failed read alone", []string{"work:", "-f", file}, "", batch(skipped, failed, unwritten), manifest, commandRun{stdout: lines, stderr: note, exit: 1}, false},
		{"skipped and inventory reads", []string{"work:", "-f", file}, "", batch(skipped, inventory, unwritten), manifest, commandRun{stdout: lines, exit: 1}, false},
		{"JSON", []string{"work:", "-f", file, "-o", "json"}, "", batch(live, failed, unwritten), manifest, commandRun{exit: 1}, true},
		{"JSON of an accepted path, which is exact", []string{"work:", "-f", "-", "-o", "json", "--dry-run"}, `{"items":[{"path":"KEY:name@bucket"}]}`,
			batch(`{"path":"KEY:name@bucket","status":"created","result":null}`), `{"dry_run":true,"items":[{"path":"KEY:name@bucket"}]}`, commandRun{}, true},
		{"an invalid path escaped", []string{"s3://fixture-bucket/key", "-f", "-"}, nul, invalid, `{"items":[{"path":"keyx\u0000y"}]}`,
			commandRun{stdout: `invalid sample:keyx\u{0}y: "keyx\u{0}y" is not a valid path for this storage` + "\n", exit: 1}, false},
		{"an invalid path escaped, dry run", []string{"s3://fixture-bucket/key", "-f", "-", "--dry-run"}, nul, invalid, `{"dry_run":true,"items":[{"path":"keyx\u0000y"}]}`,
			commandRun{stdout: `invalid sample:keyx\u{0}y: "keyx\u{0}y" is not a valid path for this storage` + "\n", exit: 1}, false},
		{"TSV", []string{"archive:", "-f", "-", "-o", "tsv"}, tsvIn, tsvAnswer, tsvIn, commandRun{stdout: tsvPathHeader + tsvRows, exit: 1}, false},
		{"TSV without a header", []string{"archive:", "-f", "-", "-o", "tsv", "--no-header"}, tsvIn, tsvAnswer, tsvIn, commandRun{stdout: tsvRows, exit: 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := lsRedactRoutes(nil, nil)
			routes["GET /api/v1/storage/work"] = []standInAnswer{ok(plainHTTP)}
			routes["GET /api/v1/storage/archive"] = []standInAnswer{ok(standInArchive)}
			routes[batchRoute] = []standInAnswer{ok(tc.answer)}
			server, stand := serveRoutes(t, routes)

			got := runAgainstInput(t, server, tc.stdin, append([]string{"register"}, tc.args...)...)
			if tc.asJSON {
				if !sameJSON(t, got.stdout, tc.answer) {
					t.Errorf("stdout %s, want the answer %s", got.stdout, tc.answer)
				}
				got.stdout = ""
			}
			got.check(t, tc.want)

			sent := stand.writes()
			if len(sent) != 1 || !sameJSON(t, sent[0][len(batchRoute)+1:], tc.sent) {
				t.Errorf("sent %q, want one %s with %s", sent, batchRoute, tc.sent)
			}
		})
	}
}

// quoteJSON is s as a JSON string.
func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	quoted, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	return string(quoted)
}
