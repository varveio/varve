// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the README's temporary-index recipe with actual Git blobs. Both
// branches edit the same command, and the tip also changes another fragment.
func TestThreeWayFragmentRebase(t *testing.T) {
	scratch := t.TempDir()
	current := filepath.Join(scratch, "current")
	base := smallCLI
	tip := strings.NewReplacer("Show one", "Show one path", "List all", "List paths").Replace(base)
	main := strings.ReplaceAll(base, "Force once", "Force on this machine")
	for dir, data := range map[string]string{"base": base, "tip": tip, "current": main} {
		tree := splitFixture(t, data)
		if err := writeTrees(filepath.Join(scratch, dir, "api", "v1"), map[string]files{"cli": tree}); err != nil {
			t.Fatal(err)
		}
	}
	// The repository pins LF in its .gitattributes; without the same rule, a
	// Git that converts line endings would write the patched fragments as CRLF.
	if err := os.WriteFile(filepath.Join(current, ".gitattributes"), []byte("* text=auto eol=lf\n"), 0600); err != nil {
		t.Fatal(err)
	}

	git := func(index string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = current
		cmd.Env = append(cmd.Environ(), "GIT_INDEX_FILE="+filepath.Join(scratch, index), "GIT_DIR="+filepath.Join(current, ".git"), "GIT_WORK_TREE="+current)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, data)
		}
		return string(data)
	}
	git("current.index", "init", "-q")
	git("current.index", "add", "--", "api/v1/cli")
	git("patch.index", "--work-tree="+filepath.Join(scratch, "base"), "add", "--", "api/v1/cli")
	old := strings.TrimSpace(git("patch.index", "write-tree"))
	git("patch.index", "read-tree", "--empty")
	git("patch.index", "--work-tree="+filepath.Join(scratch, "tip"), "add", "--", "api/v1/cli")
	patch := git("patch.index", "diff", "--cached", "--full-index", "--binary", old, "--", "api/v1/cli")
	name := filepath.Join(scratch, "fragments.patch")
	if err := os.WriteFile(name, []byte(patch), 0600); err != nil {
		t.Fatal(err)
	}
	git("current.index", "apply", "--3way", name)
	tree, err := loadTree(filepath.Join(current, "api", "v1"), "cli")
	if err != nil {
		t.Fatal(err)
	}
	got, err := bundleContract("cli", tree)
	if err != nil {
		t.Fatal(err)
	}
	if want := bundleHeader("cli") + strings.ReplaceAll(tip, "Force once", "Force on this machine"); got != want {
		t.Fatalf("rebased contract:\n%s", got)
	}
}

func TestRebaseProviderWarning(t *testing.T) {
	repo := t.TempDir()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"internal", "go.mod", "go.sum"} {
		if err := os.Symlink(filepath.Join(root, name), filepath.Join(repo, name)); err != nil {
			t.Skip(err)
		}
	}
	cmd := func(args ...string) string {
		t.Helper()
		c := exec.CommandContext(t.Context(), args[0], args[1:]...)
		c.Dir = repo
		output, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s (%v)", args, output, err)
		}
		return string(output)
	}
	cmd("git", "init", "-q")
	v1 := filepath.Join(repo, "api", "v1")
	if err := os.MkdirAll(filepath.Join(v1, "providers"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"cli.yaml": smallCLI, "openapi.yaml": smallAPI, "providers/example.yaml": "old\n"} {
		if err := os.WriteFile(filepath.Join(v1, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cmd("git", "add", "api/v1")
	commit := func() {
		cmd("git", "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "fixture")
	}
	commit()
	base := strings.TrimSpace(cmd("git", "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(v1, "providers/example.yaml"), []byte("edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd("git", "add", "api/v1/providers")
	commit()
	tip := strings.TrimSpace(cmd("git", "rev-parse", "HEAD"))
	cmd("git", "checkout", "-q", "--detach", base)
	for _, tc := range []struct {
		ref  string
		warn bool
	}{{base, false}, {tip, true}} {
		out := cmd("bash", filepath.Join(root, "internal/contracttool/rebase.sh"), tc.ref)
		if strings.Contains(out, "api/v1/providers/") != tc.warn {
			t.Errorf("warning for %s: %q", tc.ref, out)
		}
	}
}
