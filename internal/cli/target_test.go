// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
)

// unixGrammar reads targets as a POSIX machine does, on any host, from
// the working directory /home/dana/proj.
func unixGrammar() grammar {
	return grammar{workingDir: func() (string, error) { return "/home/dana/proj", nil }}
}

// windowsGrammar reads targets as Windows does, on any host, from the
// working directory C:\Users\dana.
func windowsGrammar() grammar {
	return grammar{windows: true, workingDir: func() (string, error) { return `C:\Users\dana`, nil }}
}

// TestReadTarget checks how the POSIX and the Windows grammar read a word
// as a TARGET (api/v1/spec/cli/targets-forms.md): its form and parts, and
// for a path on this machine the absolute path cleaned as text. A word
// that can be no TARGET is a mistake of the command line.
func TestReadTarget(t *testing.T) {
	onD := grammar{windows: true, workingDir: func() (string, error) { return `D:\work`, nil }}
	local := func(path string) typedTarget { return typedTarget{form: formLocal, local: path} }
	windowsLocal := func(path string) typedTarget { return typedTarget{form: formLocal, local: path, windows: true} }
	headRest := func(head, tail string) typedTarget { return typedTarget{form: formHeadRest, head: head, tail: tail} }
	uri := func(scheme, rest string) typedTarget { return typedTarget{form: formURI, scheme: scheme, rest: rest} }
	fileURI := func(rest, path string, windows bool) typedTarget {
		return typedTarget{form: formURI, scheme: "file", rest: rest, local: path, windows: windows}
	}
	// mistake stands for a word refused as a mistake of the command line.
	var mistake typedTarget

	for _, c := range []struct {
		g    grammar
		word string
		want typedTarget
	}{
		{unixGrammar(), "data", local("/home/dana/proj/data")},
		{unixGrammar(), "./a:b", local("/home/dana/proj/a:b")},
		{unixGrammar(), "lab/./x/..//atlas/", local("/home/dana/proj/lab/atlas")},
		{unixGrammar(), "/mnt/work", local("/mnt/work")},
		{unixGrammar(), "../up", local("/home/dana/up")},
		// What a mistyped address is refused for, in a word that says it is a path.
		{unixGrammar(), "./s3//KEY:a@b", local("/home/dana/proj/s3/KEY:a@b")},
		{unixGrammar(), "../data//KEY:a@b", local("/home/dana/data/KEY:a@b")},
		{unixGrammar(), "/data//KEY:a@b", local("/data/KEY:a@b")},
		{unixGrammar(), "varve//a", local("/home/dana/proj/varve/a")},
		{unixGrammar(), "a//b", local("/home/dana/proj/a/b")},
		{unixGrammar(), "s3/data@v2", local("/home/dana/proj/s3/data@v2")},
		{unixGrammar(), "work:data//run:2026@host", headRest("work", "data//run:2026@host")},
		{unixGrammar(), "work:", headRest("work", "")},
		{unixGrammar(), "work:x:y", headRest("work", "x:y")},
		{unixGrammar(), "devbox:/mnt/work", headRest("devbox", "/mnt/work")},
		{unixGrammar(), "fs_d6jc2s8fctc5g3p2m7g0:", headRest("fs_d6jc2s8fctc5g3p2m7g0", "")},
		{unixGrammar(), "s3://bucket/key", uri("s3", "bucket/key")},
		{unixGrammar(), "t3://bucket/a%2Fb/../c//d", uri("t3", "bucket/a%2Fb/../c//d")},
		{unixGrammar(), "tigris://bucket/a%20b/..", uri("tigris", "bucket/a%20b/..")},
		{unixGrammar(), "b2://bucket/a%2Fb/./c", uri("b2", "bucket/a%2Fb/./c")},
		{unixGrammar(), "r2://bucket/raw/key", uri("r2", "bucket/raw/key")},
		// Newly reserved alias schemes remain valid TARGET HEADs so existing
		// storages with legacy slugs keep resolving (api/v1/spec/cli/stability.md).
		{unixGrammar(), "r2:", headRest("r2", "")},
		{unixGrammar(), "r2:bucket/x", headRest("r2", "bucket/x")},
		{unixGrammar(), "b2:prefix/", headRest("b2", "prefix/")},
		{unixGrammar(), "t3:logs/", headRest("t3", "logs/")},
		{unixGrammar(), "tigris:logs/", headRest("tigris", "logs/")},
		{unixGrammar(), "file:///abs/path", fileURI("/abs/path", "/abs/path", false)},
		{unixGrammar(), "file:///abs/./path/", fileURI("/abs/./path/", "/abs/path", false)},
		{unixGrammar(), "", mistake},
		{unixGrammar(), "s3:bucket/x", mistake},
		{unixGrammar(), "file:x", mistake},
		{unixGrammar(), "file://relative/path", mistake},
		{unixGrammar(), "c:atlas", mistake},
		{unixGrammar(), "Work:x", mistake},
		{unixGrammar(), "inv_d6jd41gfctc5g3p2m7j0:x", mistake},
		{unixGrammar(), "ca_d6jc2tgfctc5g3p2m7h0:", mistake},

		{windowsGrammar(), `C:\work\child`, windowsLocal(`C:\work\child`)},
		{windowsGrammar(), `c:/work/./x/../y\\`, windowsLocal(`C:\work\y`)},
		{windowsGrammar(), `child`, windowsLocal(`C:\Users\dana\child`)},
		{windowsGrammar(), `c:child`, windowsLocal(`C:\Users\dana\child`)},
		{windowsGrammar(), `\top`, windowsLocal(`C:\top`)},
		{windowsGrammar(), `/top`, windowsLocal(`C:\top`)},
		{windowsGrammar(), `D:\data`, windowsLocal(`D:\data`)},
		{windowsGrammar(), `D:/data`, windowsLocal(`D:\data`)},
		{windowsGrammar(), `\\Server\Share\a`, windowsLocal(`\\Server\Share\a`)},
		{windowsGrammar(), `//server/share/a/b`, windowsLocal(`\\server\share\a\b`)},
		{windowsGrammar(), "file:///c:/work/x", fileURI("/c:/work/x", `C:\work\x`, true)},
		{windowsGrammar(), `bucket:data\NUL.txt:file.`, headRest("bucket", `data\NUL.txt:file.`)},
		{windowsGrammar(), `d:child`, mistake},
		{windowsGrammar(), `D:`, mistake},
		{windowsGrammar(), `\\server`, mistake},
		{windowsGrammar(), `\\server\`, mistake},
		{windowsGrammar(), "//server", mistake},
		{windowsGrammar(), `\\`, mistake},
		{windowsGrammar(), `\\?\D:\data`, mistake},
		{windowsGrammar(), `//./D:/data`, mistake},
		{windowsGrammar(), `D:\file:stream`, mistake},
		{windowsGrammar(), `D:\NUL.txt`, mistake},
		{windowsGrammar(), `D:\data.\..\safe`, mistake},
		{windowsGrammar(), `D:\work\bad?\..\item`, mistake},
		{windowsGrammar(), `D:\data `, mistake},
		{windowsGrammar(), `file:///D:/AUX.txt`, mistake},
		{windowsGrammar(), `file:///D:/work/bad?view=full/../item`, mistake},

		{onD, "D:data", windowsLocal(`D:\work\data`)},
		{onD, "D:", windowsLocal(`D:\work`)},
		{onD, `\data`, windowsLocal(`D:\data`)},
		{onD, `/data`, windowsLocal(`D:\data`)},
	} {
		got, err := c.g.read(c.word)
		if c.want == mistake {
			var usage *usageError
			if !errors.As(err, &usage) {
				t.Errorf("windows=%v read(%q) = %+v, %v; want a mistake of the command line", c.g.windows, c.word, got, err)
			}
			continue
		}
		want := c.want
		want.word = c.word
		if err != nil || got != want {
			t.Errorf("windows=%v read(%q) = %+v, %v; want %+v", c.g.windows, c.word, got, err, want)
		}
	}

	// A file URI with a signature in it is refused, its signature unprinted.
	for _, word := range []string{`file:///D:/work/bad?sig=SECRET/../item`, `file:///D:/NUL.txt/a?sig=SECRET`} {
		if _, err := windowsGrammar().read(word); err == nil || err.Error() != signatureRefusal {
			t.Errorf("read(%q) = %v, want %q", word, err, signatureRefusal)
		}
	}
}

func TestValueForms(t *testing.T) {
	// A duration below the second its operation counts in; the grammar's own
	// cases are in internal/pathquery.
	for _, text := range []string{"0s", "0.5s", "soon"} {
		if _, err := parseDuration(text); err == nil {
			t.Errorf("parseDuration(%q) is accepted", text)
		}
	}
	for _, text := range []string{"seed={}", "seed=[1]", "seed=null", "seed=x"} {
		if _, _, err := parseKeyJSON(text); err == nil {
			t.Errorf("parseKeyJSON(%q) is accepted", text)
		}
	}
}

// dotDotFixture is a folder, the working directory of the test, whose
// links a write TARGET with .. must not cross: hop leads to actual/deep,
// outer to actual, actual/inner to deep, lab:old/hop to ../hop, and
// dangling to nothing. locked/sub is under a folder that cannot be read,
// unless the test runs as root, which reads it anyway: locked is then
// false.
func dotDotFixture(t *testing.T) (root string, locked bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses POSIX symbolic links and permissions")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"actual/deep", "actual/pick", "pick", "sub", "before", "lab:old", "locked/sub"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range [][2]string{{"actual/deep", "hop"}, {"actual", "outer"}, {"deep", "actual/inner"}, {"../hop", "lab:old/hop"}, {"missing", "dangling"}} {
		if err := os.Symlink(link[0], filepath.Join(root, link[1])); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)

	if os.Geteuid() == 0 {
		return root, false
	}
	if err := os.Chmod(filepath.Join(root, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(filepath.Join(root, "locked"), 0o755); err != nil {
			t.Errorf("restore directory permissions: %v", err)
		}
	})

	return root, true
}

