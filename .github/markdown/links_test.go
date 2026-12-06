// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package markdown checks link destinations against the published documents
// list.
package markdown

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// manifest lists the published documents, one tree-relative file or
// directory per line; a directory entry ends with a slash.
const manifest = "docs/published.txt"

var (
	reference      = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*(<[^>]+>|\S+)`)
	referenceLabel = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:[ \t]*$`)
	continuation   = regexp.MustCompile(`^[ \t]*(<[^>]+>|\S+)`)
	fenceStart     = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	codeSpan       = regexp.MustCompile("`+[^`]+`+")
	atxHeading     = regexp.MustCompile(`^ {0,3}#{1,6}(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	explicitAnchor = regexp.MustCompile(`<[a-zA-Z][^>]*\s(?:id|name)\s*=\s*["']([^"']+)["']`)
	headingLink    = regexp.MustCompile(`!?\[([^\]]*)\](?:\([^)]*\)|\[[^\]]*\])`)
	htmlTag        = regexp.MustCompile(`<[^>]+>`)
)

// TestRelativeLinks checks every exported Markdown file's local link
// destinations. A published document may link only to published Markdown, to
// an exported file or directory, and to a heading or explicit anchor that
// exists in its Markdown target. Other exported Markdown must name exported
// files. External URLs are not fetched.
func TestRelativeLinks(t *testing.T) {
	tree := os.DirFS(path.Join("..", ".."))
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
			case ".git", "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(path.Ext(name), ".md") {
			return nil
		}

		doc, err := docs.get(name)
		if err != nil {
			return err
		}
		for _, link := range doc.links {
			if err := docs.check(published, name, link.target); err != nil {
				t.Errorf("%s:%d: %q: %v", name, link.line, link.target, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// publishedSet holds the manifest's file and directory entries.
type publishedSet []string

func readManifest(tree fs.FS) (publishedSet, error) {
	body, err := fs.ReadFile(tree, manifest)
	if err != nil {
		return nil, err
	}

	var entries publishedSet
	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	for scanner.Scan() {
		entry := scanner.Text()
		if entry == "" || !fs.ValidPath(strings.TrimSuffix(entry, "/")) {
			return nil, fmt.Errorf("%s: invalid entry %q", manifest, entry)
		}
		entries = append(entries, entry)
	}
	return entries, scanner.Err()
}

func (p publishedSet) contains(name string) bool {
	for _, entry := range p {
		directory := strings.TrimSuffix(entry, "/") + "/"
		if name == entry || strings.HasPrefix(name, directory) {
			return true
		}
	}
	return false
}

type link struct {
	line   int
	target string
}

type document struct {
	links    []link
	anchors  map[string]bool
	headings map[string]bool
}

// documents parses each Markdown file in the tree at most once.
type documents struct {
	tree   fs.FS
	parsed map[string]*document
}

func (d documents) get(name string) (*document, error) {
	if doc, ok := d.parsed[name]; ok {
		return doc, nil
	}
	body, err := fs.ReadFile(d.tree, name)
	if err != nil {
		return nil, err
	}
	doc := parse(string(body))
	d.parsed[name] = doc
	return doc, nil
}

// check resolves target from the document source. Only a published source
// is held to the published set and to fragments.
func (d documents) check(published publishedSet, source, target string) error {
	parsed, err := url.Parse(strings.Trim(target, "<>"))
	if err != nil {
		return err
	}
	if parsed.IsAbs() || parsed.Host != "" {
		return nil
	}
	strict := published.contains(source)

	name := source
	if parsed.Path != "" {
		name = path.Join(path.Dir(source), parsed.Path)
		if strings.HasPrefix(parsed.Path, "/") {
			name = strings.TrimPrefix(path.Clean(parsed.Path), "/")
		}
		if name == "" || !fs.ValidPath(name) {
			return errors.New("destination is outside the exported tree")
		}
	}
	info, err := fs.Stat(d.tree, name)
	if err != nil {
		return err
	}
	if !strict || info.IsDir() || !strings.EqualFold(path.Ext(name), ".md") {
		return nil
	}

	if !published.contains(name) {
		return fmt.Errorf("%s is not in %s", name, manifest)
	}
	if parsed.Fragment == "" {
		return nil
	}
	doc, err := d.get(name)
	if err != nil {
		return err
	}
	if doc.anchors[parsed.Fragment] {
		return nil
	}

	return fmt.Errorf("%s has no heading or anchor %q", name, parsed.Fragment)
}

// parse collects a document's link destinations and the fragments it
// defines: heading identifiers, numbered as GitHub numbers duplicates, and
// HTML id or name attributes outside HTML comments. A reference definition's
// or an inline link's destination may be on the line after its label. Fenced
// code is ignored, and a fence marker inside an HTML comment opens none.
func parse(body string) *document {
	doc := &document{anchors: map[string]bool{}, headings: map[string]bool{}}
	var fence string
	var bareLabel, openLink, inComment bool
	for index, line := range strings.Split(body, "\n") {
		labelAbove, linkAbove := bareLabel, openLink
		bareLabel, openLink = false, false
		if match := fenceStart.FindStringSubmatch(line); match != nil && !inComment {
			switch {
			case fence == "":
				fence = match[1]
			case strings.HasPrefix(match[1], fence) && strings.TrimSpace(line[len(match[0]):]) == "":
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		if match := continuation.FindStringSubmatch(line); labelAbove && match != nil {
			doc.links = append(doc.links, link{line: index + 1, target: match[1]})
			continue
		}
		if target := destination(line); linkAbove && target != "" {
			doc.links = append(doc.links, link{line: index + 1, target: target})
		}

		if match := atxHeading.FindStringSubmatch(line); match != nil && !inComment {
			doc.addHeading(match[1])
		}
		line = codeSpan.ReplaceAllString(line, "")
		bareLabel = referenceLabel.MatchString(line)
		var visible string
		visible, inComment = uncommented(line, inComment)
		for _, match := range explicitAnchor.FindAllStringSubmatch(visible, -1) {
			doc.anchors[match[1]] = true
		}

		var targets []string
		targets, openLink = inlineTargets(line)
		for _, match := range reference.FindAllStringSubmatch(line, -1) {
			targets = append(targets, match[1])
		}
		for _, target := range targets {
			doc.links = append(doc.links, link{line: index + 1, target: target})
		}
	}
	return doc
}

// addHeading records the identifier of a heading, numbered as GitHub numbers
// a duplicate.
func (d *document) addHeading(text string) {
	base := slug(text)
	id := base
	for n := 1; d.anchors[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	d.anchors[id] = true
	d.headings[id] = true
}

// uncommented returns the parts of line outside HTML comments, given whether
// a comment is open at its start, and reports whether one is open at its end.
func uncommented(line string, inComment bool) (string, bool) {
	var visible strings.Builder
	for line != "" {
		if inComment {
			end := strings.Index(line, "-->")
			if end < 0 {
				return visible.String(), true
			}
			line = line[end+len("-->"):]
			inComment = false
			continue
		}

		start := strings.Index(line, "<!--")
		if start < 0 {
			visible.WriteString(line)
			break
		}
		visible.WriteString(line[:start])
		line = line[start+len("<!--"):]
		inComment = true
	}
	return visible.String(), inComment
}

// inlineTargets returns the destinations of the inline links on line, and
// reports whether its last link opens with no destination, which then
// continues on the next line.
func inlineTargets(line string) ([]string, bool) {
	var targets []string
	for {
		start := strings.Index(line, "](")
		if start < 0 {
			return targets, false
		}
		line = line[start+len("]("):]
		if strings.TrimSpace(line) == "" {
			return targets, true
		}
		if target := destination(line); target != "" {
			targets = append(targets, target)
		}
	}
}

// destination reads the inline link destination that starts text after
// optional blanks: either text in angle brackets, or a run without blanks
// whose parentheses balance, ended by an unmatched closing parenthesis.
func destination(text string) string {
	text = strings.TrimLeft(text, " \t")
	if strings.HasPrefix(text, "<") {
		end := strings.IndexByte(text, '>')
		if end < 0 {
			return ""
		}
		return text[:end+1]
	}

	depth := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ', '\t':
			return text[:i]
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return text[:i]
			}
			depth--
		}
	}
	return text
}

// slug derives GitHub's heading identifier from the heading's visible text:
// lower case, letters, marks, numbers, hyphens and underscores kept, and
// each space made a hyphen.
func slug(heading string) string {
	text := headingLink.ReplaceAllString(heading, "$1")
	text = htmlTag.ReplaceAllString(text, "")

	var id strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.IsLetter(r), unicode.IsMark(r), unicode.IsNumber(r), r == '-', r == '_':
			id.WriteRune(r)
		case r == ' ':
			id.WriteRune('-')
		}
	}
	return id.String()
}
