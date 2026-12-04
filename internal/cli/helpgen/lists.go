// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/cli/clicontract"
)

// The lines of root_help and of the topics that the contract's rows
// replace, each a whole line.
const (
	startHereMarker     = "{{start_here}}"
	commandsMarker      = "{{commands}}"
	outputFormatsMarker = "{{output_formats}}"
	exitCodesMarker     = "{{exit_codes}}"
	environmentMarker   = "{{environment}}"
)

// rootPage is root_help with the rows of start_here and the top-level
// commands in place of their markers.
func rootPage(spec *clicontract.Contract) (string, error) {
	start, err := startHereBlock(spec)
	if err != nil {
		return "", err
	}
	commands, err := commandsBlock(spec)
	if err != nil {
		return "", err
	}

	page, uses, err := replaceLines(spec.RootHelp, map[string]string{
		startHereMarker: start,
		commandsMarker:  commands,
	})
	if err == nil {
		err = knownMarkers(page)
	}
	if err != nil {
		return "", fmt.Errorf("root_help: %w", err)
	}
	for _, marker := range []string{startHereMarker, commandsMarker} {
		if uses[marker] != 1 {
			return "", fmt.Errorf("root_help: want one line %s, have %d", marker, uses[marker])
		}
	}

	return page, nil
}

// startHereBlock lists the rows of start_here, each help four spaces
// after the longest example. There is at least one row, and each has an
// example and either a help or the summary of a command, not both.
func startHereBlock(spec *clicontract.Contract) (string, error) {
	if len(spec.StartHere) == 0 {
		return "", fmt.Errorf("start_here: want at least one row")
	}

	width := 0
	for _, s := range spec.StartHere {
		width = max(width, len(s.Example))
	}

	var lines []string
	for i, s := range spec.StartHere {
		if strings.TrimSpace(s.Example) == "" {
			return "", fmt.Errorf("start_here row %d: want an example", i+1)
		}
		if (s.Help == "") == (s.SummaryOf == "") {
			return "", fmt.Errorf("start_here %s: want a help or the summary of a command, not both", s.Example)
		}
		help := s.Help
		if s.SummaryOf != "" {
			c, ok := spec.Command(s.SummaryOf)
			if !ok {
				return "", fmt.Errorf("start_here %s: %q is not a command", s.Example, s.SummaryOf)
			}
			help = c.Summary
		}
		if strings.TrimSpace(help) == "" {
			return "", fmt.Errorf("start_here %s: want a help that is not blank", s.Example)
		}
		lines = append(lines, fmt.Sprintf("  %-*s    %s", width, s.Example, help))
	}

	return strings.Join(lines, "\n"), nil
}