// TestWriteTargetDotDot checks how a TARGET that a command writes is read
// when it has a .. (api/v1/spec/cli/targets-local.md): a .. after a
// symbolic link, or after a component that cannot be checked for one, is
// refused as INVALID_PATH, reason dotdot_across_link, with the path as
// text; any other .. is removed as text, as a TARGET that is only read
// always has it removed. A file:// URI and HEAD:REST are not checked.
func TestWriteTargetDotDot(t *testing.T) {
	root, locked := dotDotFixture(t)
	afterLink := func(word, link, clean string) string {
		return word + " has a .. after the symbolic link " + root + "/" + link + "; without following the link it is " + root + "/" + clean
	}
	g := grammar{workingDir: func() (string, error) { return root, nil }}

	for _, c := range []struct {
		word    string
		writing bool
		// local is the path read, or refused the sentence of the refusal.
		local, refused string
		// from is the working directory, root when empty.
		from string
		// needsLock marks a row that needs locked unreadable.
		needsLock bool
	}{
		{word: "hop/../pick", writing: true, refused: afterLink("hop/../pick", "hop", "pick")},
		{word: root + "/hop/../pick", writing: true, refused: afterLink(root+"/hop/../pick", "hop", "pick")},
		{word: "outer/inner/../pick", writing: true, refused: afterLink("outer/inner/../pick", "outer", "outer/pick")},
		{word: "dangling/../pick", writing: true, refused: afterLink("dangling/../pick", "dangling", "pick")},
		{word: "./lab:old/hop/../pick", writing: true, refused: afterLink("./lab:old/hop/../pick", "lab:old/hop", "lab:old/pick")},
		{word: "locked/sub/../pick", writing: true, needsLock: true,
			refused: "locked/sub/../pick has a .. after " + root + "/locked/sub, which could not be checked for a link: permission denied; as text it is " + root + "/locked/pick"},
		{word: "missing/../pick", writing: true, local: root + "/pick"},
		{word: "sub/../hop/pick", writing: true, local: root + "/hop/pick"},
		{word: "hop/pick", writing: true, local: root + "/hop/pick"},
		{word: "before/../locked/sub", writing: true, local: root + "/locked/sub"},
		{word: "../pick", writing: true, from: root + "/actual/deep", local: root + "/actual/pick"},
		{word: "hop/../pick", local: root + "/pick"},
		{word: "file://" + root + "/hop/../pick", writing: true, local: root + "/pick"},
	} {
		if c.needsLock && !locked {
			continue
		}
		g := g
		if c.from != "" {
			g.workingDir = func() (string, error) { return c.from, nil }
		}

		got, err := g.readOperand(c.word, c.writing)
		if c.refused == "" {
			if err != nil || got.local != c.local {
				t.Errorf("readOperand(%q, writing %v) = %+v, %v; want the path %s", c.word, c.writing, got, err, c.local)
			}
			continue
		}
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath || failure.Message() != c.refused ||
			failure.Details()["path"] != c.word || failure.Details()["reason"] != "dotdot_across_link" {
			t.Errorf("readOperand(%q, writing %v) = %+v, %v; want INVALID_PATH dotdot_across_link %q", c.word, c.writing, got, err, c.refused)
		}
	}

	got, err := g.readOperand("work:hop/../pick", true)
	if err != nil || got.form != formHeadRest || got.tail != "hop/../pick" {
		t.Errorf("readOperand(work:hop/../pick) = %+v, %v; want the path in work as typed", got, err)
	}
}

