// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"slices"
	"sort"
	"strconv"
	"strings"
)

func renderRow(path []rule, g *tally) Row {
	r := Row{Measure: g.m, Examples: g.examples, Fields: []Evidence{}, estimated: g.files}
	var title strings.Builder
	var markers [TemplateMaxFields]int
	idx := 0
	for i, v := range path {
		if i > 0 {
			title.WriteByte('/')
		}
		s := v.Shape
		for {
			pos := strings.IndexByte(s, 0)
			if pos < 0 {
				break
			}
			title.WriteString(s[:pos])
			f := g.fields[idx]
			idx++
			if f.Complete && !f.Multiple && s[pos+1] != 'p' {
				title.WriteString(f.Min)
			} else {
				if len(g.stats) > 0 {
					c := g.stats[idx-1]
					if f.Complete && c.byteMin != nil && c.maxWidth <= TemplateValueBytes && mixedValues(f.Min, f.Max) {
						f.Min, f.Max = string(c.byteMin), string(c.byteMax)
					}
					f.Statistics = c.summary(f)
				}
				f.Position = len(r.Fields)
				markers[idx-1] = f.Position + 1
				if f.Multiple {
					for _, pair := range g.equal {
						if pair.second == idx-1 && markers[pair.first] > 0 {
							f.SameAsField = markers[pair.first]
							break
						}
					}
				}
				r.Fields = append(r.Fields, f)
				num := "{" + strconv.Itoa(f.Position+1) + "}"
				title.WriteString(num)
			}
			s = s[pos+2:]
		}
		title.WriteString(s)
	}
	r.Template = title.String()
	return r
}

func rangeDisplay(r Row) string {
	s := r.Template
	var b strings.Builder
	var labels [TemplateMaxFields]bool
	for i, f := range r.Fields {
		if f.SameAsField > 0 && f.SameAsField <= min(i, len(labels)) {
			labels[f.SameAsField-1] = true
		}
	}
	var letters [TemplateMaxFields]rune
	next := 'A'
	for i, used := range labels {
		if used {
			letters[i] = next
			next++
		}
	}
	for i, f := range r.Fields {
		marker := "{" + strconv.Itoa(i+1) + "}"
		prefix, tail, _ := strings.Cut(s, marker)
		b.WriteString(prefix)
		if f.SameAsField > 0 && f.SameAsField <= min(i, len(labels)) {
			b.WriteString("{=" + string(letters[f.SameAsField-1]) + "}")
		} else {
			value := fieldDisplay(f)
			if i < len(labels) && labels[i] {
				value = "{" + string(letters[i]) + "=" + strings.TrimSuffix(strings.TrimPrefix(value, "{"), "}") + "}"
			}
			b.WriteString(value)
		}
		s = tail
	}
	b.WriteString(s)
	return b.String()
}

