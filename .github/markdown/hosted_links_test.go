// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package markdown

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
)

// Stop at Markdown delimiters and at backslashes in Go string literals.
var hostedDocURL = regexp.MustCompile("https://varve\\.io/docs[^\\s<>\"'`()\\[\\]\\\\]*")

// TestHostedDocLinks resolves documentation URLs from the checkout alone.
func TestHostedDocLinks(t *testing.T) {
	tree := os.DirFS("../..")
	published, err := readManifest(tree)
	if err != nil {
		t.Fatal(err)
	}

	docs := documents{tree: tree, parsed: map[string]*document{}}
	err = fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "dist":
				return fs.SkipDir
			}
			return nil
		}
		ext := path.Ext(name)
		contract := strings.HasPrefix(name, "api/v1/") && (ext == ".yaml" || ext == ".md")
		manual := strings.HasPrefix(name, "docs/") && ext == ".md"
		ui := strings.HasPrefix(name, "ui/src/") && (ext == ".ts" || ext == ".tsx")
		if name != "README.md" && ext != ".go" && !contract && !manual && !ui {
			return nil
		}

		body, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		for _, match := range hostedDocURL.FindAllIndex(body, -1) {
			address := strings.TrimRight(string(body[match[0]:match[1]]), ".,:;!?")
			if err := docs.checkHosted(published, address); err != nil {
				line := bytes.Count(body[:match[0]], []byte("\n")) + 1
				t.Errorf("%s:%d: %s: %v", name, line, address, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (d documents) checkHosted(published publishedSet, address string) error {
	u, err := url.Parse(address)
	if err != nil {
		return err
	}
	if u.Path != "/docs" && !strings.HasPrefix(u.Path, "/docs/") {
		return nil
	}
	if path.Clean(u.Path) != u.Path {
		return errors.New("use the canonical path without a trailing slash")
	}

	// The site maps docs/guide/X.md to /docs/guide/X, and README.md to
	// its directory's index. The /docs/spec subtree comes from api/v1/spec/.
	base := strings.TrimPrefix(u.Path, "/")
	if base == "docs/spec" || strings.HasPrefix(base, "docs/spec/") {
		base = "api/v1/" + strings.TrimPrefix(base, "docs/")
	}
	for _, name := range []string{base + ".md", base + "/README.md"} {
		if !published.contains(name) {
			continue
		}
		doc, err := d.get(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if u.Fragment != "" && !doc.headings[u.Fragment] {
			return fmt.Errorf("%s has no heading %q", name, u.Fragment)
		}
		return nil
	}
	return fmt.Errorf("no page in %s maps to %s", manifest, u.Path)
}