// TestWriteCommandsRefuseDotDotAfterLink checks that each command that
// writes reads its TARGET, or storage edit its --path, as TestWriteTargetDotDot
// does, with no endpoint and through one with the path mapped, and
// refuses a .. after a link before any request; show, which only reads,
// reads the path as text.
func TestWriteCommandsRefuseDotDotAfterLink(t *testing.T) {
	root, locked := dotDotFixture(t)
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("NO_COLOR", "1")
	slug := "work"
	work := filesystemFixture(root, &slug)

	refusal := func(word, link, clean string) string {
		return "error: " + word + " has a .. after the symbolic link " + root + "/" + link + "; without following the link it is " + root + "/" + clean + "\n" +
			"  to name the folder you mean: type its path without ..\n"
	}
	asJSON := func(word, sentence string) string {
		return `{"error": {"code": "INVALID_PATH", "message": ` + strconv.Quote(sentence) + `, "details": {"path": ` + strconv.Quote(word) + `, "reason": "dotdot_across_link"}, "request_id": null}}`
	}
	const word = "hop/../pick"
	absolute := root + "/" + word
	hop := refusal(word, "hop", "pick")
	uninspectable := "locked/sub/../pick has a .. after " + root + "/locked/sub, which could not be checked for a link: permission denied; as text it is " + root + "/locked/pick"

	for _, c := range []struct {
		// mapped runs the command through an endpoint, with the working
		// directory mapped to work:.
		mapped bool
		args   []string
		stderr string
		// json is stderr for a refusal under -o json.
		json      bool
		needsLock bool
	}{
		{args: []string{"register", word, "--no-refresh"}, stderr: hop},
		{args: []string{"register", absolute, "--no-refresh"}, stderr: refusal(absolute, "hop", "pick")},
		{args: []string{"edit", word, "-d", "example", "--no-refresh"}, stderr: hop},
		{args: []string{"tag", word, "owner=dana", "--no-refresh"}, stderr: hop},
		{args: []string{"untag", word, "owner"}, stderr: hop},
		{args: []string{"unregister", word}, stderr: hop},
		{args: []string{"refresh", word}, stderr: hop},
		{args: []string{"relink", word, "work:sub"}, stderr: hop},
		{args: []string{"relink", "work:sub", word}, stderr: hop},
		{args: []string{"storage", "add", word, "--no-refresh"}, stderr: hop},
		{args: []string{"storage", "edit", "work", "--path", "lab:old/hop/../pick"}, stderr: refusal("lab:old/hop/../pick", "lab:old/hop", "lab:old/pick")},
		{args: []string{"inventory", "import", "work", word}, stderr: hop},
		{args: []string{"register", word, "--no-refresh", "-o", "json"}, json: true,
			stderr: asJSON(word, word+" has a .. after the symbolic link "+root+"/hop; without following the link it is "+root+"/pick")},
		{mapped: true, args: []string{"register", word, "--no-refresh"}, stderr: hop},
		{mapped: true, args: []string{"storage", "add", word, "--no-refresh", "-o", "json"}, json: true,
			stderr: asJSON(word, word+" has a .. after the symbolic link "+root+"/hop; without following the link it is "+root+"/pick")},
		{mapped: true, args: []string{"inventory", "import", "work", word, "-o", "json"}, json: true,
			stderr: asJSON(word, word+" has a .. after the symbolic link "+root+"/hop; without following the link it is "+root+"/pick")},
		{mapped: true, args: []string{"register", "locked/sub/../pick", "--no-refresh"}, needsLock: true,
			stderr: "error: " + uninspectable + "\n  to name the folder you mean: type its path without ..\n"},
		{mapped: true, args: []string{"register", "locked/sub/../pick", "--no-refresh", "-o", "json"}, json: true, needsLock: true,
			stderr: asJSON("locked/sub/../pick", uninspectable)},
	} {
		if c.needsLock && !locked {
			continue
		}
		server, stand := serveRoutes(t, filesystemRoutes(t, work))

		var got commandRun
		if c.mapped {
			t.Setenv("VARVE_PATH_MAP", root+"=work:")
			got = runAgainst(t, server, c.args...)
			t.Setenv("VARVE_PATH_MAP", "")
		} else {
			got = runLocal(t, thisHost(), server, c.args...)
		}

		if c.json {
			if got.exit != 1 || got.stdout != "" || !sameJSON(t, got.stderr, c.stderr) {
				t.Errorf("%q: %+v; want exit 1 and %s", c.args, got, c.stderr)
			}
		} else {
			got.check(t, commandRun{exit: 1, stderr: c.stderr})
		}
		if len(stand.sent) != 0 {
			t.Errorf("%q sent %d requests, want none", c.args, len(stand.sent))
		}
	}

	routes := filesystemRoutes(t, work)
	routes["GET /api/v1/storage/"+work.ID+"/path"] = []standInAnswer{ok(`{"storage_id": "` + work.ID + `", "path": "pick", "registered_at": "2026-11-24T03:10:00.000000000Z"}`)}
	server, stand := serveRoutes(t, routes)
	runLocal(t, thisHost(), server, "show", word).check(t, commandRun{stdout: "Path:           work:pick\nRegistered:     2026-11-24 03:10 UTC\nPath measured:  never\n"})
	if sent := stand.queries("GET /api/v1/storage/" + work.ID + "/path"); !slices.Equal(sent, []string{"path=pick"}) {
		t.Errorf("show %s sent %q, want the path pick", word, sent)
	}
}

