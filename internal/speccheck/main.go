// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command speccheck compares literal and scope-word counts across a contract rewrite.
package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
)

var (
	upperWord   = regexp.MustCompile(`\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*\b`)
	exitFigure  = regexp.MustCompile(`(?i)\bexits?[[:space:]]+([0-9]+)\b`)
	quotation   = regexp.MustCompile(`("(?:\\.|[^"\\])*"|“[^”]*”|‘(?:\pL’\pL|[^’])*’)|(?:^|[[:space:]([{])('(?:\pL'\pL|[^'])*')`)
	scopeWord   = regexp.MustCompile(`(?i)\b(?:every|each|all|only|never|no|none|any|always|wherever|whenever|whatever|unless|except|before|after|first|otherwise|at\s+most|at\s+least|begins\s+with|ends\s+with)\b`)
	destination = regexp.MustCompile(`\]\([^()\s]*\)`)
	fence       = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	ticks       = regexp.MustCompile("`+")
)

type counts map[string]int

// Code spans close on a backtick run of exactly the opening length.
// Keep their source bytes, including soft line breaks. Fences and blank
// lines end an inline block, and a span cannot cross a file boundary.
func countSpans(block string, literals counts) {
	runs := ticks.FindAllStringIndex(block, -1)
	for i := 0; i < len(runs); i++ {
		start := runs[i]
		// Outside code a backslash escapes a backtick.
		pos := start[0]
		for pos > 0 && block[pos-1] == '\\' {
			pos--
		}
		if (start[0]-pos)%2 == 1 {
			start[0]++
		}
		if start[0] == start[1] {
			continue
		}
		for j := i + 1; j < len(runs); j++ {
			end := runs[j]
			if end[1]-end[0] == start[1]-start[0] {
				literals["code "+block[start[1]:end[0]]]++
				i = j
				break
			}
		}
	}
}

func codeSpans(body string, literals counts) {
	var block strings.Builder
	flush := func() {
		countSpans(block.String(), literals)
		block.Reset()
	}
	var delimiter string
	for line := range strings.SplitAfterSeq(body, "\n") {
		m := fence.FindStringSubmatch(line)
		if delimiter != "" {
			if m != nil && strings.HasPrefix(m[1], delimiter) && strings.TrimSpace(line[len(m[0]):]) == "" {
				delimiter = ""
			}
		} else if m != nil && (m[1][0] != '`' || !strings.Contains(line[len(m[0]):], "`")) {
			flush()
			delimiter = m[1]
		} else if strings.TrimSpace(line) == "" {
			flush()
		} else {
			block.WriteString(line)
		}
	}
	flush()
}

type inventory struct {
	literals counts
	scope    counts
}

func (c inventory) read(body string) {
	codeSpans(body, c.literals)
	for _, word := range upperWord.FindAllString(body, -1) {
		if strings.Contains(word, "_") || apierr.IsKnownCode(apierr.Code(word)) {
			c.literals["error "+word]++
		}
	}
	for _, m := range exitFigure.FindAllStringSubmatch(body, -1) {
		c.literals["exit "+m[1]]++
	}
	for _, m := range quotation.FindAllStringSubmatch(body, -1) {
		// One of the two groups holds the literal. The other is empty.
		c.literals["quote "+m[1]+m[2]]++
	}
	// Omit inline link destinations when counting scope words in the prose.
	body = destination.ReplaceAllString(body, "]")
	for _, word := range scopeWord.FindAllString(body, -1) {
		c.scope[strings.ToLower(strings.Join(strings.Fields(word), " "))]++
	}
}

func differences(w io.Writer, old, new counts) int {
	keys := maps.Clone(old)
	maps.Copy(keys, new)
	n := 0
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if old[k] != new[k] {
			fmt.Fprintf(w, "%d -> %d  %q\n", old[k], new[k], k)
			n++
		}
	}
	return n
}

func run(args []string, w io.Writer) error {
	sep := slices.Index(args, "--")
	if sep < 2 || sep == len(args)-1 {
		return fmt.Errorf("usage: speccheck REF OLD... -- NEW... (from repository root)")
	}
	old := inventory{counts{}, counts{}}
	new := inventory{counts{}, counts{}}
	for _, name := range args[1:sep] {
		body, err := exec.Command("git", "cat-file", "blob", "--", args[0]+":"+name).Output()
		if err != nil {
			return fmt.Errorf("read %s:%s: %w", args[0], name, err)
		}
		old.read(string(body))
	}
	for _, name := range args[sep+1:] {
		body, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		new.read(string(body))
	}
	n := differences(w, old.literals, new.literals)
	fmt.Fprintf(w, "%d literal differences\n", n)
	q := differences(w, old.scope, new.scope)
	fmt.Fprintf(w, "%d scope-word differences\n", q)
	if n != 0 {
		return fmt.Errorf("contract literals differ")
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