// commandsBlock lists the top-level commands that are not unlisted under
// each group's title, in the order of the commands, with each summary
// four spaces after the longest name of its group. Every top-level
// command, listed or not, names one of the groups, and no group is
// named twice.
func commandsBlock(spec *clicontract.Contract) (string, error) {
	groups := map[string]bool{}
	for _, g := range spec.Groups {
		if groups[g.ID] {
			return "", fmt.Errorf("groups: %s is there twice", g.ID)
		}
		groups[g.ID] = true
	}

	listed := map[string][]clicontract.Command{}
	for _, c := range spec.Commands {
		if strings.Contains(c.Name, " ") {
			continue
		}
		if !groups[c.Group] {
			return "", fmt.Errorf("command %s: group %q is not one of groups", c.Name, c.Group)
		}
		if !c.Unlisted {
			listed[c.Group] = append(listed[c.Group], c)
		}
	}

	var blocks []string
	for _, g := range spec.Groups {
		width := 0
		for _, c := range listed[g.ID] {
			width = max(width, len(c.Name))
		}
		lines := []string{g.Title + ":"}
		for _, c := range listed[g.ID] {
			lines = append(lines, fmt.Sprintf("  %-*s    %s", width, c.Name, c.Summary))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}

	return strings.Join(blocks, "\n\n"), nil
}

// topicPages are the topics with the rows of output_formats, exit_codes
// and environment in place of their markers. Each marker is the whole
// line of one topic. A {{ left in a topic or in the description of a
// command, a marker generation does not know, is an error.
func topicPages(spec *clicontract.Contract) (map[string]string, error) {
	var formats, codes, variables []row
	for _, f := range spec.OutputFormats {
		formats = append(formats, row{f.Name, f.Help})
	}
	for _, c := range spec.ExitCodes {
		codes = append(codes, row{strconv.Itoa(c.Code), c.Help})
	}
	for _, v := range spec.Environment {
		if v.Help != "" {
			variables = append(variables, row{v.Name, v.Help})
		}
	}
	blocks := map[string]string{
		outputFormatsMarker: rowBlock(formats),
		exitCodesMarker:     rowBlock(codes),
		environmentMarker:   rowBlock(variables),
	}

	topics := map[string]string{}
	uses := map[string]int{}
	for _, name := range slices.Sorted(maps.Keys(spec.Topics)) {
		text, n, err := replaceLines(spec.Topics[name], blocks)
		if err == nil {
			text, err = defineWords(text, spec.Vocabulary)
		}
		if err == nil {
			err = knownMarkers(text)
		}
		if err != nil {
			return nil, fmt.Errorf("topic %s: %w", name, err)
		}
		topics[name] = text
		for marker, k := range n {
			uses[marker] += k
		}
	}
	for _, marker := range slices.Sorted(maps.Keys(blocks)) {
		if uses[marker] != 1 {
			return nil, fmt.Errorf("topics: want one line %s, have %d", marker, uses[marker])
		}
	}
	for _, c := range spec.Commands {
		if err := knownMarkers(describe(spec, c)); err != nil {
			return nil, fmt.Errorf("command %s: %w", c.Name, err)
		}
	}

	return topics, nil
}

// topicsMarker in the description of a command stands for the names of
// the topics, in the contract's order and joined by commas.
const topicsMarker = "{{topics}}"

// describe is the description of c with the names of the topics in place
// of topicsMarker.
func describe(spec *clicontract.Contract, c clicontract.Command) string {
	return strings.ReplaceAll(c.Description, topicsMarker, strings.Join(spec.TopicNames, ", "))
}

// knownMarkers is an error for the first {{ that text still has once its
// markers are replaced: a marker generation does not know.
func knownMarkers(text string) error {
	if _, rest, found := strings.Cut(text, "{{"); found {
		line, _, _ := strings.Cut(rest, "\n")
		return fmt.Errorf("unknown marker in %q", "{{"+line)
	}

	return nil
}

// vocabularyMarker begins a line of a topic, after any spaces, that names
// an entry of the vocabulary: {{vocabulary.KEY}} alone.
const vocabularyMarker = "{{vocabulary."

// defineWords replaces each line of text that names an entry of
// vocabulary with its term at the line's indent and its sentence under
// it, four spaces further in and wrapped at 72 columns. A key that is
// not an entry, an entry with a blank term or sentence, or a marker
// that is not alone on its line is an error.
func defineWords(text string, vocabulary map[string]clicontract.Word) (string, error) {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, vocabularyMarker) {
			continue
		}
		marker := strings.TrimLeft(line, " ")
		key, ok := strings.CutPrefix(marker, vocabularyMarker)
		key, closed := strings.CutSuffix(key, "}}")
		if !ok || !closed || strings.Contains(key, "}}") {
			return "", fmt.Errorf("%s is not alone on its line", strings.TrimSpace(line))
		}
		word, ok := vocabulary[key]
		if !ok || strings.TrimSpace(word.Term) == "" || strings.TrimSpace(word.Sentence) == "" {
			return "", fmt.Errorf("vocabulary %q: want an entry with a term and a sentence", key)
		}

		indent := line[:len(line)-len(marker)]
		lines[i] = indent + word.Term + "\n" + wrap(word.Sentence, indent+"    ", 72)
	}

	return strings.Join(lines, "\n"), nil
}

// wrap lays out the words of text in lines that begin with indent and run
// to at most width bytes, but for a word longer than that.
func wrap(text, indent string, width int) string {
	var lines []string
	line := indent
	for _, word := range strings.Fields(text) {
		if line != indent && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = indent
		}
		if line != indent {
			line += " "
		}
		line += word
	}

	return strings.Join(append(lines, line), "\n")
}

// replaceLines replaces each line of text that is one marker of blocks
// alone with that marker's block, and says how many lines of each marker
// it replaced. It reads only the lines of text as written, so a block can
// neither supply nor consume a marker. A marker anywhere else in text,
// which would be printed as written, is an error.
func replaceLines(text string, blocks map[string]string) (string, map[string]int, error) {
	lines := strings.Split(text, "\n")
	uses := map[string]int{}
	for i, line := range lines {
		if block, ok := blocks[line]; ok {
			lines[i] = block
			uses[line]++
		}
	}
	for _, marker := range slices.Sorted(maps.Keys(blocks)) {
		if strings.Count(text, marker) != uses[marker] {
			return "", nil, fmt.Errorf("%s is not alone on its line", marker)
		}
	}

	return strings.Join(lines, "\n"), uses, nil
}

// row is a name and its help, which may run over several lines.
type row struct {
	name, help string
}

// rowBlock lays out rows indented by two spaces, each help three spaces
// after the longest name and its further lines under its first.
func rowBlock(rows []row) string {
	width := 0
	for _, r := range rows {
		width = max(width, len(r.name))
	}

	var lines []string
	for _, r := range rows {
		help := strings.Split(r.help, "\n")
		lines = append(lines, fmt.Sprintf("  %-*s   %s", width, r.name, help[0]))
		for _, more := range help[1:] {
			lines = append(lines, strings.Repeat(" ", width+5)+more)
		}
	}

	return strings.Join(lines, "\n")
}
