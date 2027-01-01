// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// TestNoOutputPrintsACredential types a made-up credential in each place a word, a
// flag's value or a setting is read, and checks what the command prints: the text
// exactly, and that neither stream holds the credential in text or JSON, with
// --verbose or without (api/v1/spec/cli/errors.md). The stand-in server repeats
// the word it was sent, as a server does.
func TestNoOutputPrintsACredential(t *testing.T) {
	const (
		secret = "zQ9sEcReT"
		pair   = "KEY:" + secret + "@bkt"
		token  = "vercel_blob_rw_x1_" + secret
		// closed is an endpoint that nothing may reach: a row that names it
		// ends before the command connects.
		closed = "https://192.0.2.1"

		endpointForms = "  URL: http://HOST:PORT, https://HOST or https://HOST:PORT, unix:///PATH, or on Windows npipe:///NAME\n"
		tokenBelongs  = "  to give a Vercel Blob store's token: set BLOB_READ_WRITE_TOKEN in the environment\n"
		facet         = "error: --facet needs @KEY, got \"env\"\n  to count the values of an attribute: --facet @env\n"
		dotDot        = "error: [redacted]@bkt/../x has a .. after a symbolic link, or after a name that could not be checked for one\n" +
			"  to name the folder you mean: type its path without ..\n"
		listingTakes = " for report format listing, which takes duckdb, listed_at, mode, partial or source_uri\n  see: varve inventory import --help\n"
		noPaths      = "note: no registered paths match\n"
	)
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("NO_COLOR", "1")

	dir := testtemp.ResolvedDir(t)
	t.Chdir(dir)
	if runtime.GOOS != "windows" {
		testtemp.Symlink(t, t.TempDir(), filepath.Join(dir, pair))
	}
	batch := func(name, path string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(`{"items": [{"path": "`+path+`", "tags": {"a": "b"}}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	invalidPath := func(path string) standInAnswer {
		return ok(`{"storage_id": "` + fixtureFilesystemID + `", "atomic": true, "dry_run": true, "items": [{"path": "` + path + `", "status": "invalid", "result": null, ` +
			`"error": {"code": "INVALID_PATH", "message": "\"` + path + `\" is not a valid path", "details": {"path": "` + path + `"}, "request_id": null}}]}`)
	}
	refusedText := standInAnswer{http.StatusBadRequest, `{"error": {"code": "INVALID_REQUEST", "message": "\"-dana:x@y\" or \"Dana:x@y\" is refused", "details": {"field": "filter.query"}, "request_id": null}}`}
	noStorage := refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "`+token+`"}`)
	runners := clientRunners
	runners.Serve = func(_ context.Context, options ServeOptions) error {
		_, port, _ := strings.Cut(options.Listen, ":")
		return &UsageError{fmt.Errorf("listen port %q must be a number from 0 to 65535", port)}
	}
	empty := ok(`{"items": [], "total": 0, "next_cursor": null}`)

	for _, c := range []struct {
		name string
		env  map[string]string
		args []string
		// posix marks a row that needs a name Windows does not allow.
		posix bool
		// routes are answers beside those of filesystemRoutes.
		routes map[string]standInAnswer
		want   commandRun
	}{
		{name: "user information of an endpoint, in a step", args: []string{"--endpoint", "https://u:" + secret + "@host", "find", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  see: varve find --help\n"}},
		{name: "endpoint that is not UTF-8", args: []string{"--endpoint", "https://host/?token=" + secret + "\xff", "status"},
			want: commandRun{exit: 2, stderr: "error: --endpoint needs URL, got \"https://host/[redacted]\"\n  see: varve status --help\n"}},
		{name: "query of an endpoint, in a step", args: []string{"--endpoint", closed + "/?token=" + secret, "find", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  see: varve find --help\n"}},
		{name: "token typed as its file, in a step", args: []string{"--endpoint", closed, "--token-file", secret, "find", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  see: varve find --help\n"}},
		{name: "allowed host that admits nothing, in a step", args: []string{"--endpoint", closed, "--allow-http-host", secret, "find", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  to count the values of a tag: varve --endpoint " + closed + " find --group-by env\n  see: varve find --help\n"}},
		{name: "value of a tag, in a step", args: []string{"find", "--tag", "k=" + pair, "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  see: varve find --help\n"}},

		{name: "token for a socket, which takes none, in a step", args: []string{"--endpoint", "unix:///run/varve.sock", "--token-file", secret, "find", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  to count the values of a tag: varve --endpoint unix:///run/varve.sock find --group-by env\n  see: varve find --help\n"}},
		{name: "value of a tag with nothing to hide", args: []string{"find", "--tag", "k=AB:@", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  to count the values of a tag: varve find --tag k=AB:@ --group-by env\n  see: varve find --help\n"}},
		{name: "value of a tag whose end is in the sentence", args: []string{"find", "--tag", "k=AB:s @KEY", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  see: varve find --help\n"}},
		{name: "secret with an = in a tag key", args: []string{"find", "--tag", "KEY:" + secret + "=x@bkt"},
			want: commandRun{exit: 2, stderr: "error: --tag: \"[redacted]@bkt\" is not a key: a key is at most 128 lowercase letters, digits, '.', '_' and '-', starting with a letter or digit\n  see: varve find --help\n"}},
		{name: "flag typed without its space", args: []string{"status", "--endpointhttps://u:" + secret + "@host"},
			want: commandRun{exit: 2, stderr: "error: unknown flag --endpointhttps[redacted]\n  see: varve status --help\n"}},
		{name: "flag with a capital", args: []string{"status", "--Verbose"},
			want: commandRun{exit: 2, stderr: "error: unknown flag --Verbose\n  see: varve status --help\n"}},

		{name: "option key cut from an address", args: []string{"inventory", "import", "work", "/listing", "--format", "listing", "--option", "https://u:" + secret + "@host/x=y"},
			want: commandRun{exit: 2, stderr: "error: unknown option \"https://[redacted]@host/x=y\"" + listingTakes}},
		{name: "option key cut inside the secret", args: []string{"inventory", "import", "work", "/listing", "--format", "listing", "--option", "KEY:" + secret + "=x@bkt"},
			want: commandRun{exit: 2, stderr: "error: unknown option \"[redacted]@bkt\"" + listingTakes}},

		{name: "token typed as its file", args: []string{"--endpoint", closed, "--token-file", secret, "status"},
			want: commandRun{exit: 1, stderr: "error: the file of --token-file cannot be read: no such file\n"}},
		{name: "token set as its file", env: map[string]string{"VARVE_ENDPOINT": closed, "VARVE_TOKEN_FILE": secret}, args: []string{"status"},
			want: commandRun{exit: 1, stderr: "error: the file of VARVE_TOKEN_FILE cannot be read: no such file\n"}},

		{name: "map to an address with a pair", env: map[string]string{"VARVE_PATH_MAP": "/w=s3://" + pair}, args: []string{"show", "/w/a"},
			want: commandRun{exit: 2, stderr: "error: VARVE_PATH_MAP: \"s3://[redacted]@bkt\" is not a HEAD:REST target\n  see: varve show --help\n"}},
		{name: "map without a target", env: map[string]string{"VARVE_PATH_MAP": pair}, args: []string{"show", "/w/a"},
			want: commandRun{exit: 2, stderr: "error: VARVE_PATH_MAP: \"[redacted]@bkt\" has no =\n  see: varve show --help\n"}},
		{name: "map from a pair", env: map[string]string{"VARVE_PATH_MAP": pair + "=work:"}, args: []string{"show", "/w/a"},
			want: commandRun{exit: 2, stderr: "error: VARVE_PATH_MAP: \"[redacted]@bkt=work:\" is not an absolute path\n  see: varve show --help\n"}},

		{name: "INVENTORY", args: []string{"inventory", "show", pair},
			want: commandRun{exit: 2, stderr: "error: \"[redacted]@bkt\" is not an INVENTORY (inv_…)\n  see: varve inventory show --help\n"}},
		{name: "MACHINE", args: []string{"machine", "show", pair},
			want: commandRun{exit: 2, stderr: "error: \"[redacted]@bkt\" is not a MACHINE\n  see: varve machine show --help\n"}},
		{name: "CLOUD_ACCOUNT", args: []string{"cloud-account", "show", pair},
			want: commandRun{exit: 2, stderr: "error: \"[redacted]@bkt\" is not a CLOUD_ACCOUNT\n  see: varve cloud-account show --help\n"}},
		{name: "VARVE_MACHINE", env: map[string]string{"VARVE_MACHINE": pair}, args: []string{"status"},
			want: commandRun{exit: 2, stderr: "error: VARVE_MACHINE \"[redacted]@bkt\" is not a machine's slug or ID\n  see: varve status --help\n"}},
		{name: "command", args: []string{pair},
			want: commandRun{exit: 2, stderr: "error: unknown command \"[redacted]@bkt\"\n  see: varve --help\n"}},
		{name: "command of a group", args: []string{"storage", pair},
			want: commandRun{exit: 2, stderr: "error: unknown command \"[redacted]@bkt\"\n  see: varve storage --help\n"}},
		{name: "topic", args: []string{"help", pair},
			want: commandRun{exit: 2, stderr: "error: \"[redacted]@bkt\" is not a command or a topic\n  see: varve --help\n"}},
		{name: "tag key", args: []string{"tag", "--list", pair},
			routes: map[string]standInAnswer{"GET /api/v1/tag-keys/" + pair + "/values": refusal(http.StatusBadRequest, "INVALID_KEY", `{"key": "`+pair+`", "reason": "grammar"}`)},
			want: commandRun{exit: 1, stderr: "error: \"[redacted]@bkt\" is not a valid key\n" +
				"  a key has: lowercase letters, digits, . _ and -, and starts with a letter or digit\n"}},
		{name: "tag key of a filter", args: []string{"find", "--tag", pair + "=x"},
			want: commandRun{exit: 2, stderr: "error: --tag: \"[redacted]@bkt\" is not a key: a key is at most 128 lowercase letters, digits, '.', '_' and '-', starting with a letter or digit\n  see: varve find --help\n"}},
		{name: "tag key of status", args: []string{"-v", "status", "--tag", pair + "=x"}, routes: map[string]standInAnswer{"GET /api/v1/record": refusal(http.StatusBadRequest, "INVALID_KEY", `{"key": "`+pair+`", "reason": "grammar"}`)},
			want: commandRun{exit: 1, stderr: "verbose: GET /api/v1/record?view=status&tag=[redacted]%40bkt%3Dx&location=%7B%22unplaced%22%3A%22outside_recorded_filesystem%22%7D\n" +
				"error: \"[redacted]@bkt\" is not a valid key\n  a key has: lowercase letters, digits, . _ and -, and starts with a letter or digit\n"}},
		// The text of a query is no masked kind of value.
		{name: "term of a query, repeated in lower case", args: []string{"find", "--query", "size:>1 Owner:alice@example.com"},
			want: commandRun{exit: 1, stderr: "error: filter.query: keys are lower-case: write owner:alice@example.com; quote the text to search for it (at character 9)\n"}},
		{name: "address to listen at", args: []string{"serve", "--listen", pair},
			want: commandRun{exit: 2, stderr: "error: listen port \"[redacted]@bkt\" must be a number from 0 to 65535\n  see: varve serve --help\n"}},
		{name: "path of a file", args: []string{"register", "work:", "-f", batch("pair.json", pair), "--atomic", "--dry-run"},
			routes: map[string]standInAnswer{"POST /api/v1/storage/" + fixtureFilesystemID + "/paths/batch": invalidPath(pair)},
			want:   commandRun{exit: 1, stdout: "invalid work:[redacted]@bkt: \"[redacted]@bkt\" is not a valid path\n"}},
		{name: "address in a file", args: []string{"register", "work:", "-f", batch("address.json", "s3://"+pair), "--atomic", "--dry-run"},
			routes: map[string]standInAnswer{"POST /api/v1/storage/" + fixtureFilesystemID + "/paths/batch": invalidPath("s3://" + pair)},
			want:   commandRun{exit: 1, stdout: "invalid work:s3://[redacted]@bkt: \"s3://[redacted]@bkt\" is not a valid path\n"}},
		{name: "text of a query, in a step", args: []string{"find", "--query", "@owner:alice@example.com", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  to count the values of a tag: varve find --query @owner:alice@example.com --group-by env\n  see: varve find --help\n"}},
		{name: "text of a query after a -, in a step", args: []string{"find", "--query", "-env:alice@example.com", "--facet", "env"},
			want: commandRun{exit: 2, stderr: facet + "  to count the values of a tag: varve find --query=-env:alice@example.com --group-by env\n  see: varve find --help\n"}},
		{name: "text of a query, in an answer", args: []string{"find", "--query", "-dana:x@y"}, routes: map[string]standInAnswer{"POST /api/v1/paths/query": refusedText},
			want: commandRun{exit: 1, stderr: "error: \"-dana:x@y\" or \"Dana:x@y\" is refused\n"}},
		{name: "text of a search, in an answer", args: []string{"search", "Dana:x@y"}, routes: map[string]standInAnswer{"POST /api/v1/paths/query": refusedText},
			want: commandRun{exit: 1, stderr: "error: \"-dana:x@y\" or \"Dana:x@y\" is refused\n"}},
		{name: "text of a search", args: []string{"-v", "search", "Owner:alice@example.com"}, routes: map[string]standInAnswer{"POST /api/v1/paths/query": empty},
			want: commandRun{stderr: "verbose: GET /api/v1/paths?query=%22Owner%3Aalice%40example.com%22\n" + noPaths}},
		{name: "value of a tag of status with an @ after a space", args: []string{"-v", "status", "--tag", "note=at 09:00 @ci"}, routes: map[string]standInAnswer{"GET /api/v1/record": refusal(http.StatusBadRequest, "INVALID_KEY", `{"key": "note", "reason": "grammar"}`)},
			want: commandRun{exit: 1, stderr: "verbose: GET /api/v1/record?view=status&tag=note%3Dat+09%3A00+%40ci&location=%7B%22unplaced%22%3A%22outside_recorded_filesystem%22%7D\n" +
				"error: \"note\" is not a valid key\n  a key has: lowercase letters, digits, . _ and -, and starts with a letter or digit\n"}},
		{name: "what follows the NAME: of a tag, typed again", args: []string{"find", "--tag", "k=Team:alice@example.com", "--facet", "alice@example.com"},
			want: commandRun{exit: 2, stderr: "error: --facet needs @KEY, got \"alice@example.com\"\n  see: varve find --help\n"}},

		{name: "folder to add after a link", posix: true, args: []string{"storage", "add", pair + "/../x"},
			want: commandRun{exit: 1, stderr: dotDot}},
		{name: "folder to add after a link, by its full path", posix: true, args: []string{"storage", "add", dir + "/" + pair + "/../x"},
			want: commandRun{exit: 1, stderr: strings.Replace(dotDot, "[redacted]", dir+"/[redacted]", 1)}},
		{name: "location after a link", posix: true, args: []string{"inventory", "import", "work", pair + "/../x"},
			want: commandRun{exit: 1, stderr: dotDot}},
		{name: "path of this machine on a server", posix: true, args: []string{"show", "./" + pair},
			want: commandRun{exit: 1, stderr: "error: " + dir + "/[redacted]@bkt is a path on this machine, and nothing here says which Filesystem of the record it is in\n" +
				"  to name it in the record: SLUG:path\n  to name the machine this command runs on: VARVE_MACHINE=SLUG\n"}},

		{name: "store token as a Bucket to add", args: []string{"storage", "add", "vercel://" + token},
			routes: map[string]standInAnswer{"POST /api/v1/storage": {http.StatusBadRequest,
				`{"error": {"code": "INVALID_REQUEST", "message": "\"` + token + `\" is not a valid store id", "details": {"field": "uri", "value": "` + token + `"}, "request_id": null}}`}},
			want: commandRun{exit: 1, stderr: "error: \"[redacted]\" is not a valid store id\n" + tokenBelongs}},
		{name: "store token as a Bucket to check", args: []string{"storage", "check", "gs://" + token},
			routes: map[string]standInAnswer{"POST /api/v1/storage/check": ok(`{"reachable":false,"reason":"not_found","suggested_options":{}}`)},
			want:   commandRun{exit: 1, stdout: "gs://[redacted] cannot be read: the provider has no such bucket\n"}},
		{name: "store token as a Bucket", args: []string{"du", "vercel://" + token},
			want: commandRun{exit: 1, stderr: "error: vercel://[redacted] names no Bucket of this record\n" + tokenBelongs}},
		{name: "store token in a key", args: []string{"ls", "vercel://store_x1/" + token},
			want: commandRun{exit: 1, stderr: "error: vercel://store_x1/[redacted] names no Bucket of this record\n" + tokenBelongs +
				"  to add it: varve storage add vercel://store_x1\n  then, to read it live: retry your command\n" +
				"  optional, for faster repeat or offline reads: varve inventory create SLUG\n"}},
		{name: "store token as a storage", args: []string{"storage", "check", token},
			routes: map[string]standInAnswer{"GET /api/v1/storage/" + token: noStorage},
			want: commandRun{exit: 1, stderr: "error: no Filesystem or Bucket is called \"[redacted]\"\n" + tokenBelongs +
				"  to see what is recorded: varve storage list\n"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.posix && runtime.GOOS == "windows" {
				t.Skip("no file name holds a : on Windows")
			}
			routes := filesystemRoutes(t, filesystemFixture("/mnt/work", new("work")))
			routes["GET /api/v1/storage/work"] = routes["GET /api/v1/storage/"+fixtureFilesystemID]
			for route, answer := range c.routes {
				routes[route] = []standInAnswer{answer}
			}
			server, _ := serveRoutes(t, routes)
			for _, name := range []string{"VARVE_TOKEN", "VARVE_TOKEN_FILE", "VARVE_PATH_MAP", "VARVE_MACHINE"} {
				t.Setenv(name, c.env[name])
			}
			t.Setenv("VARVE_ENDPOINT", server.URL)
			if endpoint := c.env["VARVE_ENDPOINT"]; endpoint != "" {
				t.Setenv("VARVE_ENDPOINT", endpoint)
			}

			run := func(args ...string) commandRun {
				var stdout, stderr bytes.Buffer
				exit := Run(t.Context(), newRoot(posixHost(), nil, nil, &stdout, &stderr, BuildInfo{}, runners), args)
				return commandRun{stdout.String(), stderr.String(), exit}
			}

			run(c.args...).check(t, c.want)
			for _, flags := range [][]string{{"-o", "json"}, {"-v"}, {"-v", "-o", "json"}} {
				got := run(append(flags, c.args...)...)
				if got.exit != c.want.exit || strings.Contains(got.stdout+got.stderr, secret) {
					t.Errorf("%q: %+v; want exit %d and no %s", flags, got, c.want.exit, secret)
				}
			}
		})
	}
}
