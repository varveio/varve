// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// TestEveryAddressIsOfAShape checks the table of addresses in wire-rules.md
// against the contract: each address of the API is in one row, is of that
// row's shape and takes the methods the shape does, and the table lists no
// other.
func TestEveryAddressIsOfAShape(t *testing.T) {
	root := filepath.Join("..", "..", "api", "v1")
	document, err := openapi3.NewLoader().LoadFromFile(filepath.Join(root, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := os.ReadFile(filepath.Join(root, "spec", "api", "wire-rules.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(rules), "\n## Addresses\n")
	section, _, ended := strings.Cut(section, "\n## ")
	if !found || !ended {
		t.Fatal("wire-rules.md has no section Addresses")
	}

	code := regexp.MustCompile("`([^`]+)`")
	listed := map[string]string{}
	for line := range strings.SplitSeq(section, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) != 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		shape := strings.Trim(strings.TrimSpace(cells[1]), "`")
		pattern := shapePattern(shape)
		for _, match := range code.FindAllStringSubmatch(cells[3], -1) {
			address := match[1]
			if other, twice := listed[address]; twice {
				t.Errorf("%s is listed as %s and as %s", address, other, shape)
			}
			listed[address] = shape
			if !pattern.MatchString(address) {
				t.Errorf("%s is not of the shape %s", address, shape)
			}
		}
	}

	for address, item := range document.Paths.Map() {
		shape, known := listed[address]
		if !known {
			t.Errorf("%s is in no row of the table of addresses in wire-rules.md", address)
			continue
		}
		delete(listed, address)
		methods := slices.Sorted(maps.Keys(item.Operations()))
		last := shape[strings.LastIndex(shape, "/")+1:]
		want := map[string]string{"ACTION": "POST", "STEP": "POST", "READING": "GET"}[last]
		if want != "" && !slices.Equal(methods, []string{want}) {
			t.Errorf("%s, a %s, takes %v, want %s alone", address, last, methods, want)
		}
	}
	for address, shape := range listed {
		t.Errorf("the table lists %s as %s, which the API does not have", address, shape)
	}
}

// shapePattern matches the addresses of a shape of the table: a word in
// capitals stands for one segment, {ONE} for one that names a member, and … for
// whatever is before.
func shapePattern(shape string) *regexp.Regexp {
	const segment, member = `[a-z]+(?:-[a-z]+)*`, `\{[a-z_]+\}`
	rest, anywhere := strings.CutPrefix(shape, "…")
	var pattern strings.Builder
	pattern.WriteString("^")
	if anywhere {
		pattern.WriteString(`(?:/` + segment + `|/` + member + `)*`)
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(rest, "/"), "/") {
		switch {
		case part == "{ONE}":
			pattern.WriteString("/" + member)
		case part == strings.ToUpper(part):
			pattern.WriteString("/" + segment)
		default:
			pattern.WriteString("/" + regexp.QuoteMeta(part))
		}
	}

	return regexp.MustCompile(pattern.String() + "$")
}
