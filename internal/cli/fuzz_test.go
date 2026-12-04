// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
)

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
		switch typed.scheme {
		case "s3", "gs", "az":
		case "file":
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
		if storage.ReservedSlug(typed.head) || !(idShape.MatchString(typed.head) || slugShape.MatchString(typed.head)) {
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
