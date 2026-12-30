// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/quantity"
)

// maxQueryDepth is the most parentheses a query may nest.
const maxQueryDepth = 5

var (
	keyPattern     = regexp.MustCompile(`^` + pathcond.KeyClass + `$`)
	termHead       = regexp.MustCompile(`^(-?)(direct:)?(@?)(` + pathcond.KeyClass + `):`)
	quotedTermHead = regexp.MustCompile(`^(-?)(direct:)?"(` + pathcond.KeyClass + `)":`)
	// upperHead is a term's head in any letter case, which is refused
	// when it holds a capital: keys are lower-case.
	upperHead = regexp.MustCompile(`^-?(direct:)?@?[A-Za-z0-9][A-Za-z0-9._-]*:`)
)

type parser struct {
	text   string
	tokens []token
	at     int
	depth  int
	// table is what a row of the query is, which says the fields it
	// reads.
	table table
}

// parse reads text, a query of the table, into the group of its top
// level.
func parse(text string, in table) (*groupNode, error) {
	tokens, err := lex(text)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, noPosition("a query holds at least one condition")
	}

	reader := &parser{text: text, tokens: tokens, table: in}
	top, err := reader.sequence()
	if err != nil {
		return nil, err
	}
	if reader.at < len(tokens) {
		closing := tokens[reader.at]
		return nil, queryError(closing.start, closing.end, "this ) closes no (")
	}

	return top, nil
}

// sequence reads conditions up to a ) or the end: joined by and, or all
// joined by OR. The two are not mixed without parentheses, since languages
// differ on which binds first.
func (reader *parser) sequence() (*groupNode, error) {
	var parts [][]item
	var current []item
	var ors []token
	// and is the AND last read, which a condition must follow.
	var and token
	pendingAnd := false
	for reader.at < len(reader.tokens) {
		tok := reader.tokens[reader.at]
		if tok.kind == tokenClose {
			break
		}
		switch tok.kind {
		case tokenOr, tokenAnd:
			if len(current) == 0 || pendingAnd {
				return nil, queryError(tok.start, tok.end, "%s joins two conditions", reader.text[tok.start:tok.end])
			}
			if tok.kind == tokenOr {
				parts, current = append(parts, current), nil
				ors = append(ors, tok)
			} else {
				and, pendingAnd = tok, true
			}
			reader.at++
		case tokenOpen, tokenNotOpen:
			inner, err := reader.parenthesized(tok)
			if err != nil {
				return nil, err
			}
			current, pendingAnd = append(current, inner), false
		case tokenItem:
			it, err := reader.item(tok)
			if err != nil {
				return nil, err
			}
			current, pendingAnd = append(current, it), false
			reader.at++
		}
	}
	if pendingAnd {
		return nil, queryError(and.start, and.end, "AND joins two conditions")
	}
	if len(ors) == 0 {
		return &groupNode{items: current}, nil
	}

	if len(current) == 0 {
		last := ors[len(ors)-1]
		return nil, queryError(last.start, last.end, "OR joins two conditions")
	}
	group := &groupNode{or: true}
	for index, part := range append(parts, current) {
		if len(part) > 1 {
			or := ors[min(index, len(ors)-1)]
			return nil, queryError(or.start, or.end, "OR is not mixed with conditions side by side without parentheses: write (a b) OR c, or a (b OR c)")
		}
		group.items = append(group.items, part[0])
	}

	return group, nil
}

// parenthesized reads ( … ) or -( … ) from its opening token.
func (reader *parser) parenthesized(open token) (item, error) {
	if reader.depth == maxQueryDepth {
		return nil, queryError(open.start, open.end, "parentheses nest at most %d deep", maxQueryDepth)
	}
	reader.depth++
	reader.at++
	inner, err := reader.sequence()
	if err != nil {
		return nil, err
	}
	reader.depth--
	if reader.at == len(reader.tokens) {
		return nil, queryError(open.start, open.end, "this ( is not closed")
	}
	closing := reader.tokens[reader.at]
	reader.at++
	if len(inner.items) == 0 {
		return nil, queryError(open.start, closing.end, "parentheses hold at least one condition")
	}
	inner.negated = open.kind == tokenNotOpen
	inner.start, inner.end = open.start, closing.end

	return inner, nil
}

