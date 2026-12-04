// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/contracttool/fragment"
	"go.yaml.in/yaml/v4"
)

const cliIndex = "index.yaml"

func cliFlags(s source, cmd *yaml.Node, split bool) error {
	flags := member(cmd, "flags")
	if flags == nil {
		return nil
	}
	var edits []edit
	add := func(n *yaml.Node, old, replacement string) error {
		e, err := s.token(n, old, replacement)
		if err == nil {
			edits = append(edits, e)
		}
		return err
	}
	for _, flag := range flags.Content {
		if split && flag.Kind == yaml.AliasNode {
			if err := add(flag, "*"+flag.Value, "{use_flag: "+flag.Value+"}"); err != nil {
				return err
			}
			continue
		}
		if flag.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i < len(flag.Content); i += 2 {
			key, value := flag.Content[i], flag.Content[i+1]
			switch {
			case split && key.ShortTag() == "!!merge":
				if value.Kind != yaml.AliasNode {
					return s.errorf(key.Line, "expected a shared flag alias")
				}
				if err := add(key, "<<", "use_flag"); err != nil {
					return err
				}
				if err := add(value, "*"+value.Value, value.Value); err != nil {
					return err
				}
			case !split && key.Value == "use_flag":
				if !simpleName.MatchString(value.Value) {
					return s.errorf(value.Line, "invalid shared flag %q", value.Value)
				}
				if len(flag.Content) == 2 && flag.Style&yaml.FlowStyle != 0 {
					// The one-field flow form represents a bare alias.
					line := s.lines[flag.Line-1][s.offset(flag):]
					end := strings.IndexByte(line, '}')
					if value.Line != flag.Line || end < 0 {
						return s.errorf(flag.Line, "expected inline shared flag")
					}
					if err := add(flag, line[:end+1], "*"+value.Value); err != nil {
						return err
					}
				} else {
					if err := add(key, "use_flag", "<<"); err != nil {
						return err
					}
					if err := add(value, value.Value, "*"+value.Value); err != nil {
						return err
					}
				}
			}
		}
	}
	s.apply(edits)
	return nil
}

// CLI fragments own a complete section, topic entry or one command list item.
// Keeping the original indentation preserves providergen's column-zero markers.
type cliEntry struct {
	start, end           int
	section, key, prefix string
	value                *yaml.Node
}

func cliEntries(s source) ([]cliEntry, error) {
	var entries []cliEntry
	for i := 0; i < len(s.root.Content); i += 2 {
		k, v := s.root.Content[i], s.root.Content[i+1]
		end := s.end(k.Line, next(s.root.Content, i+2, len(s.lines)), 0)
		switch k.Value {
		case "commands", "errors":
			if !blockCollection(v, yaml.SequenceNode) {
				return nil, s.errorf(k.Line, "%s: expected block sequence", k.Value)
			}
			for j, c := range v.Content {
				line := s.lines[c.Line-1]
				indent := len(line) - len(strings.TrimLeft(line, " "))
				if !strings.HasPrefix(line[indent:], "- ") {
					return nil, s.errorf(c.Line, "expected %s list item", k.Value)
				}
				stop := s.end(c.Line, next(v.Content, j+1, end), indent)
				entries = append(entries, cliEntry{c.Line - 1, stop, k.Value, "", line[:indent+1], c})
			}
		case "topics":
			if !blockCollection(v, yaml.MappingNode) {
				return nil, s.errorf(k.Line, "topics: expected block mapping")
			}
			for j := 0; j < len(v.Content); j += 2 {
				t := v.Content[j]
				if !simpleName.MatchString(t.Value) {
					return nil, s.errorf(t.Line, "invalid topic name %q", t.Value)
				}
				stop := s.end(t.Line, next(v.Content, j+2, end), t.Column-1)
				entries = append(entries, cliEntry{t.Line - 1, stop, k.Value, t.Value, strings.Repeat(" ", t.Column-1) + t.Value + ":", v.Content[j+1]})
			}
		default:
			if !simpleName.MatchString(k.Value) {
				return nil, s.errorf(k.Line, "invalid section name %q", k.Value)
			}
			entries = append(entries, cliEntry{k.Line - 1, end, k.Value, k.Value, k.Value + ":", v})
		}
	}
	return entries, nil
}

