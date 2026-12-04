// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestStepsKeepTheConnection prints a step's command with the connection
// flags typed to the command that failed, so that it runs against the same
// record, and never the token the token file holds.
func TestStepsKeepTheConnection(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "two-record", "nearest_registered_path": null}`)},
	})
	tokenFile := filepath.Join(t.TempDir(), "my token")
	if err := os.WriteFile(tokenFile, []byte("a-secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, exit := runCommand(t, []string{"show", "archive:two-record", "--endpoint", server.URL, "--token-file", tokenFile, "--allow-http-host", "example.test"})
	quotedFile := "'" + tokenFile + "'"
	if runtime.GOOS == "windows" {
		quotedFile = `"` + tokenFile + `"`
	}
	want := "error: archive:two-record is not registered\n" +
		"  to register it: varve --endpoint " + server.URL + " --token-file " + quotedFile + " --allow-http-host example.test register archive:two-record\n"
	commandRun{stdout, stderr, exit}.check(t, commandRun{stderr: want, exit: 1})
	if strings.Contains(stderr, "a-secret-token") {
		t.Errorf("the token is printed: %q (sent %v)", stderr, stand.sent)
	}
}

// TestShellWord quotes a word as a shell reads it back exactly, and has no
// word for one that no command line here can carry.
func TestShellWord(t *testing.T) {
	for word, want := range map[string]string{
		"work:atlas/runs-42":    "work:atlas/runs-42",
		"work:my runs/42":       `'work:my runs/42'`,
		"it's":                  `'it'\''s'`,
		"":                      `''`,
		"second:line\nbreak":    `$'second:line\nbreak'`,
		`second:line\u{A}break`: `'second:line\u{A}break'`,
		"/tmp/a\xffb":           `$'/tmp/a\377b'`,
		"/tmp/\xff\nb":          `$'/tmp/\377\nb'`,
	} {
		if got, ok := typedWord(word, false); got != want || !ok {
			t.Errorf("typedWord(%q) = %s, %v, want %s", word, got, ok, want)
		}
	}
	for _, untyped := range []struct {
		word    string
		windows bool
	}{{"nul\x00here", false}, {"line\nbreak", true}, {"http://localhost:8080/$tenant", true}} {
		if got, ok := typedWord(untyped.word, untyped.windows); ok {
			t.Errorf("typedWord(%q, windows %v) = %s, want none", untyped.word, untyped.windows, got)
		}
	}
	if got := commandLine("varve unregister", "work:nul\x00here", "--force"); got != untypable {
		t.Errorf("commandLine of a word with U+0000 = %q, want %q", got, untypable)
	}
}

