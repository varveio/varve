// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"sort"
	"strconv"
	"strings"
)

// Numeric and hex values share a route. A short decimal in the same
// field rules out the eight-digit minimum for a hexadecimal ID.
func (c *fieldCounter) fieldType(kind string) string {
	if kind == "HEX_ID" && c.observations > 0 && c.minWidth < 8 {
		return "VAR"
	}
	return kind
}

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
					f.Type = c.fieldType(f.Type)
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

// Bare integer ranges need proof of continuity. Dates use calendar days;
// timestamps use labeled endpoints when the vocabulary is small or unknown.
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
			if st.CompleteDays {
				return ""
			}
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

// FoldedTitle factors sidecars and crawl products while preserving each member's measure.
// A crawl product occupies both the directory and the filename suffix.
func (row Row) FoldedTitle() (string, string) {
	title := row.Display()
	dir, leaf := "", title
	if i := strings.LastIndexByte(title, '/'); i >= 0 {
		dir, leaf = title[:i+1], title[i+1:]
	}
	for _, product := range vocabulary.products {
		ext := ".warc.gz"
		if product != "warc" {
			ext = ".warc." + product + ".gz"
		}
		parent := strings.TrimSuffix(dir, "/")
		if (parent == product || strings.HasSuffix(parent, "/"+product)) && strings.HasSuffix(leaf, ext) {
			return strings.TrimSuffix(parent, product) + "{product}/" + strings.TrimSuffix(leaf, ext) + "{suffix}", product + " " + ext
		}
	}
	base := leaf
	for _, sidecar := range vocabulary.sidecars {
		base = strings.TrimSuffix(base, sidecar)
	}
	if i := strings.LastIndexByte(base, '.'); i > 0 && i+1 < len(base) && base[i+1] >= 'a' && base[i+1] <= 'z' {
		// Only a lexical extension can enter the table's list of measured members.
		for j := i + 2; j < len(base); j++ {
			if !letter(base[j]) && !digit(base[j]) {
				return "", ""
			}
		}
		return dir + base[:i] + "{suffix}", leaf[i:]
	}
	return "", ""
}

// TableGroups retains the rank of the first member and limits each suffix list.
func TableGroups(rows []Row) [][]int {
	var groups [][]int
	byTitle := map[string]int{}
	for i, row := range rows {
		title, _ := row.FoldedTitle()
		if group, ok := byTitle[title]; ok && len(groups[group]) < 4 && row.Measure.Count > 1 {
			groups[group] = append(groups[group], i)
			continue
		}
		if title != "" && row.Measure.Count > 1 {
			byTitle[title] = len(groups)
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
