// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package docs

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// british matches the British spellings that have crept into Varve's own text.
// It is a list of the ones seen, not a dictionary: add a word when one gets through.
var british = regexp.MustCompile(`(?i)\b(?:` +
	`(?:colou|behaviou|favou|honou|neighbou|flavou|labou)r\w*|` +
	`(?:cancel|label|model|travel|total|dial|signal|marshal)l(?:ed|ing)|` +
	`(?:recogn|summar|organ|normal|initial|serial|capital|parenthes|synchron|optim|custom|author|categor|priorit|standard|general|visual|final|util|material|sanit|canonical|character|minim|maxim)is(?:e[sd]?|ing|ations?)|` +
	`analys(?:e|ed|ing)|practis(?:ed|ing)|catalogue[sd]?|artefacts?|cent(?:re[sd]?|ring)|grey|licences?|` +
	`judgement|whilst|amongst|learnt|(?:mis)?spelt` +
	`)\b`)

// britishAllowed are spellings that are not Varve's to choose.
var britishAllowed = []string{
	"--colour",        // the example of a flag Varve does not have
	"aria-labelledby", // the HTML attribute
	// The inventory statuses a version 1 record stores, quoted as values,
	// which migration 2 respells.
	"'cancelled'", "'cancelling'", `"cancelled"`, `"cancelling"`, "`cancelled`", "`cancelling`",
}

// TestAmericanSpelling fails on a British spelling in Varve's own text: the
// pages, the contract sources, and the Go and UI source with their comments
// and tests. AGENTS.md and style.md state the rule.
func TestAmericanSpelling(t *testing.T) {
	roots := []string{"../docs", "../api/v1", "../cmd", "../internal", "../ui/src", "../acceptance", "../scripts"}
	top, err := filepath.Glob("../*.md")
	if err != nil {
		t.Fatal(err)
	}
	text := []string{".md", ".go", ".ts", ".tsx", ".css", ".yaml", ".yml", ".sql", ".txtar", ".sh", ".txt"}

	check := func(name string) {
		file, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()

		lines := bufio.NewScanner(file)
		lines.Buffer(nil, 1<<20)
		for number := 1; lines.Scan(); number++ {
			line := lines.Text()
			for _, allowed := range britishAllowed {
				line = strings.ReplaceAll(line, allowed, "")
			}
			if word := british.FindString(line); word != "" {
				t.Errorf("%s:%d: %q is British spelling; Varve writes American English", name, number, word)
			}
		}
		if err := lines.Err(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	for _, name := range top {
		check(name)
	}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "node_modules" {
					return fs.SkipDir
				}
				return nil
			}
			// This file names the words it looks for.
			if slices.Contains(text, filepath.Ext(name)) && filepath.Base(name) != "spelling_test.go" {
				check(name)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