// item reads a word or a term.
func (reader *parser) item(tok token) (item, error) {
	raw := reader.text[tok.start:tok.end]
	if head := upperHead.FindString(raw); head != "" && strings.ToLower(head) != head {
		lowered := strings.ToLower(head) + raw[len(head):]
		switch invalid := reader.refusal(lowered); {
		case invalid == nil:
		case reader.refusal(strings.ToLower(head)+"*") != nil:
			// The field itself is refused, whatever its letter case.
			return nil, queryError(tok.start, tok.start+len(head), "%s", invalid.message)
		default:
			return nil, queryError(tok.start, tok.start+len(head), "keys are lower-case, as %s; %s", strings.ToLower(head), invalid.message)
		}
		return nil, queryError(tok.start, tok.start+len(head), "keys are lower-case: write %s%s", lowered, reader.orSearch("quote the text to search for it"))
	}

	negated, kind, key, headLength := false, fieldTag, "", 0
	head := func(format string, arguments ...any) error {
		return queryError(tok.start, tok.start+headLength, format, arguments...)
	}
	if match := quotedTermHead.FindStringSubmatch(raw); match != nil {
		negated, key, headLength = match[1] == "-", match[3], len(match[0])
		if match[2] != "" {
			kind = fieldDirectTag
		}
		if refusal := reader.ofPath(match[2] != "", false); refusal != "" {
			return nil, head("%s", refusal)
		}
	} else if match := termHead.FindStringSubmatch(raw); match != nil {
		negated, key, headLength = match[1] == "-", match[4], len(match[0])
		builtin, reserved := builtins[key]
		switch refusal := reader.ofPath(match[2] != "", match[3] == "@"); {
		case refusal != "":
			return nil, head("%s", refusal)
		case match[2] != "" && match[3] == "@":
			return nil, head("an attribute is always set on the path itself; write @%s:…", key)
		case match[2] != "" && reserved:
			return nil, head("%s is a reserved word; quote it, as direct:\"%s\":…, for the tag", key, key)
		case match[2] != "":
			kind = fieldDirectTag
		case match[3] == "@":
			kind = fieldAttribute
		case key == "direct" && reader.table == filesTable:
			return nil, head("%s; quote it, as \"direct\":…, for the tag", reader.ofPath(true, false))
		case key == "direct":
			return nil, head("direct: takes KEY:VALUE, the tag set on the path itself; quote it, as \"direct\":…, for the tag")
		case builtin.instead != "" && builtins[builtin.instead].refusal(reader.table) != "":
			return nil, head("%s is the response's name for %s; %s", key, builtin.instead, builtins[builtin.instead].refusal(reader.table))
		case builtin.instead != "":
			return nil, head("%s", insteadOf(key, builtin.instead, builtin.dashed))
		case reserved && !builtin.ready:
			return nil, head("%s: is reserved for a later version; quote it, as \"%s\":…, for the tag", key, key)
		case reserved && builtin.refusal(reader.table) != "":
			return nil, head("%s", builtin.refusal(reader.table))
		case reserved:
			kind = builtin.kind
		}
	} else {
		return reader.word(tok)
	}
	if len(key) > pathcond.MaxKeyLength {
		return nil, queryError(tok.start, tok.start+headLength, "a key is at most %d characters", pathcond.MaxKeyLength)
	}

	if next := reader.at + 1; headLength == len(raw) && next < len(reader.tokens) && reader.tokens[next].kind == tokenOpen && reader.tokens[next].start == tok.end {
		if values, end := reader.commaValues(next); values != "" {
			return nil, queryError(tok.start, end, "a field's values are joined by commas, not put in parentheses: write %s%s", raw, values)
		}
	}
	if rewritten, end := reader.luceneRange(raw[:headLength], raw[headLength:]); rewritten != "" {
		return nil, queryError(tok.start, end, "a range is LOW..HIGH, both ends included: write %s", rewritten)
	}

	term := &termNode{negated: negated, kind: kind, key: key, match: raw[headLength:], start: tok.start, end: tok.end}
	if err := term.readMatch(raw[headLength:], tok.start+headLength); err != nil {
		return nil, err
	}
	if err := reader.spaced(term); err != nil {
		return nil, err
	}
	if kind == fieldExt {
		// An extension is compared in lower case.
		for _, v := range term.values {
			for index := range v.parts {
				v.parts[index] = strings.ToLower(v.parts[index])
			}
		}
	}

	return term, nil
}

