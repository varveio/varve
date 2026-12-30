// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/cli/clicontract"
	"github.com/varveio/varve/internal/testtemp"
)

func TestWriteOwnedReplacesOnlyItsOwnPages(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "cli", "gone.md")
	handWritten := filepath.Join(dir, "notes.md")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte(generatedMarker+" from x. DO NOT EDIT. -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(handWritten, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{"cli/new.md": generatedMarker + " from y. DO NOT EDIT. -->\n"}

	if err := writeOwned(dir, pages); err == nil {
		t.Fatal("writeOwned wrote into a folder that holds a page it did not make")
	}
	for _, path := range []string{stale, handWritten} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("a refused generation changed %s: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "cli", "new.md")); !os.IsNotExist(err) {
		t.Fatalf("a refused generation wrote a page: %v", err)
	}

	if err := os.Remove(handWritten); err != nil {
		t.Fatal(err)
	}
	if err := writeOwned(dir, pages); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the page no longer made is still there: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "cli", "new.md"))
	if err != nil || string(got) != pages["cli/new.md"] {
		t.Fatalf("new.md = %q, %v; want %q", got, err, pages["cli/new.md"])
	}
}

func TestWriteOwnedRefusesAnEntryThatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	handWritten := filepath.Join(dir, "b.md")
	testtemp.Symlink(t, filepath.Join(dir, "nowhere"), filepath.Join(dir, "a.md"))
	if err := os.WriteFile(handWritten, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{"b.md": generatedMarker + " from y. DO NOT EDIT. -->\n"}

	if err := writeOwned(dir, pages); err == nil {
		t.Fatal("writeOwned wrote into a folder that holds a dangling symlink")
	}
	got, err := os.ReadFile(handWritten)
	if err != nil || string(got) != "# Notes\n" {
		t.Fatalf("a refused generation changed b.md: %q, %v", got, err)
	}
}

func TestWriteOwnedMakesAnAbsentFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reference")
	pages := map[string]string{"cli/new.md": generatedMarker + " from y. DO NOT EDIT. -->\n"}

	if err := writeOwned(dir, pages); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cli", "new.md")); err != nil {
		t.Fatal(err)
	}
}

// TestReferenceLinksACommandToItsRules checks that a command's page ends
// with a link to its rules file under the heading Rules when it has one,
// and has no such heading when it has none.
func TestReferenceLinksACommandToItsRules(t *testing.T) {
	pages := contractPages(t)

	link := "\n## Rules\n\n[The rules of `varve storage add`](../../../api/v1/spec/cli/commands/storage-add.md).\n"
	if !strings.Contains(pages["cli/storage-add.md"], link) {
		t.Errorf("cli/storage-add.md does not link its rules:\n%s", pages["cli/storage-add.md"])
	}
	if strings.Contains(pages["cli/storage.md"], "\n## Rules\n") {
		t.Errorf("cli/storage.md links rules it does not have:\n%s", pages["cli/storage.md"])
	}
}

func TestReferenceCreditsContractSources(t *testing.T) {
	pages := contractPages(t)

	for _, check := range []struct {
		page string
		text string
	}{
		{"cli/storage-add.md", "[`api/v1/cli/commands/storage-add.yaml`](../../../api/v1/cli/commands/storage-add.yaml)"},
		{"cli/storage-add.md", "[`api/v1/cli/flags.yaml`](../../../api/v1/cli/flags.yaml)"},
		{"cli/storage-add.md", "[`api/v1/cli/global_flags.yaml`](../../../api/v1/cli/global_flags.yaml)"},
		{"cli/storage-add.md", "Change these sources, not this page."},
		{"errors.md", "\n## NOT_A_DATA_TOOL\n"},
		{"errors.md", "The words are in [`reserved.yaml`](../../api/v1/cli/reserved.yaml)."},
		{"errors.md", "[`api/v1/cli/reserved.yaml`](../../api/v1/cli/reserved.yaml)"},
		{"api.md", "[`protocols.json`](../../api/v1/protocols.json)"},
	} {
		if !strings.Contains(pages[check.page], check.text) {
			t.Errorf("%s is missing %q", check.page, check.text)
		}
	}
}

// TestReferenceLinkTargets checks freshly rendered pages against each other
// and the checkout, including the stability page generated from prose.
func TestReferenceLinkTargets(t *testing.T) {
	const root = "../../.."
	dir := t.TempDir()
	if err := runReference(root+"/api/v1/cli.yaml", root+"/api/v1/openapi.yaml", dir); err != nil {
		t.Fatal(err)
	}
	links := regexp.MustCompile(`\]\(([^)# ]+)(?:#[^)]*)?\)`)
	err := fs.WalkDir(os.DirFS(dir), ".", func(page string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join(dir, page))
		if err != nil {
			return err
		}
		for _, link := range links.FindAllStringSubmatch(string(data), -1) {
			if strings.Contains(link[1], "://") {
				continue
			}
			target := filepath.Join(filepath.Dir(page), filepath.FromSlash(link[1]))
			file := filepath.Join(dir, target)
			if !filepath.IsLocal(target) {
				file = filepath.Join(root, "docs/reference", target)
			}
			switch filepath.ToSlash(filepath.Clean(file)) {
			case root + "/api/v1/cli.yaml", root + "/api/v1/openapi.yaml":
				t.Errorf("%s links to a machine-readable bundle: %s", page, link[1])
			default:
				if _, err := os.Stat(file); err != nil {
					t.Errorf("%s: %s: %v", page, link[1], err)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReferenceNamesTheFeaturesACommandReaches(t *testing.T) {
	pages := contractPages(t)

	if !strings.Contains(pages["cli/patterns.md"], "\nNeeds a server that lists `path-patterns`.\n") {
		t.Errorf("cli/patterns.md does not say which feature it needs:\n%s", pages["cli/patterns.md"])
	}
	if !hasRow(pages["cli/find.md"], "| `--group-by KEY` |", "Needs a server that lists `query.groups`. |") {
		t.Errorf("cli/find.md does not say which feature --group-by needs:\n%s", pages["cli/find.md"])
	}
}

func TestReferenceKeepsAnArgumentRowWhole(t *testing.T) {
	pages := contractPages(t)

	if !hasRow(pages["cli/storage-add.md"], "| `PATH\\|URI` |", "or the URI of a bucket, container, or remote filesystem |") {
		t.Errorf("cli/storage-add.md splits the PATH|URI row:\n%s", pages["cli/storage-add.md"])
	}
}

// contractPages renders the reference pages of the repository's contracts.
func contractPages(t *testing.T) map[string]string {
	t.Helper()
	spec, err := clicontract.Load("../../../api/v1/cli.yaml")
	if err != nil {
		t.Fatal(err)
	}
	api, err := loadAPI("../../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}

	rules, err := commandRules(spec, "../../../api/v1/spec/cli")
	if err != nil {
		t.Fatal(err)
	}

	pages, err := referencePages(spec, api, rules)
	if err != nil {
		t.Fatal(err)
	}

	return pages
}

// hasRow reports whether one line of page begins with start and ends with
// end.
func hasRow(page, start, end string) bool {
	for line := range strings.Lines(page) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, start) && strings.HasSuffix(line, end) {
			return true
		}
	}

	return false
}
