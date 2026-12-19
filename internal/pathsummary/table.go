// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// RangeLegend explains the notation used by Display. A name with letters in
// place of a numeric range (chrX beside chr{1..22}) cannot match that row, so
// the legend says where such a name is counted.
const RangeLegend = "Ranges show the smallest and largest values seen. A name with letters in place of a numeric range, such as chrX among chr1 to chr22, is in another row or outside the rows."

// EqualityLegend explains lettered fields when a displayed row proves equality.
func (s Summary) EqualityLegend() string {
	for _, row := range s.Top {
		if slices.ContainsFunc(row.Fields, func(f Evidence) bool { return f.SameAsField > 0 }) {
			return "A shared letter means the two fields have the same spelling on every path in that row."
		}
	}
	return ""
}

func terminal(s string) string {
	var escaped strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == ' ' {
			fmt.Fprintf(&escaped, `\u{%X}`, r)
		} else {
			escaped.WriteRune(r)
		}
	}
	return escaped.String()
}

// terminalPath is a path, or a template of one, made safe for a terminal
// as terminal makes text, and with a space that is the first or the last
// character of a component written as \u{20}, since the end of a line or a
// cell shows none (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*). Every
// other space is written as it is.
func terminalPath(path string) string {
	components := strings.Split(path, "/")
	for i, component := range components {
		component = terminal(component)
		if strings.HasPrefix(component, " ") {
			component = `\u{20}` + component[1:]
		}
		if strings.HasSuffix(component, " ") {
			component = component[:len(component)-1] + `\u{20}`
		}
		components[i] = component
	}

	return strings.Join(components, "/")
}

var (
	braceText  = regexp.MustCompile(`\{([^{}]*)\}`)
	letterText = regexp.MustCompile(`^([A-Z]=)(.*)$`)
	numberText = regexp.MustCompile(`^[0-9>]`)
)

// compact is a template as shown at level 0, braces whole, and at level 1
// with every brace longer than 12 characters, or with a count in it,
// written {#} for a number and {*} for anything else. A short brace stays,
// and so does the letter that says two fields are the same ({A=#}, {=A}).
func compact(template string, level int) string {
	if level == 0 {
		return template
	}
	return braceText.ReplaceAllStringFunc(template, func(whole string) string {
		content := whole[1 : len(whole)-1]
		if strings.HasPrefix(content, "=") {
			return whole
		}
		prefix := ""
		if m := letterText.FindStringSubmatch(content); m != nil {
			prefix, content = m[1], m[2]
		}
		if !strings.Contains(content, " · ") && utf8.RuneCountInString(content) <= 12 {
			return whole
		}
		mark := "*"
		if numberText.MatchString(content) || strings.Contains(content, "..") {
			mark = "#"
		}
		return "{" + prefix + mark + "}"
	})
}

// fit makes text at most room terminal columns wide: first by putting one … in
// place of whole components from its middle, keeping the first and the
// last, then by cutting its end with ….
func fit(text string, room int) string {
	room = max(room, 1)
	if cells(text) <= room {
		return text
	}

	parts := strings.Split(text, "/")
	for len(parts) > 2 && cells(strings.Join(parts, "/")) > room {
		var middle []int
		for i := 1; i < len(parts)-1; i++ {
			if parts[i] != "…" {
				middle = append(middle, i)
			}
		}
		if len(middle) == 0 {
			break
		}
		parts[middle[len(middle)/2]] = "…"
		for j := 1; j < len(parts)-1; {
			if parts[j] == "…" && parts[j+1] == "…" {
				parts = append(parts[:j], parts[j+1:]...)
			} else {
				j++
			}
		}
	}

	text = strings.Join(parts, "/")
	if cells(text) <= room {
		return text
	}
	limit := room - 1
	if limit == 0 {
		return "…"
	}

	// Walk rune clusters (a base rune plus any following zero-width marks) so
	// truncation never splits a combining mark from its base or exceeds room
	// terminal columns on wide runes.
	cut := []rune(text)
	end := 0
	used := 0
	for end < len(cut) {
		w := cell(cut[end])
		if used+w > limit {
			break
		}
		used += w
		end++
		for end < len(cut) && cell(cut[end]) == 0 {
			end++
		}
	}
	// Do not leave a trailing format/joiner rune (such as ZWJ) before ….
	for end > 0 && unicode.Is(unicode.Cf, cut[end-1]) {
		end--
	}
	// A number is never cut: the cut moves back to before its first digit,
	// ignoring zero-width marks attached to digits.
	if end < len(cut) && inNumber(cut[end]) {
		for p := prevVisible(cut, end); p >= 0 && inNumber(cut[p]); p = prevVisible(cut, p) {
			end = p
		}
	}
	if prevVisible(cut, end) < 0 {
		end = 0
	}
	return string(cut[:end]) + "…"
}

// prevVisible returns the index of the last rune with non-zero terminal width
// before end, or -1 if none exists.
func prevVisible(cut []rune, end int) int {
	for i := end - 1; i >= 0; i-- {
		if cell(cut[i]) > 0 {
			return i
		}
	}
	return -1
}

// inNumber reports whether r is a digit or a mark between digits.
func inNumber(r rune) bool {
	return r >= '0' && r <= '9' || r == ',' || r == '.'
}

// cells is the width of s in terminal columns, matching internal/cli/cells.go.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n += cell(r)
	}
	return n
}

func padCells(s string, width int) string {
	if pad := width - cells(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

// cell gives East Asian Wide and Fullwidth runes two columns and nonspacing
// marks, enclosing marks, format characters, and controls zero columns,
// matching internal/cli/cells.go.
func cell(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || unicode.IsControl(r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}