// spaced refuses a term on a size or a time whose value goes on in the words
// after it, as in size:>1.2 TiB copied from a table: read apart, it would be
// 1.2 bytes and a word to look for. So is a date and the time of day after
// it, which would be a condition on a tag. The browser refuses the same
// (ui/src/record/query.ts).
func (reader *parser) spaced(term *termNode) error {
	if !term.kind.isSize() && !term.kind.isTime() || term.kind == fieldFiles || len(term.values) > 1 && !term.isRange {
		return nil
	}
	v := term.values[len(term.values)-1]
	if v.wild() {
		return nil
	}

	var words []string
	var ends []int
	for _, tok := range reader.tokens[reader.at+1:] {
		if tok.kind != tokenItem {
			break
		}
		word := reader.text[tok.start:tok.end]
		// The low end of a range ends at its two dots.
		low, _, ranged := strings.Cut(word, "..")
		words, ends = append(words, low), append(ends, tok.start+len(low))
		if ranged {
			break
		}
	}
	if term.kind.isTime() {
		if forms, count := clocked(v.text(), words); count > 0 {
			return queryError(v.start, ends[count-1], "a value ends at a space: write %s", forms)
		}
	}
	whole, count := spaced(v.text(), words, term.kind.isTime())
	if count == 0 {
		return nil
	}
	if term.kind.isTime() && !strings.HasPrefix(whole, "now-") {
		whole = "now-" + whole
	}

	return queryError(v.start, ends[count-1], `a value ends at a space: write "%s" or %s`, whole, strings.ReplaceAll(whole, " ", ""))
}

// spaced reads on from value, a size or, when clock is set, a time that a
// query has cut at a space, through words, those that follow it: the value
// they make when each space is one of its own, as 1.2 and TiB make 1.2 TiB,
// and how many words are of it, 0 when none is. The parts of a duration are
// at most two words apart.
func spaced(value string, words []string, clock bool) (whole string, count int) {
	joined := value
	for index, word := range words {
		if index >= count+2 {
			break
		}
		joined += " " + word
		if clock && quantity.DurationForm(strings.TrimPrefix(joined, "now-")) || !clock && quantity.SizeForm(joined) {
			whole, count = joined, index+1
		}
	}

	return whole, count
}

var (
	datePattern  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	clockPattern = regexp.MustCompile(`^((?:[01][0-9]|2[0-3]):[0-5][0-9])(:[0-5][0-9](?:\.[0-9]{1,9})?)?(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])?$`)
)

// clocked reads on from a date that a query has cut at a space through a time
// of day and its zone, UTC where it has none, as in 2026-11-25 16:48 UTC: the
// forms that say the time, and how many words are of it, 0 when none is. A
// date is in UTC already, so one with a zone alone is the date.
func clocked(date string, words []string) (forms string, count int) {
	if !datePattern.MatchString(date) || len(words) == 0 {
		return "", 0
	}
	utc := func(word string) bool { return word == "UTC" || word == "Z" }
	if utc(words[0]) {
		return date, 1
	}
	clock := clockPattern.FindStringSubmatch(words[0])
	if clock == nil {
		return "", 0
	}
	minute, second, zone := clock[1], clock[2], cmp.Or(clock[3], "Z")
	count = 1
	if zone == "Z" && len(words) > 1 && utc(words[1]) {
		count = 2
	}
	forms = date + "T" + minute + cmp.Or(second, ":00") + zone
	if second == "" && zone == "Z" {
		forms = fmt.Sprintf(`"%s %s UTC" or %s`, date, minute, forms)
	}

	return forms, count
}

// ofPath is the refusal, in a usage report's query, of a field a file
// does not have: a tag set on a registered path itself, or an attribute;
// "" in a paths query, or for any other field.
func (reader *parser) ofPath(direct, attribute bool) string {
	switch {
	case reader.table != filesTable:
		return ""
	case direct:
		return "direct: is of a registered path; for a file write KEY:…, the tag that applies to it"
	case attribute:
		return "an attribute is set on a registered path; a file has none"
	}

	return ""
}

// word reads free text, which is taken to the letter.
func (reader *parser) word(tok token) (item, error) {
	raw := reader.text[tok.start:tok.end]
	search := reader.orSearch(fmt.Sprintf(`quote the word, as "%s", to search for it`, raw))
	if err := reader.in(reader.at); err != nil {
		return nil, err
	}
	switch raw {
	case "NOT", "not":
		if condition, end := reader.condition(reader.at + 1); condition != "" && condition[0] != '-' {
			if err := reader.refusedHint("-"+condition, tok.start, end); err != nil {
				return nil, err
			}
			return nil, queryError(tok.start, end, "to leave a condition out, write - before it: -%s%s", condition, search)
		}
	}
	switch raw {
	case "or", "and", "not", "NOT":
		return nil, queryError(tok.start, tok.end, "write OR and AND in capitals, and - before a condition to leave it out%s", search)
	}
	if reader.table == filesTable {
		return nil, queryError(tok.start, tok.end, "free text is not read for files; write a condition, as ext:bam")
	}
	if raw[0] == '-' {
		return nil, queryError(tok.start, tok.end, `- leaves out a condition, not free text: write -path:*%s* to leave out paths that hold it, or quote it, as "%s", to search for it`, raw[1:], raw)
	}

	values, _, err := splitValues(raw, tok.start, false)
	if err != nil {
		return nil, err
	}
	if values[0].text() == "" {
		return nil, queryError(tok.start, tok.end, "quoted text is empty")
	}

	return &wordNode{text: values[0].text(), start: tok.start, end: tok.end}, nil
}