func cliItemKey(section string) string {
	if section == "errors" {
		return "code"
	}
	return "name"
}

func splitCLI(s source) (files, error) {
	entries, err := cliEntries(s)
	if err != nil {
		return nil, err
	}
	out := files{}
	for _, e := range entries {
		name := fragment.CLI(e.section, e.key)
		if e.section == "commands" || e.section == "errors" {
			field := cliItemKey(e.section)
			key := member(e.value, field)
			if key == nil {
				return nil, fmt.Errorf("line %d: missing %s %s", e.start+1, e.section, field)
			}
			name = fragment.CLI(e.section, key.Value)
			if !simpleName.MatchString(strings.TrimPrefix(name, e.section+"/")) {
				return nil, fmt.Errorf("invalid %s %s %q", e.section, field, key.Value)
			}
			if e.section == "commands" {
				if err := cliFlags(s, e.value, true); err != nil {
					return nil, err
				}
			}
		}
		if err := out.add(name, s.block(e.start, e.end)); err != nil {
			return nil, err
		}
		splice(s.lines, e.start, e.end, e.prefix+" {$ref: "+name+"}\n")
	}
	err = out.add(cliIndex, stripBundleHeader("cli", s.block(0, len(s.lines))))
	return out, err
}

func bundleCLI(s source, input files) (source, error) {
	entries, err := cliEntries(s)
	if err != nil {
		return source{}, err
	}
	a := newAssembly("cli", s)
	used := map[string]bool{cliIndex: true}
	seen := map[[2]string]bool{}
	for _, e := range entries {
		file, err := s.ref(e.value)
		if err != nil {
			return source{}, err
		}
		body, err := take(input, used, file)
		if err != nil {
			return source{}, s.errorf(e.value.Line, "%w", err)
		}
		part, err := parseFragment(file, body)
		if err != nil {
			return source{}, err
		}
		if e.section == "commands" || e.section == "errors" {
			if part.root.Kind != yaml.SequenceNode || len(part.root.Content) != 1 {
				return source{}, part.errorf(part.root.Line, "expected one %s entry", e.section)
			}
			item := part.root.Content[0]
			field := cliItemKey(e.section)
			name := member(item, field)
			if name == nil {
				return source{}, part.errorf(item.Line, "missing %s", field)
			}
			id := [2]string{e.section, name.Value}
			if seen[id] {
				return source{}, part.errorf(name.Line, "duplicate %s %q", e.section, name.Value)
			}
			seen[id] = true
			if e.section == "commands" {
				if err := cliFlags(part, item, false); err != nil {
					return source{}, err
				}
			}
			body = part.block(0, len(part.lines))
		} else if part.root.Kind != yaml.MappingNode || len(part.root.Content) != 2 || member(part.root, e.key) == nil {
			return source{}, part.errorf(part.root.Line, "expected only %q", e.key)
		}
		if e.section == "topics" && part.root.Column <= s.root.Column {
			return source{}, part.errorf(part.root.Line, "expected an indented topics entry")
		}
		a.replace(e.start, e.end, "", body, location{file, 1})
	}
	if err := checkUsed(input, used); err != nil {
		return source{}, err
	}
	joined, err := a.parse()
	if err != nil {
		return source{}, err
	}
	err = walk(joined.root, func(n *yaml.Node) error {
		for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
			if key := n.Content[i]; key.Value == "use_flag" {
				return joined.errorf(key.Line, "use_flag is only valid in a command's flags")
			}
		}
		return nil
	})
	if err != nil {
		return source{}, err
	}
	actual, err := cliEntries(joined)
	if err != nil {
		return source{}, err
	}
	if len(actual) != len(entries) {
		return source{}, s.errorf(s.root.Line, "fragment changed indexed CLI entries")
	}
	for i, e := range entries {
		if actual[i].section != e.section || actual[i].key != e.key {
			return source{}, joined.errorf(actual[i].start+1, "fragment changed indexed entry in %s", e.section)
		}
	}
	return joined, nil
}