func fieldDisplay(f Evidence) string {
	st := f.Statistics
	if f.Type == "RELATIVE_PATH" {
		// A relative path is a whole subtree's name: count them, never list them.
		switch {
		case st != nil && st.MoreThan > 0:
			return "{>" + strconv.Itoa(st.MoreThan) + " paths}"
		case st != nil && st.Distinct == 1:
			return "{1 path}"
		case st != nil && st.Distinct > 0:
			return "{" + strconv.Itoa(st.Distinct) + " paths}"
		}
		return "{path}"
	}
	if f.Type == "UUID" {
		return "{id}"
	}
	if f.Type == "HEX_ID" || f.Type == "HEX_SHARD" && (st == nil || st.Distinct > 5 || st.MoreThan > 0) {
		return "{hex}"
	}
	// Prefer actual spellings, including small contiguous sets. A long list
	// falls through to a measured width, labeled span or cardinality.
	if st != nil && st.Distinct > 0 && (st.Distinct <= 4 || st.Distinct == 5 && st.Range == "incomplete") {
		if list := shortList(f); list != "" {
			return list
		}
	}
	if st != nil && (f.Name != nil || f.Type == "CATEGORICAL") {
		return observedValues(f)
	}
	if f.Type == "SHORT_CODE" && f.Codes != "" {
		return "{" + f.Codes + "}"
	}
	if f.Type == "SHORT_CODE" {
		if st != nil {
			return observedValues(f)
		}
		return "{code}"
	}
	if f.Complete && f.Type == "COUNTER" && st != nil && st.Width >= 12 {
		if st.Timestamp && len(f.Min) == 14 && len(f.Max) == 14 {
			date := func(s string) string {
				return s[:4] + "-" + s[4:6] + "-" + s[6:8] + "T" + s[8:10] + ":" + s[10:12] + ":" + s[12:]
			}
			return "{times " + date(f.Min) + ".." + date(f.Max) + rangeQualifier(f) + "}"
		}
		return "{" + strconv.Itoa(st.Width) + " digits}"
	}
	if f.Complete && (f.Type == "COUNTER" || f.Type == "YEAR" || f.Type == "ISO_TIMESTAMP" || f.Type == "LOCAL_TIMESTAMP" || (f.Type == "DATE_COMPACT" || f.Type == "DATE_ISO" && len(f.Min) == 10 && len(f.Max) == 10)) {
		return "{" + displayValue(f, f.Min) + ".." + displayValue(f, f.Max) + rangeQualifier(f) + "}"
	}
	if st != nil {
		return observedValues(f)
	}
	switch f.Type {
	case "CATEGORICAL", "VAR":
		return "{name}"
	case "TIMESTAMP_TEXT":
		return "{timestamp}"
	case "":
		return "{field}"
	default:
		return "{" + strings.ToLower(f.Type) + "}"
	}
}

func displayValue(f Evidence, v string) string {
	if (f.Type == "ISO_TIMESTAMP" || f.Type == "LOCAL_TIMESTAMP") && len(v) < 20 {
		if t, ok := parsedTimestamp(v); ok {
			if f.Type == "LOCAL_TIMESTAMP" {
				return t.Format("2006-01-02T15:04:05")
			}
			return t.Format("2006-01-02T15:04:05Z07:00")
		}
	}
	return v
}

// rangeQualifier labels a range by its count of values. A range of more
// than four values has no label where its whole numbers are proved
// complete or its type is neither a number nor a date. A range of no
// known count is labeled endpoints.
func rangeQualifier(f Evidence) string {
	st := f.Statistics
	if st == nil {
		return " · endpoints"
	}
	if st.Distinct > 4 || st.MoreThan > 0 {
		switch f.Type {
		case "COUNTER", "YEAR":
			if st.Range == "complete" {
				return ""
			}
		case "DATE_COMPACT", "DATE_ISO":
		default:
			return ""
		}
	}
	if st.MoreThan > 0 {
		return " · >" + strconv.Itoa(st.MoreThan) + " values"
	}
	if st.Distinct > 0 {
		return " · " + strconv.Itoa(st.Distinct) + " values"
	}
	return " · endpoints"
}

func shortList(f Evidence) string {
	st := f.Statistics
	if st.Distinct > 0 && st.Distinct == len(st.Top) {
		values := make([]string, 0, len(st.Top))
		for _, v := range st.Top {
			if v.Value == "" || strings.ContainsAny(v.Value, ",{} \t\r\n") || strings.Contains(v.Value, "..") {
				return ""
			}
			values = append(values, displayValue(f, v.Value))
		}
		sort.Slice(values, func(i, j int) bool { return lessValue(values[i], values[j]) })
		if mixedValues(values[0], values[len(values)-1]) {
			sort.Strings(values)
		}
		list := strings.Join(values, ",")
		if len(values) == 1 && st.Distinct == 1 && len(list) <= 32 {
			return list
		}
		if len(values) == st.Distinct && len(list) <= 32 {
			return "{" + list + "}"
		}
	}
	return ""
}

