// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestTypedWord quotes a word as a POSIX shell or PowerShell reads it
// back exactly (api/v1/spec/cli/errors.md), and has no word for one that
// no command line there can carry.
func TestTypedWord(t *testing.T) {
	// none stands for a word that no command line can carry.
	const none = "\x00none"
	for _, c := range []struct {
		word    string
		windows bool
		want    string
	}{
		{"work:atlas/runs-42", false, "work:atlas/runs-42"},
		{"work:my runs/42", false, `'work:my runs/42'`},
		{"it's", false, `'it'\''s'`},
		{"", false, `''`},
		{"second:line\nbreak", false, `$'second:line\nbreak'`},
		{`second:line\u{A}break`, false, `'second:line\u{A}break'`},
		{"/tmp/a\xffb", false, `$'/tmp/a\377b'`},
		{"/tmp/\xff\nb", false, `$'/tmp/\377\nb'`},
		{"nul\x00here", false, none},

		{"archive:a,b", true, "archive:a,b"},
		{"@missing", true, `"@missing"`},
		{`C:\trailing\`, true, `C:\trailing\`},
		{"archive:my folder", true, `"archive:my folder"`},
		{"line\nbreak", true, none},
		{"http://localhost:8080/$tenant", true, none},
		{`archive:folder space\`, true, none},
		{"--%", true, none},
		{"archive:folder”name", true, none},
		{"archive:folder“name", true, none},
		{"archive:folder„name", true, none},
		{`archive:folder"name`, true, none},
	} {
		got, ok := typedWord(c.word, c.windows)
		if c.want == none {
			if ok {
				t.Errorf("typedWord(%q, windows %v) = %s, want none", c.word, c.windows, got)
			}
			continue
		}
		if got != c.want || !ok {
			t.Errorf("typedWord(%q, windows %v) = %s, %v, want %s", c.word, c.windows, got, ok, c.want)
		}
	}

	if got := thisHost().commandLine("varve unregister", "work:nul\x00here", "--force"); got != untypable {
		t.Errorf("commandLine of a word with U+0000 = %q, want %q", got, untypable)
	}
}

// TestStepsKeepTheConnection prints a step's command with the connection
// flags typed to the command that failed, so that it runs against the same
// record: an --allow-http-host only when it is a host, as the flag
// documents, never a URL with a password or a token in it, and never the
// token the token file holds.
func TestStepsKeepTheConnection(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/path": {refusal(http.StatusNotFound, "PATH_NOT_REGISTERED",
			`{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "two-record", "nearest_registered_path": null}`)},
	})
	tokenFile := filepath.Join(t.TempDir(), "my token")
	if err := os.WriteFile(tokenFile, []byte("a-secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		flags []string
		step  string
	}{
		{[]string{"--token-file", tokenFile, "--allow-http-host", "example.test"},
			"--token-file '" + tokenFile + "' --allow-http-host example.test"},
		{[]string{"--allow-http-host", "http://name:pass@localhost/?token=EXAMPLE", "--allow-http-host", "example.test:8080",
			"--allow-http-host", "fe80::1%eth0?token=EXAMPLE", "--allow-http-host", "[fe80::1%eth0?token=EXAMPLE]:80",
			"--allow-http-host", "fe80::1%eth0.2"},
			"--allow-http-host example.test:8080 --allow-http-host fe80::1%eth0.2"},
	} {
		args := append([]string{"show", "archive:two-record", "--endpoint", server.URL}, c.flags...)
		got := runConnectedOn(t, posixHost(), "", nil, nil, args...)
		got.check(t, commandRun{exit: 1, stderr: "error: archive:two-record is not registered\n" +
			"  to register it: varve --endpoint " + server.URL + " " + c.step + " register archive:two-record\n"})
		if strings.Contains(got.stderr, "a-secret-token") {
			t.Errorf("the token is printed: %q", got.stderr)
		}
	}
}

// TestStepsKeepTheMatchedHTTPHost repeats the --allow-http-host that
// admitted a plain-HTTP endpoint whose host name is no ASCII name, so that
// the step connects again, and still leaves out an unrelated one.
func TestStepsKeepTheMatchedHTTPHost(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	a := &app{host: thisHost()}
	command := &cobra.Command{Use: "show"}
	a.flags.add(command)
	args := []string{"--endpoint", "http://bücher.test",
		"--allow-http-host", "bücher.test", "--allow-http-host", "zeitschrift.test?token=EXAMPLE"}
	if err := command.ParseFlags(args); err != nil {
		t.Fatal(err)
	}

	steps := a.connected(command, []step{{label: "to register it", text: "varve register archive:folder"}})
	want := "varve --endpoint 'http://bücher.test' --allow-http-host 'bücher.test' register archive:folder"
	if runtime.GOOS == "windows" {
		want = `varve --endpoint "http://bücher.test" --allow-http-host "bücher.test" register archive:folder`
	}
	if steps[0].text != want {
		t.Errorf("step = %q, want %q", steps[0].text, want)
	}
}