// TestDisplayWord prints a URI as api/v1/spec/cli/errors.md does: without its
// user information, and as its scheme alone where a credential may have no @
// before the first /, ? or #.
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
		"https://u:p/w@h/a#frag":                    "https://[redacted]",
		"https://u:p?x@h/a":                         "https://[redacted]",
		"https://u:p#x@h/a?sig=T":                   "https://[redacted]",
		"https://u:p?x/y@h/a#frag":                  "https://[redacted]",
		"https://u:p@h:8080?view=full":              "https://[redacted]@h:8080?view=full",
		"https://u:PRIVATE@h/x":                     "https://[redacted]@h/x",
		"HTTPS://u:p@h/x?view=full":                 "HTTPS://[redacted]@h/x?view=full",
		"http://name:pass@localhost/?token=EXAMPLE": "http://[redacted]@localhost/?token=EXAMPLE",
		"file://u:p@h/x?view=full":                  "file://[redacted]@h/x?view=full",
		"file://u:PRIVATE@h/x":                      "file://[redacted]@h/x",
		"s3://name:pass@bucket/x?view=full#frag":    "s3://[redacted]@bucket/x?view=full#frag",
		"s3://u:p@bucket/x?view=full":               "s3://[redacted]@bucket/x?view=full",
		"s3://u:p/w@b/k?q#f":                        "s3://[redacted]",
		"s3://name:PRIVATE/foo@bucket/key":          "s3://[redacted]",
		"s3://name:PASS/word@bucket/key":            "s3://[redacted]",
		"s3://u:PRIVATE@bucket":                     "s3://[redacted]@bucket",
		"s3://name:PRIVATE/key":                     "s3://[redacted]",
		"s3://u%3APRIVATE%40bucket/key":             "s3://[redacted]",
		"s3://bucket:9000/key":                      "s3://[redacted]",
		"hdfs://nn:8020/key":                        "hdfs://nn:8020/key",
		"bq://example.com:logs.set":                 "bq://example.com:logs.set",
		"s3://[red/private@bucket/key":              "s3://[red/private@bucket/key",
		"s3://bucket/key?view=full":                 "s3://bucket/key?view=full",
		"gs://my_bucket/key?view=full":              "gs://my_bucket/key?view=full",
		"https://[::1]:8443/x?sig=T":                "https://[::1]:8443/x?sig=T",
		"https://[fe80::1%25eth0]/x?sig=T":          "https://[fe80::1%25eth0]/x?sig=T",
		"https://u:p@[fe80::1%25eth0]/x":            "https://[redacted]@[fe80::1%25eth0]/x",
		"s3:/name:PRIVATE@bucket/key":               "s3:/[redacted]@bucket/key",
		"s3:name:PRIVATE@bucket":                    "s3:[redacted]@bucket",
		"s3:///name:PRIVATE@bucket":                 "s3:///[redacted]@bucket",
		"S3:/name:PRIVATE/word@bucket":              "S3:/[redacted]",
		`s3:\\name:PRIVATE@bucket`:                  `s3:\\[redacted]@bucket`,
		" s3://name:PRIVATE@bucket":                 " s3://[redacted]@bucket",
		"r2:/name:PRIVATE@bucket":                   "r2:/[redacted]@bucket",
		"https:/u:PRIVATE@h/x":                      "https:/[redacted]@h/x",
		"foo:///u:PRIVATE@h/x":                      "foo:///[redacted]@h/x",
		"hdfs:/u:PRIVATE@nn/x":                      "hdfs:/[redacted]@nn/x",
		"hdfs:///u:PRIVATE@nn/x":                    "hdfs:///[redacted]@nn/x",
		"hdfs:///data@v2/x":                         "hdfs:///data@v2/x",
		"s3:/bucket/a:b@c":                          "s3:/bucket/a:b@c",
		"file:///home/u@h/a:b@c":                    "file:///home/u@h/a:b@c",
		"file:///u:p@h":                             "file:///u:p@h",
		"archive:u:p@h/x":                           "archive:u:p@h/x",
		"archive:/u:p@h/x":                          "archive:/u:p@h/x",
		`c:\u:p@h`:                                  `c:\u:p@h`,
		"/work/s3:/u:p@h":                           "/work/s3:/u:p@h",
		"Owner: alice@example.com":                  "Owner: alice@example.com",
	} {
		if got := displayWord(word); got != want {
			t.Errorf("displayWord(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestDisplayOperand prints a word typed for a storage or a path in it. Of one that
// is no address it hides the NAME:SECRET@ at the start, unless NAME can be a slug,
// an ID or a drive (api/v1/spec/cli/targets-uris.md#refuse-an-address-without-its-colon).
func TestDisplayOperand(t *testing.T) {
	for word, want := range map[string]string{
		"KEY://PRIVATE@bucket":                   "[redacted]@bucket",
		"me@example.org:PRIVATE@/PRIVATE@bucket": "[redacted]@bucket",
		`DOMAIN\user:PRIVATE@bucket`:             "[redacted]@bucket",
		"file:PRIVATE@bucket":                    "[redacted]@bucket",
		"FILE:/home/u@h":                         "FILE:/home/u@h",
		"HTTPS://h/x@y":                          "HTTPS://h/x@y",
		"S3:/u:PRIVATE@bucket":                   "S3:/[redacted]@bucket",
		"fs_d6jc2s8fctc5g3p2m7g0:a@b":            "fs_d6jc2s8fctc5g3p2m7g0:a@b",
		`C:\u:p@h`:                               `C:\u:p@h`,
		"dir/A:b@c":                              "dir/A:b@c",
	} {
		if got := displayOperand(word); got != want {
			t.Errorf("displayOperand(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestRefusalPrintsTheTypedWord checks the refusal of a word typed where
// an operand of another kind, a scheme Varve reads or a Bucket of the
// record was asked for: it prints the word as displayWord does, in text
// and in JSON (api/v1/spec/cli/errors.md), never a password typed in it,
// and leaves out the step that adds a Bucket when its URI would hold a
// byte not printed as typed. A mistake of the command line exits 2 before
// any request.
func TestRefusalPrintsTheTypedWord(t *testing.T) {
	t.Setenv("VARVE_OUTPUT", "")

	for _, c := range []struct {
		args []string
		want commandRun
		// storage is the details.storage of a STORAGE_NOT_FOUND refusal;
		// a mistake of the command line has no details.
		storage string
	}{
		{args: []string{"show", "foo://x"}, want: commandRun{exit: 2, stderr: "error: foo://x has a scheme Varve does not read\n  see: varve show --help\n"}},
		{args: []string{"inventory", "import", "work", "ftp://x"}, want: commandRun{exit: 2, stderr: "error: ftp://x has a scheme Varve does not read\n  see: varve inventory import --help\n"}},
		{args: []string{"storage", "add", "foo://x"}, want: commandRun{exit: 2, stderr: "error: foo://x has a scheme Varve does not read\n  see: varve storage add --help\n"}},
		{args: []string{"ls", "https://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: https://[redacted]@h/x?view=full has a scheme Varve does not read\n  see: varve ls --help\n"}},
		{args: []string{"ls", "https://h?to=a@example.com&view=full"}, want: commandRun{exit: 2, stderr: "error: https://h?to=a@example.com&view=full has a scheme Varve does not read\n  see: varve ls --help\n"}},
		{args: []string{"ls", "file://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: \"file://[redacted]@h/x?view=full\" is not a TARGET: a file:// URI names an absolute path, file:///…\n  see: varve ls --help\n"}},
		{args: []string{"ls", "HTTPS://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: \"HTTPS://[redacted]@h/x?view=full\" is not a TARGET\n  see: varve ls --help\n"}},
		{args: []string{"storage", "show", "https://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: \"https://[redacted]@h/x?view=full\" is not a STORAGE\n  see: varve storage show --help\n"}},
		{args: []string{"storage", "add", "s3://u:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"s3://[redacted]@bucket\" is not a Bucket URI\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "s3://u:SECRET@bucket", "--s3-region", "us-east-1"}, want: commandRun{exit: 2, stderr: "error: \"s3://[redacted]@bucket\" is not a Bucket URI\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "s3://u:SECRET@bucket/key", "--s3-region", "us-east-1"}, want: commandRun{exit: 2, stderr: "error: \"s3://[redacted]@bucket/key\" is not a Bucket URI\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "s3://[red/private@bucket/key", "--s3-region", "us-east-1"}, want: commandRun{exit: 2, stderr: "error: s3://[red/private@bucket/key names a key; the Bucket's URI is s3://[red\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "file://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: \"file://[redacted]@h/x?view=full\" is not a PATH: a file:// URI names an absolute path, file:///…\n  see: varve storage add --help\n"}},
		{args: []string{"ls", "s3:/u:SECRET@bucket/x"}, want: commandRun{exit: 2, stderr: "error: \"s3:/[redacted]@bucket/x\" is not a TARGET\n  see: varve ls --help\n"}},
		{args: []string{"ls", "s3:///u:SECRET@bucket"}, want: commandRun{exit: 1, stderr: "error: s3:///[redacted]@bucket names no Bucket of this record\n"}, storage: "s3:///[redacted]@bucket"},
		{args: []string{"storage", "add", "s3:/u:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"s3:/[redacted]@bucket\" is not a PATH\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "s3:u:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"s3:[redacted]@bucket\" is not a PATH\n  see: varve storage add --help\n"}},
		{args: []string{"storage", "add", "s3:///u:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: s3:///[redacted]@bucket names a key; the Bucket's URI is s3://\n  see: varve storage add --help\n"}},
		{args: []string{"inventory", "import", "work", "s3:/u:SECRET@bucket/x"}, want: commandRun{exit: 2, stderr: "error: \"s3:/[redacted]@bucket/x\" is not a LOCATION\n  see: varve inventory import --help\n"}},
		{args: []string{"inventory", "import", "work", "s3:u:SECRET@bucket/x"}, want: commandRun{exit: 2, stderr: "error: \"s3:[redacted]@bucket/x\" is not a LOCATION\n  see: varve inventory import --help\n"}},
		{args: []string{"du", "s3//KEY:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"s3//[redacted]\" has no colon after its scheme: an address begins s3://[redacted]\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve du --help\n"}},
		{args: []string{"ls", "S3///bucket/x?X-Amz-Signature=SECRET"}, want: commandRun{exit: 2, stderr: "error: \"S3///[redacted]\" has no colon after its scheme: an address begins s3://[redacted]\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve ls --help\n"}},
		{args: []string{"storage", "show", "r2//bucket/SECRET"}, want: commandRun{exit: 2, stderr: "error: \"r2//[redacted]\" has no colon after its scheme: an address begins r2://[redacted]\n  see: varve storage show --help\n"}},
		{args: []string{"storage", "add", "file//u:SECRET@h/x"}, want: commandRun{exit: 2, stderr: "error: \"file//[redacted]\" has no colon after its scheme: an address begins file://[redacted]\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve storage add --help\n"}},
		{args: []string{"register", "s3/KEY:PRIVATE/SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"s3/[redacted]\" may hold a credential, so it is not read as a path\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve register --help\n"}},
		{args: []string{"show", "work/data//me@example.org:PRIVATE/SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"work/data//[redacted]\" may hold a credential, so it is not read as a path\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve show --help\n"}},
		{args: []string{"inventory", "import", "work", "//KEY:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"//[redacted]\" may hold a credential, so it is not read as a path\n  to name a local folder: type it with ./ before it, or its full path\n  see: varve inventory import --help\n"}},
		{args: []string{"ls", "KEY:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"[redacted]@bucket\" is not a TARGET\n  see: varve ls --help\n"}},
		{args: []string{"storage", "show", "KEY:SECRET@bucket"}, want: commandRun{exit: 2, stderr: "error: \"[redacted]@bucket\" is not a STORAGE\n  see: varve storage show --help\n"}},
		{args: []string{"inventory", "show", "https://u:SECRET@h/x?view=full"}, want: commandRun{exit: 2, stderr: "error: \"https://[redacted]@h/x?view=full\" is not an INVENTORY (inv_…)\n  see: varve inventory show --help\n"}},
		{args: []string{"show", "s3://u:SECRET@bucket/x?view=full#frag"}, want: commandRun{exit: 1, stderr: "error: s3://[redacted]@bucket/x?view=full#frag names no Bucket of this record\n"}, storage: "s3://[redacted]@bucket/x?view=full#frag"},
		{args: []string{"show", "s3://u:SECRET@bucket/x"}, want: commandRun{exit: 1, stderr: "error: s3://[redacted]@bucket/x names no Bucket of this record\n"}, storage: "s3://[redacted]@bucket/x"},
		{args: []string{"show", "s3://u:PRIVATE/p@bucket/x"}, want: commandRun{exit: 1, stderr: "error: s3://[redacted] names no Bucket of this record\n"}, storage: "s3://[redacted]"},
		{args: []string{"show", "s3://[red/private@bucket/key"}, want: commandRun{exit: 1, stderr: "error: s3://[red/private@bucket/key names no Bucket of this record\n  to add it: varve storage add 's3://[red' --s3-region REGION\n"}, storage: "s3://[red/private@bucket/key"},
		{args: []string{"show", "s3://bucket/x?view=full"}, want: commandRun{exit: 1, stderr: "error: s3://bucket/x?view=full names no Bucket of this record\n  to add it: varve storage add s3://bucket --s3-region REGION\n"}, storage: "s3://bucket/x?view=full"},
	} {
		server, stand := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage": {ok(`{"items": [], "total": 0, "next_cursor": null}`)},
		})

		got := runAgainstOn(t, posixHost(), server, c.args...)
		got.check(t, c.want)

		gotJSON := runAgainstOn(t, posixHost(), server, append(c.args, "-o", "json")...)
		sentence, _, _ := strings.Cut(strings.TrimPrefix(c.want.stderr, "error: "), "\n")
		wantJSON := `{"error": {"code": "INVALID_REQUEST", "message": ` + strconv.Quote(sentence) + `, "details": {}, "request_id": null}}`
		if c.storage != "" {
			wantJSON = `{"error": {"code": "STORAGE_NOT_FOUND", "message": ` + strconv.Quote(sentence) + `, "details": {"storage": ` + strconv.Quote(c.storage) + `}, "request_id": null}}`
		}
		if gotJSON.exit != c.want.exit || gotJSON.stdout != "" || !sameJSON(t, gotJSON.stderr, wantJSON) {
			t.Errorf("%q -o json: %+v; want exit %d and %s", c.args, gotJSON, c.want.exit, wantJSON)
		}

		for _, run := range []commandRun{got, gotJSON} {
			if strings.Contains(run.stdout+run.stderr, "SECRET") {
				t.Errorf("%q printed the password: %+v", c.args, run)
			}
		}
		if c.want.exit == exitUsage && len(stand.sent) != 0 {
			t.Errorf("%q sent %d requests, want none", c.args, len(stand.sent))
		}
	}
}

// FuzzReadTarget reads any word as a TARGET on a Unix and on a Windows
// grammar. A word is refused as a mistake of the command line or read in
// one form, and what a form holds is what that form promises: a URI keeps
// its scheme and rest, HEAD:REST names a slug or an ID, and a path on this
// machine is absolute, clean, and reads again as itself.
func FuzzReadTarget(f *testing.F) {
	for _, word := range []string{
		"data", "./a:b", "lab/./x/..//atlas/", "/mnt/work", "../up", "work:", "work:x:y",
		"devbox:/mnt/work", "fs_d6jc2s8fctc5g3p2m7g0:", "s3://bucket/key", "file:///abs/path",
		"", "s3:bucket/x", "file:x", "c:atlas", "Work:x", "inv_d6jd41gfctc5g3p2m7j0:x",
		"ca_d6jc2tgfctc5g3p2m7h0:", "foo://x", "ftp://x", "file://relative/path", "file:///abs/./path/",
		`C:\work\child`, `c:/work/./x/../y\\`, "child", "c:child", `\top`, `\\Server\Share\a`,
		"//server/share/a/b", "d:child", `\\server`, `\\server\`, "//server", `\\`, "file:///c:/work/x",
		"https://u:p?x@h/a", "https://u:p?x/y@h/a#f", "ftp://h/x?to=a@b", "https://h?to=a@b/c", "s3://u:p/w@b/k?q#f",
	} {
		f.Add(word)
	}

	f.Fuzz(func(t *testing.T, word string) {
		checkTarget(t, unixGrammar(), word)
		checkTarget(t, windowsGrammar(), word)
	})
}

func checkTarget(t *testing.T, g grammar, word string) {
	typed, err := g.read(word)
	if err != nil {
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Fatalf("windows=%v read(%q) = %v, want a mistake of the command line", g.windows, word, err)
		}
		if typed != (typedTarget{}) {
			t.Fatalf("windows=%v read(%q) refused with %v but returned %+v", g.windows, word, err, typed)
		}
		return
	}
	if typed.word != word {
		t.Fatalf("windows=%v read(%q) kept the word %q", g.windows, word, typed.word)
	}

	switch typed.form {
	case formURI:
		if word != typed.scheme+"://"+typed.rest {
			t.Fatalf("windows=%v read(%q) = scheme %q rest %q, which do not spell the word", g.windows, word, typed.scheme, typed.rest)
		}
		_, _, isKnown := storage.ProtocolOrAlias(typed.scheme)
		switch {
		case isKnown:
		case typed.scheme == "file":
			checkLocal(t, g, word, typed.local)
		default:
			t.Fatalf("windows=%v read(%q) accepted the scheme %q", g.windows, word, typed.scheme)
		}
	case formLocal:
		checkLocal(t, g, word, typed.local)
	case formHeadRest:
		if word != typed.head+":"+typed.tail {
			t.Fatalf("windows=%v read(%q) = head %q tail %q, which do not spell the word", g.windows, word, typed.head, typed.tail)
		}
		if storage.ReservedTargetHead(typed.head) || !(idShape.MatchString(typed.head) || slugShape.MatchString(typed.head)) {
			t.Fatalf("windows=%v read(%q) accepted the head %q", g.windows, word, typed.head)
		}
	default:
		t.Fatalf("windows=%v read(%q) has no form: %+v", g.windows, word, typed)
	}
}

// checkLocal requires local to be absolute and clean, and to read again
// as the same path on this machine.
func checkLocal(t *testing.T, g grammar, word, local string) {
	clean := cleanSlashPath(local)
	if g.windows {
		clean = fileuri.CleanWindowsPath(local)
	}
	if !g.isAbsolute(local) || clean != local {
		t.Fatalf("windows=%v read(%q) = local %q, which is not absolute and clean", g.windows, word, local)
	}

	again, err := g.read(local)
	if err != nil || again.form != formLocal || again.local != local {
		t.Fatalf("windows=%v read(%q) = local %q, which reads again as %+v, %v", g.windows, word, local, again, err)
	}
}

// FuzzDisplayWord prints any word as displayWord does, and no byte of
// what may be a secret is ever shown. Of a URI, the bytes markSecrets
// names are marked: each is replaced by DEL, which no other part
// holds, and the word must print as it did, with no DEL in it. And the
// bytes it reports printed as typed begin what it prints.
func FuzzDisplayWord(f *testing.F) {
	for _, word := range []string{
		"data", "work:x", "http://example.com/atlas", "s3://bucket/key", "file:///abs/path",
		"https://h/x?sig=T", "https://h/x?email=a@private.example", "https://h/x#to=a@private.example",
		"https://h/x?mail=a@PRIVATE", "https://h?to=a@example.com&token=PRIVATE",
		"https://h#to=a@example.com&token=PRIVATE", "https://h?to=a@b/c", "ftp://h/x?to=a@b",
		"https://u:p@h/x?sig=T", "https://u:p/w@h/a#frag", "https://u:p?x@h/a", "https://u:p#x@h/a?sig=T",
		"https://u:p?x/y@h/a#frag", "https://u:p@h:8080?sig=T", "https://u:PRIVATE@h/x",
		"HTTPS://u:p@h/x?sig=PRIVATE", "http://name:pass@localhost/?token=EXAMPLE",
		"file://u:p@h/x?sig=PRIVATE", "file://u:PRIVATE@h/x", "s3://name:pass@bucket/x?sig=DEMO#frag",
		"s3://u:p@bucket/x?sig=PRIVATE", "s3://u:p/w@b/k?q#f", "s3://name:PRIVATE/foo@bucket/key",
		"s3://name:PASS/word@bucket/key", "s3://u:PRIVATE@bucket", "s3://[red/private@bucket/key",
		"s3://[red/word@bucket/key", "s3://bucket/key?sig=PRIVATE", "https://[::1]:8443/x?sig=T",
		"https://[fe80::1%25eth0]/x?sig=T", "https://u:p@[fe80::1%25eth0]/x",
	} {
		f.Add(word)
	}

	f.Fuzz(func(t *testing.T, word string) {
		shown, kept := redacted(word)
		if kept < 0 || kept > len(word) || !strings.HasPrefix(shown, word[:kept]) {
			t.Fatalf("redacted(%q) = %q, %d, which does not begin with the bytes it keeps", word, shown, kept)
		}
		if !uriShape.MatchString(word) || strings.ContainsRune(word, '\x7f') {
			return
		}

		marked := markSecrets(word)
		again, againKept := redacted(marked)
		if again != shown || againKept != kept || strings.ContainsRune(again, '\x7f') {
			t.Fatalf("redacted(%q) = %q, %d, but with its secret marked, %q, it is %q, %d", word, shown, kept, marked, again, againKept)
		}
	})
}

// markSecrets replaces each user-information byte in the authority with DEL.
func markSecrets(word string) string {
	scheme, rest, _ := strings.Cut(word, "://")
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return word
	}
	return scheme + "://" + strings.Repeat("\x7f", at) + rest[at:]
}
