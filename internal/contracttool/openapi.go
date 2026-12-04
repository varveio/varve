// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path"
	"strings"

	"github.com/varveio/varve/internal/contracttool/fragment"
	"go.yaml.in/yaml/v4"
)

const apiIndex = "root.yaml"

// A slot is the value of a path or a component. Its key, order and section
// comments belong to root.yaml. Inline values keep the key's original prefix.
type slot struct {
	key, value              *yaml.Node
	pointer, file, fragment string
	end                     int
}

func slots(s source) ([]slot, error) {
	var all []slot
	add := func(section string, group *yaml.Node, limit int) error {
		if !blockCollection(group, yaml.MappingNode) {
			return s.errorf(group.Line, "%s: expected block mapping", section)
		}
		for i := 0; i < len(group.Content); i += 2 {
			k, v := group.Content[i], group.Content[i+1]
			file := section + "/" + k.Value + ".yaml"
			if section == "paths" {
				if !strings.HasPrefix(k.Value, "/") { // OpenAPI permits specification extensions here.
					if strings.HasPrefix(k.Value, "x-") {
						continue
					}
					return s.errorf(k.Line, "invalid OpenAPI path %q", k.Value)
				}
				file = fragment.OpenAPIPath(k.Value)
			}
			if !simpleName.MatchString(strings.TrimPrefix(file, section+"/")) {
				return s.errorf(k.Line, "invalid %s member %q", section, k.Value)
			}
			ptr := "#/" + section + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(k.Value)
			end := s.end(k.Line, next(group.Content, i+2, limit), k.Column-1)
			all = append(all, slot{key: k, value: v, pointer: ptr, file: file, end: end})
		}
		return nil
	}
	for i := 0; i < len(s.root.Content); i += 2 {
		k, v := s.root.Content[i], s.root.Content[i+1]
		end := next(s.root.Content, i+2, len(s.lines))
		switch k.Value {
		case "paths":
			if err := add("paths", v, end); err != nil {
				return nil, err
			}
		case "components":
			if !blockCollection(v, yaml.MappingNode) {
				return nil, s.errorf(k.Line, "components: expected mapping")
			}
			for j := 0; j < len(v.Content); j += 2 {
				g := v.Content[j]
				switch g.Value {
				case "schemas", "parameters", "responses", "examples":
					if err := add("components/"+g.Value, v.Content[j+1], next(v.Content, j+2, end)); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return all, nil
}

// Collection and item routes use the same family. Related inventory operations
// also illustrate the same inventory lifecycle and share example anchors.
func exampleFamily(file string) string {
	name := path.Base(file)
	switch name {
	case "storage-by-storage.yaml":
		return "storage.yaml"
	case "storage-by-storage-path.yaml":
		return "storage-by-storage-paths.yaml"
	case "cloud-accounts-by-cloud-account.yaml":
		return "cloud-accounts.yaml"
	case "record-machine.yaml", "machines-by-machine.yaml":
		return "machines.yaml"
	case "storage-by-storage-inventories.yaml", "storage-by-storage-inventories-import.yaml",
		"inventories-by-inventory.yaml", "inventories-by-inventory-cancel.yaml", "inventories-by-inventory-resume.yaml":
		return "inventories.yaml"
	}
	return name
}

func groupComponents(all []slot) {
	const examples = "#/components/examples/"
	// Prefer the lexically first family for an example used in several places.
	families := map[string]string{}
	for _, x := range all {
		if strings.HasPrefix(x.pointer, examples) {
			continue
		}
		family := exampleFamily(x.file)
		referenceValues(x.value, false, func(ref *yaml.Node) error {
			if strings.HasPrefix(ref.Value, examples) {
				if current := families[ref.Value]; current == "" || family < current {
					families[ref.Value] = family
				}
			}
			return nil
		})
	}

	// Union each alias with its anchor's owner, including transitive uses.
	owners := map[*yaml.Node]int{}
	parent := make([]int, len(all))
	find := func(i int) int {
		for i != parent[i] {
			i = parent[i]
		}
		return i
	}
	for i, x := range all {
		parent[i] = i
		if !strings.HasPrefix(x.pointer, examples) {
			continue
		}
		walk(x.value, func(n *yaml.Node) error {
			if n.Anchor != "" {
				owners[n] = i
			}
			if j, ok := owners[n.Alias]; ok {
				a, b := find(i), find(j)
				parent[max(a, b)] = min(a, b)
			}
			return nil
		})
	}
	// The first referenced declaration names the whole connected set.
	anchorFamilies := map[int]string{}
	for i, x := range all {
		j := find(i)
		if anchorFamilies[j] == "" {
			anchorFamilies[j] = families[x.pointer]
		}
	}
	for i := range all {
		x := &all[i]
		switch path.Dir(x.file) {
		case "components/examples":
			family := anchorFamilies[find(i)]
			if family == "" {
				family = "unreferenced.yaml"
			}
			x.file = "components/examples/" + family
		case "components/parameters", "components/responses":
			x.file = path.Dir(x.file) + ".yaml"
		default:
			continue
		}
		x.fragment = "#/" + x.key.Value
	}
}

// Provider schema regions span whole declarations. Give each region a stable
// mapping file so adding or removing a provider only rewrites indexed entries.
func groupProviderSchemas(s source, all []slot) {
	line := 0
	group := ""
	for i, x := range all {
		for ; line < x.key.Line; line++ {
			marker := strings.TrimRight(s.lines[line], "\r\n")
			switch marker {
			case "# providers:begin settings-schemas", "# providers:begin create-schemas", "# providers:begin patch-schemas":
				group = strings.TrimPrefix(marker, "# providers:begin ")
			case "# providers:end settings-schemas", "# providers:end create-schemas", "# providers:end patch-schemas":
				group = ""
			}
		}
		if group != "" && strings.HasPrefix(x.pointer, "#/components/schemas/") {
			all[i].file = "components/schemas/" + group + ".yaml"
			all[i].fragment = "#/" + x.key.Value
		}
	}
}

func indentBody(body string, indent int) string {
	pad := strings.Repeat(" ", indent)
	var out strings.Builder
	for line := range strings.Lines(body) {
		if strings.TrimRight(line, "\r\n") != "" && !strings.HasPrefix(line, "# providers:") {
			out.WriteString(pad)
		}
		out.WriteString(line)
	}
	return out.String()
}

func (x slot) body(s source) (string, error) {
	if x.key.Line == x.value.Line {
		start := x.key.Line - 1
		return s.lines[start][s.offset(x.value):] + s.block(start+1, x.end), nil
	}
	pad := strings.Repeat(" ", x.value.Column-1)
	var out strings.Builder
	for i := x.key.Line; i < x.end; i++ {
		line := s.lines[i]
		switch {
		case strings.HasPrefix(line, pad):
			line = line[len(pad):]
		case strings.HasPrefix(strings.TrimLeft(line, " "), "#"):
			// A full-line comment may start to the left of the value.
			line = strings.TrimLeft(line, " ")
		case strings.TrimRight(line, "\r\n") != "":
			return "", s.errorf(i+1, "expected indentation of %d spaces", len(pad))
		}
		out.WriteString(line)
	}
	return out.String(), nil
}

func (x slot) replacement(s source, body string, needsBlock bool) (int, string, string) {
	var prefix string
	start := x.key.Line
	if x.key.Line == x.value.Line {
		start--
		prefix = s.lines[start][:s.offset(x.value)]
		if needsBlock {
			body = indentBody(body, x.key.Column+1)
			prefix = strings.TrimRight(prefix, " ") + "\n"
		}
	} else {
		body = indentBody(body, x.value.Column-1)
	}
	return start, prefix, body
}

func splitAPI(s source) (files, error) {
	all, err := slots(s)
	if err != nil {
		return nil, err
	}
	groupComponents(all)
	groupProviderSchemas(s, all)
	r, err := newRefs(s, all)
	if err != nil {
		return nil, err
	}
	if err := r.rewrite(s, all, true); err != nil {
		return nil, err
	}
	out := files{}
	for _, x := range all {
		body, err := x.body(s)
		if err != nil {
			return nil, err
		}
		target := x.file + x.fragment
		keyLine := s.lines[x.key.Line-1]
		// A block collection with the standard indent can be reconstructed
		// from a one-line index entry. Preserve unusual key lines verbatim.
		if x.key.Line != x.value.Line && needsBlock(x.value) &&
			x.value.Column == x.key.Column+2 && strings.HasSuffix(keyLine, ":\n") {
			splice(s.lines, x.key.Line-1, x.end, strings.TrimSuffix(keyLine, "\n")+" {$ref: "+target+"}\n")
		} else {
			link := "$ref: '" + target + "'"
			if x.key.Line == x.value.Line {
				link = "{" + link + "}"
			}
			start, prefix, body := x.replacement(s, link+"\n", false)
			splice(s.lines, start, x.end, prefix+body)
		}
		if x.fragment != "" {
			body = indentBody(body, 2)
			out[x.file] += x.key.Value + ":\n" + body
		} else if err := out.add(x.file, body); err != nil {
			return nil, err
		}
	}
	out[apiIndex] = stripBundleHeader("openapi", s.block(0, len(s.lines)))
	return out, nil
}

func needsBlock(n *yaml.Node) bool {
	return (n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode) && n.Style&yaml.FlowStyle == 0
}

type mappingPart struct {
	body               string
	block              bool
	keyLine, firstLine int
}

func mappingParts(file, data string) (map[string]mappingPart, error) {
	g, err := parseFragment(file, data)
	if err != nil {
		return nil, err
	}
	if !blockCollection(g.root, yaml.MappingNode) {
		return nil, g.errorf(g.root.Line, "expected grouped mapping")
	}
	parts := map[string]mappingPart{}
	for j := 0; j < len(g.root.Content); j += 2 {
		k, v := g.root.Content[j], g.root.Content[j+1]
		ex := slot{key: k, value: v, end: next(g.root.Content, j+2, len(g.lines))}
		body, err := ex.body(g)
		if err != nil {
			return nil, err
		}
		parts[k.Value] = mappingPart{body, needsBlock(v), k.Line, min(k.Line+1, v.Line)}
	}
	return parts, nil
}

func bundleAPI(s source, input files) (source, error) {
	all, err := slots(s)
	if err != nil {
		return source{}, err
	}
	a := newAssembly("openapi", s)
	used := map[string]bool{apiIndex: true}
	groups := map[string]map[string]mappingPart{}
	for i := range all {
		x := &all[i]
		target, err := s.ref(x.value)
		if err != nil {
			return source{}, err
		}
		file, fragment, group := strings.Cut(target, "#")
		if !safeFile(file) {
			return source{}, s.errorf(x.value.Line, "escaping or invalid indexed path %q", file)
		}
		x.file = file
		var body string
		var block bool
		first := location{file, 1}
		if group {
			if !strings.HasPrefix(x.pointer, "#/components/") || fragment != "/"+x.key.Value {
				return source{}, s.errorf(x.value.Line, "invalid group pointer %q", target)
			}
			x.fragment = "#" + fragment
			if groups[file] == nil {
				data, err := take(input, used, file)
				if err != nil {
					return source{}, s.errorf(x.value.Line, "%w", err)
				}
				groups[file], err = mappingParts(file, data)
				if err != nil {
					return source{}, err
				}
			}
			part, ok := groups[file][x.key.Value]
			if !ok {
				return source{}, s.errorf(x.value.Line, "missing or duplicate group member %s", target)
			}
			body, block = part.body, part.block
			first.line = part.firstLine
			delete(groups[file], x.key.Value)
		} else {
			body, err = take(input, used, file)
			if err != nil {
				return source{}, s.errorf(x.value.Line, "%w", err)
			}
			part, err := parseFragment(file, body)
			if err != nil {
				return source{}, err
			}
			block = needsBlock(part.root)
		}
		start, prefix, body := x.replacement(s, body, block)
		a.replace(start, x.end, prefix, body, first)
	}
	for file, g := range groups {
		for key, part := range g {
			return source{}, fmt.Errorf("%s:%d: unindexed group member %s#/%s", file, part.keyLine, file, key)
		}
	}
	if err := checkUsed(input, used); err != nil {
		return source{}, err
	}
	r, err := newRefs(s, all)
	if err != nil {
		return source{}, err
	}
	joined, err := a.parse()
	if err != nil {
		return source{}, err
	}
	expanded, err := slots(joined)
	if err != nil {
		return source{}, err
	}
	if len(expanded) != len(all) {
		return source{}, s.errorf(s.root.Line, "fragment changed the indexed declarations")
	}
	for i := range all {
		if all[i].pointer != expanded[i].pointer {
			return source{}, joined.errorf(expanded[i].key.Line, "fragment changed %s", all[i].pointer)
		}
	}
	if err := r.rewrite(joined, nil, false); err != nil {
		return source{}, err
	}
	return joined, nil
}
