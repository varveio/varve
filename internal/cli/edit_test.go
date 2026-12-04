// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

func TestPathMetadataUTF8(t *testing.T) {
	home := service.Home(filepath.Join(t.TempDir(), "record"))
	run := func(args ...string) string {
		t.Helper()
		stdout, stderr, exit := noteSession(t, home)(args...)
		if exit != 0 {
			t.Fatalf("%q: exit %d: %s", args, exit, stderr)
		}
		return stdout
	}

	const description = "café 茶�"
	run("storage", "add", testtemp.ResolvedDir(t), "--slug", "lab", "--no-refresh")
	run("register", "lab:a", "-d", description, "--tag", "team=x", "--attr", "k=v", "--no-refresh")
	shown := run("show", "lab:a", "-o", "json")
	var written struct {
		Description string
	}
	if err := json.Unmarshal([]byte(shown), &written); err != nil {
		t.Fatal(err)
	}
	if got := written.Description; got != description {
		t.Errorf("stored description = %q, want %q", got, description)
	}

	// checkUnchanged checks that lab:a is as it was registered and that
	// lab:b, which every refused register names, was never registered.
	checkUnchanged := func(t *testing.T) {
		t.Helper()
		if got := run("show", "lab:a", "-o", "json"); got != shown {
			t.Errorf("lab:a changed to %s, want %s", got, shown)
		}
		_, stderr, exit := noteSession(t, home)("show", "lab:b")
		if exit == 0 || !strings.Contains(stderr, "is not registered") {
			t.Errorf("show lab:b: exit %d, stderr %q; want lab:b not registered", exit, stderr)
		}
	}

	for _, tc := range []struct{ command, target, flag, form, value string }{
		{"edit", "lab:a", "description", "TEXT", "a\x9bb"},
		{"register", "lab:b", "description", "TEXT", "a\x9bb"},
		{"edit", "lab:a", "tag", "KEY=VALUE", "team=a\x9bb"},
		{"register", "lab:b", "tag", "KEY=VALUE", "te\x9bam=a"},
		{"edit", "lab:a", "remove-tag", "KEY", "te\x9bam"},
		{"edit", "lab:a", "attr", "KEY=VALUE", "k=a\x9bb"},
		{"register", "lab:b", "attr", "KEY=VALUE", "k=a\x9bb"},
		{"edit", "lab:a", "attr-json", "KEY=JSON", "j=\"a\x9bb\""},
		{"register", "lab:b", "attr-json", "KEY=JSON", "j=\"a\x9bb\""},
		{"edit", "lab:a", "remove-attr", "KEY", "k\x9b"},
	} {
		t.Run(tc.command+"/"+tc.flag, func(t *testing.T) {
			stdout, stderr, exit := noteSession(t, home)(tc.command, tc.target, "--"+tc.flag, tc.value)
			want := fmt.Sprintf("error: --%s needs %s, got %q\n  see: varve %s --help\n", tc.flag, tc.form, tc.value, tc.command)
			if exit != 2 || stdout != "" || stderr != want {
				t.Errorf("exit %d, want 2; stdout %q; stderr %q, want %q", exit, stdout, stderr, want)
			}
			checkUnchanged(t)
		})
	}

	file := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(file, []byte("{\"items\":[{\"path\":\"b\",\"description\":\"a\x9bb\"}]}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ test, name, label string }{
		{"file", file, file},
		{"stdin", "-", "standard input"},
	} {
		t.Run("register/"+tc.test, func(t *testing.T) {
			if tc.name == "-" {
				useStdin(t, file)
			}
			stdout, stderr, exit := noteSession(t, home)("register", "lab:", "-f", tc.name)
			want := fmt.Sprintf("error: %s: it is not one JSON object\n  see: varve register --help\n", tc.label)
			if exit != 2 || stdout != "" || stderr != want {
				t.Errorf("exit %d, want 2; stdout %q; stderr %q, want %q", exit, stdout, stderr, want)
			}
			checkUnchanged(t)
		})
	}
}

// useStdin makes the file at name the process's standard input until the
// test ends.
func useStdin(t *testing.T, name string) {
	t.Helper()
	stdin, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() {
		os.Stdin = saved
		stdin.Close()
	})
}
