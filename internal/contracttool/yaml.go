// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// source keeps the concrete spelling alongside the parser's one-based positions.
// Re-encoding a Node would change scalar wrapping, sequence indentation and comments.
type source struct {
	root    *yaml.Node
	lines   []string
	file    string
	origins []location
}

type scalar struct{ tag, value string }

func (k scalar) String() string {
	if k.tag == "!!str" {
		return k.value
	}
	return k.tag + " " + k.value
}

func typedScalar(n *yaml.Node) (scalar, error) {
	key := scalar{n.ShortTag(), n.Value}
	if key.tag == "!!str" {
		return key, nil
	}
	var value any
	if err := n.Decode(&value); err != nil {
		return scalar{}, err
	}
	if t, ok := value.(time.Time); ok {
		value = t.UTC().Format(time.RFC3339Nano)
	}
	key.value = fmt.Sprint(value)
	return key, nil
}

func parse(data string) (source, error) {
	return parseSource(data, "", nil)
}

func (s source) location(line int) location {
	if len(s.origins) != 0 {
		return s.origins[max(0, min(line, len(s.origins))-1)]
	}
	return location{s.file, max(1, min(line, len(s.lines)))}
}

func (s source) errorf(line int, format string, args ...any) error {
	return fmt.Errorf("%s: %w", s.location(line), fmt.Errorf(format, args...))
}

func (s source) decodeError(err error) error {
	if e, ok := errors.AsType[*yaml.LoadError](err); ok {
		line := e.Mark.Line
		if line == 0 {
			// Reader errors (for example invalid UTF-8) carry a byte offset.
			offset := e.Mark.Index
			for i, text := range s.lines {
				line = i + 1
				if offset < len(text) {
					break
				}
				offset -= len(text)
			}
		}
		return s.errorf(line, "%s", e.Message)
	}
	return s.errorf(1, "%w", err)
}

func parseFragment(file, data string) (source, error) {
	s, err := parseSource(data, file, nil)
	if err != nil {
		return source{}, err
	}
	for i, line := range s.lines {
		if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...") {
			word := strings.Fields(line)[0]
			if word == "---" || word == "..." {
				return source{}, s.errorf(i+1, "unexpected YAML document marker in fragment")
			}
		}
	}
	return s, nil
}

func parseSource(data, file string, origins []location) (source, error) {
	s := source{file: file, lines: slices.Collect(strings.Lines(data)), origins: origins}
	dec := yaml.NewDecoder(strings.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return source{}, s.decodeError(err)
	}
	var second yaml.Node
	if err := dec.Decode(&second); err != io.EOF {
		if err != nil {
			return source{}, s.decodeError(err)
		}
		return source{}, s.errorf(second.Line, "expected one YAML document")
	}
	root := doc.Content[0]
	err := walk(root, func(n *yaml.Node) error {
		if n.Kind != yaml.MappingNode {
			return nil
		}
		seen := map[scalar]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return s.errorf(k.Line, "expected scalar key")
			}
			id, err := typedScalar(k)
			if err != nil {
				return s.decodeError(err)
			}
			if seen[id] {
				return s.errorf(k.Line, "duplicate key %q", k.Value)
			}
			seen[id] = true
		}
		return nil
	})
	s.root = root
	return s, err
}

func walk(n *yaml.Node, visit func(*yaml.Node) error) error {
	if err := visit(n); err != nil {
		return err
	}
	for _, child := range n.Content {
		if err := walk(child, visit); err != nil {
			return err
		}
	}
	return nil
}

func blockCollection(n *yaml.Node, kind yaml.Kind) bool {
	return n.Kind == kind && (len(n.Content) == 0 || n.Style&yaml.FlowStyle == 0)
}

func (s source) ref(n *yaml.Node) (string, error) {
	r := member(n, "$ref")
	if r == nil || len(n.Content) != 2 || r.ShortTag() != "!!str" {
		return "", s.errorf(n.Line, "expected a single $ref")
	}
	return r.Value, nil
}

func member(n *yaml.Node, name string) *yaml.Node {
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == name {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

func (s source) block(start, end int) string { return strings.Join(s.lines[start:end], "") }

func (s source) offset(n *yaml.Node) int {
	line := s.lines[n.Line-1]
	i := 0
	for col := 1; col < n.Column; col++ {
		_, size := utf8.DecodeRuneInString(line[i:])
		i += size
	}
	return i
}

// Edits run right to left so columns continue to address the original bytes.
type edit struct {
	line, start, end int
	text             string
}

func (s source) apply(edits []edit) {
	slices.SortFunc(edits, func(a, b edit) int {
		if a.line != b.line {
			return b.line - a.line
		}
		return b.start - a.start
	})
	for _, e := range edits {
		line := s.lines[e.line]
		s.lines[e.line] = line[:e.start] + e.text + line[e.end:]
	}
}

func (s source) token(n *yaml.Node, old, new string) (edit, error) {
	start := s.offset(n)
	if !strings.HasPrefix(s.lines[n.Line-1][start:], old) {
		return edit{}, s.errorf(n.Line, "unsupported spelling of %q", n.Value)
	}
	return edit{n.Line - 1, start, start + len(old), new}, nil
}

// Leave separators and section comments in the index, including provider
// markers surrounding several declarations. Markers inside a body stay there.
func (s source) end(start, end, indent int) int {
	for end > start {
		line := s.lines[end-1]
		if name, ok := strings.CutPrefix(line, "# providers:end "); ok && slices.Contains(s.lines[start:end-1], "# providers:begin "+name) {
			break
		}
		trim := strings.TrimLeft(line, " ")
		if strings.TrimSpace(line) != "" && !(strings.HasPrefix(trim, "#") && len(line)-len(trim) <= indent) {
			break
		}
		end--
	}
	return end
}

func next(nodes []*yaml.Node, i, end int) int {
	if i < len(nodes) {
		return nodes[i].Line - 1
	}
	return end
}

func splice(lines []string, start, end int, replacement string) {
	if end < len(lines) && replacement != "" && !strings.HasSuffix(replacement, "\n") {
		replacement += "\n"
	}
	lines[start] = replacement
	clear(lines[start+1 : end])
}