// observedValues prints a complete short vocabulary or its observed cardinality.
func observedValues(f Evidence) string {
	if list := shortList(f); list != "" {
		return list
	}
	st := f.Statistics
	label := ""
	if f.Name == nil {
		switch f.Type {
		case "SHORT_CODE":
			label = "code · "
		case "HEX_SHARD":
			label = "shard · "
		case "TIMESTAMP_TEXT":
			label = "timestamp · "
		case "VAR", "CATEGORICAL":
			label = "name · "
		}
	}
	if st.MoreThan > 0 {
		return "{" + label + ">" + strconv.Itoa(st.MoreThan) + " values}"
	}
	if st.Distinct == 1 {
		return "{" + label + "1 value}"
	}
	return "{" + label + strconv.Itoa(st.Distinct) + " values}"
}

// lexicalExt returns a trailing lexical extension ('.' followed by a lowercase
// ASCII letter and zero or more ASCII alphanumerics) from a leaf name, or "".
func lexicalExt(leaf string) string {
	i := strings.LastIndexByte(leaf, '.')
	if i <= 0 || i+1 >= len(leaf) || leaf[i+1] < 'a' || leaf[i+1] > 'z' {
		return ""
	}
	for j := i + 2; j < len(leaf); j++ {
		if !alnum(leaf[j]) {
			return ""
		}
	}
	return leaf[i:]
}

// foldedTitle factors a single lexical extension or crawl product from a
// rendered row display, returning the folded header, suffix label, and whether
// it matched a crawl product.
func foldedTitle(display string) (header, label string, product bool) {
	dir, leaf := "", display
	if i := strings.LastIndexByte(display, '/'); i >= 0 {
		dir, leaf = display[:i+1], display[i+1:]
	}
	for _, prod := range vocabulary.products {
		ext := ".warc.gz"
		if prod != "warc" {
			ext = ".warc." + prod + ".gz"
		}
		parent := strings.TrimSuffix(dir, "/")
		if (parent == prod || strings.HasSuffix(parent, "/"+prod)) && strings.HasSuffix(leaf, ext) {
			return strings.TrimSuffix(parent, prod) + "{product}/" + strings.TrimSuffix(leaf, ext) + "{suffix}", prod + " " + ext, true
		}
	}
	if ext := lexicalExt(leaf); ext != "" {
		// Only a lexical extension can enter the table's list of measured members.
		return dir + leaf[:len(leaf)-len(ext)] + "{suffix}", ext, false
	}
	return "", "", false
}

// FoldedTitle factors a single lexical extension or crawl product while
// preserving each member's measure. A crawl product occupies both the
// directory and the filename suffix. Sidecar rows (such as foo.mp4.srt beside
// foo.mp4 or foo.cram.crai beside foo.cram) are paired with their base row by
// TableGroups and formatted by groupFolded.
func (row Row) FoldedTitle() (string, string) {
	header, label, _ := foldedTitle(row.Display())
	return header, label
}

// groupFolded returns the shared folded header and per-member suffix labels
// for a group produced by TableGroups, or ("", nil) if the rows do not share
// a valid folded header.
func groupFolded(rows []Row) (string, []string) {
	if len(rows) == 0 {
		return "", nil
	}
	displays := make([]string, len(rows))
	header := ""
	productGroup := false
	for i, row := range rows {
		d := row.Display()
		displays[i] = d
		t, _, prod := foldedTitle(d)
		if t == "" {
			continue
		}
		if prod {
			productGroup = true
			if header == "" {
				header = t
			}
			continue
		}
		if !productGroup && (header == "" || len(t) < len(header)) {
			header = t
		}
	}
	if header == "" {
		return "", nil
	}
	if productGroup {
		labels := make([]string, len(rows))
		for i, d := range displays {
			t, label, prod := foldedTitle(d)
			if !prod || t != header {
				return "", nil
			}
			labels[i] = label
		}
		return header, labels
	}
	prefix := strings.TrimSuffix(header, "{suffix}")
	for !allHaveDotPrefix(displays, prefix) {
		dot := strings.LastIndexByte(prefix, '.')
		slash := strings.LastIndexByte(prefix, '/')
		if dot <= slash+1 {
			break
		}
		prefix = prefix[:dot]
	}
	if !allHaveDotPrefix(displays, prefix) {
		return "", nil
	}
	header = prefix + "{suffix}"
	labels := make([]string, len(rows))
	for i, d := range displays {
		labels[i] = strings.TrimPrefix(d, prefix)
	}
	return header, labels
}