// in refuses FIELD IN (…) when the item at field starts one, with the
// term to write; nil when it does not. The field is read before IN, so a
// usage report's query, which refuses it as free text, asks here first.
func (reader *parser) in(field int) error {
	word, open := field+1, field+2
	if field < 0 || open >= len(reader.tokens) || reader.tokens[field].kind != tokenItem || reader.tokens[word].kind != tokenItem || reader.tokens[open].kind != tokenOpen {
		return nil
	}
	if in := reader.text[reader.tokens[word].start:reader.tokens[word].end]; in != "IN" && in != "in" {
		return nil
	}
	key := reader.text[reader.tokens[field].start:reader.tokens[field].end]
	if values, end := reader.commaValues(open); keyPattern.MatchString(key) && values != "" {
		if err := reader.refusedHint(key+":"+values, reader.tokens[field].start, end); err != nil {
			return err
		}
		return queryError(reader.tokens[field].start, end, "a field's values follow a colon, joined by commas: write %s:%s", key, values)
	}

	return nil
}

// orSearch is "; " and how to search for text, in a paths query; "" in a
// usage report's, which reads no free text.
func (reader *parser) orSearch(how string) string {
	if reader.table == filesTable {
		return ""
	}

	return "; " + how
}

// readMatch reads what follows FIELD: an operator and one value, a range,
// or values separated by commas.
func (term *termNode) readMatch(raw string, offset int) error {
	for _, operator := range []string{">=", "<=", ">", "<"} {
		if strings.HasPrefix(raw, operator) {
			if raw == operator {
				return queryError(offset, offset+len(operator), "a value is missing")
			}
			term.operator = operator
			raw, offset = raw[len(operator):], offset+len(operator)
			break
		}
	}

	values, ranged, err := splitValues(raw, offset, true)
	if err != nil {
		return err
	}
	switch {
	case ranged && (len(values) != 2 || term.operator != ""):
		return queryError(term.start, term.end, "a range is two values, LOW..HIGH")
	case term.operator != "" && len(values) > 1:
		return queryError(term.start, term.end, "a comparison takes one value")
	}
	for _, v := range values {
		if (term.operator != "" || ranged) && v.wild() {
			return queryError(v.start, v.end, "a comparison or a range takes no wildcard")
		}
	}
	term.values, term.isRange = values, ranged

	return nil
}

// splitValues reads raw, which starts at offset in the query, into its
// values. A quoted run and a character after \ are taken to the letter.
// For a term, an unquoted * is a wildcard, an unquoted comma ends a value
// and an unquoted .. splits a range, which ranged reports; free text is
// one value, taken to the letter throughout.
func splitValues(raw string, offset int, term bool) (values []value, ranged bool, err error) {
	current := value{start: offset}
	var text []byte
	end := func(at int) error {
		current.parts = append(current.parts, string(text))
		current.end = offset + at
		if !current.quoted && !current.wild() && current.parts[0] == "" {
			// An empty value has no text to point at: point at the : or ,
			// before it.
			return queryError(current.start-1, current.end, "a value is missing")
		}
		values = append(values, current)
		current, text = value{start: offset + at}, nil
		return nil
	}

	for at := 0; at < len(raw); {
		switch character := raw[at]; {
		case character == '\\':
			_, size := utf8.DecodeRuneInString(raw[at+1:])
			text = append(text, raw[at+1:at+1+size]...)
			at += 1 + size
		case character == '"':
			current.quoted = true
			for at++; raw[at] != '"'; at++ {
				if raw[at] == '\\' {
					at++
				}
				text = append(text, raw[at])
			}
			at++
		case term && character == '*':
			current.parts = append(current.parts, string(text))
			text = nil
			at++
		case term && character == ',':
			if err := end(at); err != nil {
				return nil, false, err
			}
			at++
			current.start = offset + at
		case term && character == '.' && at+1 < len(raw) && raw[at+1] == '.':
			if err := end(at); err != nil {
				return nil, false, err
			}
			ranged = true
			at += 2
			current.start = offset + at
		default:
			text = append(text, character)
			at++
		}
	}
	if err := end(len(raw)); err != nil {
		return nil, false, err
	}

	return values, ranged, nil
}