// TestWindowsRecoveryOperands checks the CLI contract's Windows command spelling.
func TestWindowsRecoveryOperands(t *testing.T) {
	for word, want := range map[string]string{
		"archive:a,b":  "archive:a,b",
		"@missing":     `"@missing"`,
		`C:\trailing\`: `C:\trailing\`,
	} {
		if got, ok := typedWord(word, true); got != want || !ok {
			t.Errorf("typedWord(%q, true) = %q, %v, want %q, true", word, got, ok, want)
		}
	}
	for _, word := range []string{`archive:folder space\`, "--%"} {
		if got, ok := typedWord(word, true); ok {
			t.Errorf("typedWord(%q, true) = %q, want none", word, got)
		}
	}
}

// TestDisplayWord prints a URI as api/v1/spec/cli/errors.md does: whole
// when its rest holds no @, ? or #, and otherwise only its scheme, its
// host and, when it holds no @, its path, then [redacted]; no host when
// its last @ follows its first /, ? or #.
func TestDisplayWord(t *testing.T) {
	for word, want := range map[string]string{
		"http://example.com/atlas":                  "http://example.com/atlas",
		"s3://bucket/key":                           "s3://bucket/key",
		"https://h/x?view=full":                     "https://h/x?view=full",
		"https://h/x?email=a@private.example":       "https://h/x?email=a@private.example",
		"https://h/x#to=a@private.example":          "https://h/x#to=a@private.example",
		"https://h/x?mail=a@PRIVATE":                "https://h/x?mail=a@PRIVATE",
		"https://h?to=a@example.com&token=PRIVATE":  "https://h?to=a@example.com&token=PRIVATE",
		"https://h#to=a@example.com&token=PRIVATE":  "https://h#to=a@example.com&token=PRIVATE",
		"https://h?to=a@b/c":                        "https://h?to=a@b/c",
		"ftp://h/x?to=a@b":                          "ftp://h/x?to=a@b",
		"https://u:p@h/x?view=full":                 "https://[redacted]@h/x?view=full",
		"https://u:p/w@h/a#frag":                    "https://u:p/w@h/a#frag",
		"https://u:p?x@h/a":                         "https://u:p?x@h/a",
		"https://u:p#x@h/a?sig=T":                   "https://u:p#x@h/a?sig=T",
		"https://u:p?x/y@h/a#frag":                  "https://u:p?x/y@h/a#frag",
		"https://u:p@h:8080?view=full":              "https://[redacted]@h:8080?view=full",
		"https://u:PRIVATE@h/x":                     "https://[redacted]@h/x",
		"HTTPS://u:p@h/x?view=full":                 "HTTPS://[redacted]@h/x?view=full",
		"http://name:pass@localhost/?token=EXAMPLE": "http://[redacted]@localhost/?token=EXAMPLE",
		"file://u:p@h/x?view=full":                  "file://[redacted]@h/x?view=full",
		"file://u:PRIVATE@h/x":                      "file://[redacted]@h/x",
		"s3://name:pass@bucket/x?view=full#frag":    "s3://[redacted]@bucket/x?view=full#frag",
		"s3://u:p@bucket/x?view=full":               "s3://[redacted]@bucket/x?view=full",
		"s3://u:p/w@b/k?q#f":                        "s3://u:p/w@b/k?q#f",
		"s3://name:PRIVATE/foo@bucket/key":          "s3://name:PRIVATE/foo@bucket/key",
		"s3://name:PASS/word@bucket/key":            "s3://name:PASS/word@bucket/key",
		"s3://u:PRIVATE@bucket":                     "s3://[redacted]@bucket",
		"s3://[red/private@bucket/key":              "s3://[red/private@bucket/key",
		"s3://bucket/key?view=full":                 "s3://bucket/key?view=full",
		"gs://my_bucket/key?view=full":              "gs://my_bucket/key?view=full",
		"https://[::1]:8443/x?sig=T":                "https://[::1]:8443/x?sig=T",
		"https://[fe80::1%25eth0]/x?sig=T":          "https://[fe80::1%25eth0]/x?sig=T",
		"https://u:p@[fe80::1%25eth0]/x":            "https://[redacted]@[fe80::1%25eth0]/x",
	} {
		if got := displayWord(word); got != want {
			t.Errorf("displayWord(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestUnknownSchemeRedacted prints an unsupported URI as displayWord
// does, in text and in JSON.
func TestUnknownSchemeRedacted(t *testing.T) {
	for typed, want := range map[string]string{
		"https://u:p@h/x?view=full":                "https://[redacted]@h/x?view=full",
		"https://h/x?email=a@private.example":      "https://h/x?email=a@private.example",
		"https://h/x#to=a@private.example":         "https://h/x#to=a@private.example",
		"https://h/x?mail=a@PRIVATE":               "https://h/x?mail=a@PRIVATE",
		"https://u:p?x@h/a":                        "https://u:p?x@h/a",
		"https://u:p@h:8080?view=full":             "https://[redacted]@h:8080?view=full",
		"https://h?to=a@example.com&token=PRIVATE": "https://h?to=a@example.com&token=PRIVATE",
		"https://h#to=a@example.com&token=PRIVATE": "https://h#to=a@example.com&token=PRIVATE",
		"https://h/x?view=full":                    "https://h/x?view=full",
		"http://example.com/atlas":                 "http://example.com/atlas",
	} {
		_, stderr, exit := runCommand(t, []string{"ls", typed})
		if line := "error: " + want + " has a scheme Varve does not read\n"; !strings.HasPrefix(stderr, line) || exit != 2 {
			t.Errorf("ls %s: exit %d, stderr %q, want it to begin %q", typed, exit, stderr, line)
		}
		_, stderr, _ = runCommand(t, []string{"ls", typed, "-o", "json"})
		if !strings.Contains(stderr, `"message": "`+strings.ReplaceAll(want, "&", `\u0026`)+` has a scheme Varve does not read"`) || containsSecret(stderr) {
			t.Errorf("ls %s -o json: %s", typed, stderr)
		}
	}
}

// containsSecret reports whether output holds a part of a URI typed in
// these tests that is printed [redacted].
func containsSecret(output string) bool {
	for _, secret := range []string{"u:p@", "name:pass@"} {
		if strings.Contains(strings.ReplaceAll(output, "[redacted]", ""), secret) {
			return true
		}
	}

	return false
}

// TestOperandURIRedacted prints a URI typed where another operand was
// asked for, or that names no Bucket, as displayWord does, its scheme in
// any case, in text and in JSON; the step or the URI that adds the Bucket
// is left out when it would hold a byte not printed as typed, and kept
// when only the key's query was redacted.
func TestOperandURIRedacted(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items": [], "total": 0, "next_cursor": null}`)},
	})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "file://u:p@h/x?view=full"}, `"file://[redacted]@h/x?view=full" is not a TARGET: a file:// URI names an absolute path, file:///…`},
		{[]string{"ls", "HTTPS://u:p@h/x?view=full"}, `"HTTPS://[redacted]@h/x?view=full" is not a TARGET`},
		{[]string{"storage", "show", "https://u:p@h/x?view=full"}, `"https://[redacted]@h/x?view=full" is not a STORAGE`},
		{[]string{"show", "s3://u:p@bucket/x?view=full#frag", "--endpoint", server.URL}, `s3://[redacted]@bucket/x?view=full#frag names no Bucket of this record`},
		{[]string{"show", "s3://[red/private@bucket/key", "--endpoint", server.URL}, `s3://[red/private@bucket/key names no Bucket of this record`},
		{[]string{"storage", "add", "s3://u:p@bucket"}, `"s3://[redacted]@bucket" is not a Bucket URI`},
		{[]string{"storage", "add", "s3://u:p@bucket/key", "--s3-region", "us-east-1"}, `"s3://[redacted]@bucket/key" is not a Bucket URI`},
		{[]string{"storage", "add", "s3://[red/private@bucket/key", "--s3-region", "us-east-1"}, `s3://[red/private@bucket/key names a key; a Bucket is added by s3://[red`},
		{[]string{"storage", "add", "file://u:p@h/x?view=full"}, `"file://[redacted]@h/x?view=full" is not a PATH: a file:// URI names an absolute path, file:///…`},
		{[]string{"inventory", "show", "https://u:p@h/x?view=full"}, `"https://[redacted]@h/x?view=full" is not an INVENTORY (inv_…)`},
		{[]string{"inventory", "show", "https://h?to=a@example.com&token=PRIVATE"}, `"https://h?to=a@example.com&token=PRIVATE" is not an INVENTORY (inv_…)`},
		{[]string{"inventory", "show", "https://h#to=a@example.com&token=PRIVATE"}, `"https://h#to=a@example.com&token=PRIVATE" is not an INVENTORY (inv_…)`},
	} {
		_, stderr, _ := runCommand(t, c.args)
		if !strings.HasPrefix(stderr, "error: "+c.want+"\n") || containsSecret(stderr) {
			t.Errorf("%q: stderr %q, want it to begin %q and hold no secret", c.args, stderr, "error: "+c.want)
		}
		_, stderr, _ = runCommand(t, append(c.args, "-o", "json"))
		quoted, _ := json.Marshal(c.want)
		if !strings.Contains(stderr, `"message": `+string(quoted)) || containsSecret(stderr) {
			t.Errorf("%q -o json: %s", c.args, stderr)
		}
	}

	bucketOperand := "'s3://[red'"
	if runtime.GOOS == "windows" {
		bucketOperand = `"s3://[red"`
	}
	for typed, want := range map[string]string{
		"s3://u:p@bucket/x": "error: s3://[redacted]@bucket/x names no Bucket of this record\n",
		"s3://u:PRIVATE/p@bucket/x": "error: s3://u:PRIVATE/p@bucket/x names no Bucket of this record\n" +
			"  to add it: varve --endpoint " + server.URL + " storage add s3://u:PRIVATE --s3-region REGION\n",
		"s3://[red/private@bucket/key": "error: s3://[red/private@bucket/key names no Bucket of this record\n" +
			"  to add it: varve --endpoint " + server.URL + " storage add " + bucketOperand + " --s3-region REGION\n",
		"s3://bucket/x?view=full": "error: s3://bucket/x?view=full names no Bucket of this record\n" +
			"  to add it: varve --endpoint " + server.URL + " storage add s3://bucket --s3-region REGION\n",
	} {
		_, stderr, _ := runCommand(t, []string{"show", typed, "--endpoint", server.URL})
		if stderr != want {
			t.Errorf("show %s: stderr %q, want %q", typed, stderr, want)
		}
	}
}