func allHaveDotPrefix(displays []string, prefix string) bool {
	for _, d := range displays {
		if len(d) <= len(prefix)+1 || !strings.HasPrefix(d, prefix) || d[len(prefix)] != '.' {
			return false
		}
	}
	return true
}

// TableGroups retains the rank of the first member and limits each suffix list.
// Rows sharing a single-extension stem or pairing as leaf sidecars (where one
// row's display is another row's display plus a lexical extension, and the
// sidecar has no sidecars of its own) join the same group.
func TableGroups(rows []Row) [][]int {
	if len(rows) == 0 {
		return nil
	}
	if len(rows) == 1 {
		return [][]int{{0}}
	}
	type groupKey struct {
		title   string
		product bool
	}
	byDisplay := make(map[string]string, len(rows))
	titles := make([]string, len(rows))
	products := make([]bool, len(rows))
	displays := make([]string, len(rows))
	for i, row := range rows {
		d := row.Display()
		displays[i] = d
		title, _, prod := foldedTitle(d)
		titles[i] = title
		products[i] = prod
		if title != "" && row.Measure.Count > 1 && !prod {
			byDisplay[d] = title
		}
	}
	hasChild := make(map[string]bool)
	for i, row := range rows {
		title := titles[i]
		if title == "" || row.Measure.Count <= 1 || products[i] {
			continue
		}
		if base, ok := strings.CutSuffix(title, "{suffix}"); ok {
			if _, found := byDisplay[base]; found {
				hasChild[base] = true
			}
		}
	}
	var groups [][]int
	byTitle := make(map[groupKey]int, len(rows))
	for i, row := range rows {
		title := titles[i]
		prod := products[i]
		if title != "" && row.Measure.Count > 1 && !prod && !hasChild[displays[i]] {
			if base, ok := strings.CutSuffix(title, "{suffix}"); ok {
				if parentTitle, found := byDisplay[base]; found {
					title = parentTitle
				}
			}
		}
		key := groupKey{title: title, product: prod}
		if group, ok := byTitle[key]; ok && len(groups[group]) < 4 && row.Measure.Count > 1 &&
			!slices.ContainsFunc(groups[group], func(member int) bool { return displays[member] == displays[i] }) {
			groups[group] = append(groups[group], i)
			continue
		}
		if title != "" && row.Measure.Count > 1 {
			byTitle[key] = len(groups)
		}
		groups = append(groups, []int{i})
	}
	return groups
}

// numberGroups gives each row the number of its group in TableGroups, from 1.
func numberGroups(rows []Row) {
	for g, members := range TableGroups(rows) {
		for _, i := range members {
			rows[i].Group = g + 1
		}
	}
}

// shownGroups gathers the rows by their Group, each group where its first
// row stands, so a client prints the groups the answer gives.
func shownGroups(rows []Row) [][]int {
	var groups [][]int
	byGroup := map[int]int{}
	for i, row := range rows {
		if g, ok := byGroup[row.Group]; ok {
			groups[g] = append(groups[g], i)
			continue
		}
		byGroup[row.Group] = len(groups)
		groups = append(groups, []int{i})
	}
	return groups
}

// FirstRowExample returns the example shown beneath the first displayed row.
func (s Summary) FirstRowExample() string {
	if s.Abstain || len(s.Top) == 0 || len(s.Top[0].Examples) == 0 {
		return ""
	}
	return s.Top[0].Examples[0]
}