// TestStorageAddRefusesBucketURIUserinfo refuses, as a mistake of the
// command line and before any request, a Bucket URI whose bucket holds a
// user and a password, with a key after it or without, and prints neither
// on any stream (api/v1/spec/cli/errors.md).
func TestStorageAddRefusesBucketURIUserinfo(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for _, c := range []struct {
		uri, shown string
	}{
		{"s3://u:SECRET@bucket", `"s3://[redacted]@bucket"`},
		{"s3://u:SECRET@bucket/key", `"s3://[redacted]@bucket/key"`},
	} {
		args := []string{"storage", "add", c.uri, "--s3-region", "us-east-1"}
		message := c.shown + " is not a Bucket URI"

		got := runAgainst(t, server, args...)
		want := "error: " + message + "\n  see: varve storage add --help\n"
		if got.exit != exitUsage || got.stdout != "" || got.stderr != want {
			t.Errorf("%s: got %+v; want exit 2, no stdout, stderr %q", c.uri, got, want)
		}

		gotJSON := runAgainst(t, server, append(args, "-o", "json")...)
		wantJSON := `{"error": {"code": "INVALID_REQUEST", "message": ` + strconv.Quote(message) + `, "details": {}, "request_id": null}}`
		if gotJSON.exit != exitUsage || gotJSON.stdout != "" || !sameJSON(t, gotJSON.stderr, wantJSON) {
			t.Errorf("%s -o json: got %+v; want exit 2, no stdout, stderr %s", c.uri, gotJSON, wantJSON)
		}

		for _, run := range []commandRun{got, gotJSON} {
			if strings.Contains(run.stdout+run.stderr, "SECRET") {
				t.Errorf("%s: printed the password: %+v", c.uri, run)
			}
		}
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %d requests, want none", len(stand.sent))
	}
}

// TestStepsLeaveOutAnAllowedURL repeats an --allow-http-host in a step
// only when it is a host, as the flag documents, and never a URL with a
// password or a token in it.
func TestStepsLeaveOutAnAllowedURL(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "two-record", "nearest_registered_path": null}`)},
	})

	_, stderr, _ := runCommand(t, []string{"show", "archive:two-record", "--endpoint", server.URL,
		"--allow-http-host", "http://name:pass@localhost/?token=EXAMPLE", "--allow-http-host", "example.test:8080",
		"--allow-http-host", "fe80::1%eth0?token=EXAMPLE", "--allow-http-host", "[fe80::1%eth0?token=EXAMPLE]:80",
		"--allow-http-host", "fe80::1%eth0.2"})
	want := "error: archive:two-record is not registered\n" +
		"  to register it: varve --endpoint " + server.URL + " --allow-http-host example.test:8080 --allow-http-host fe80::1%eth0.2 register archive:two-record\n"
	if stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}
