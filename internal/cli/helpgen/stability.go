// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	_ "embed"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/varveio/varve/internal/buildinfo"
)

// knownLimits is the hand-written part of the stability page: the limits
// of this release a reader meets first, with links into the guide.
//
//go:embed known-limits.md.tmpl
var knownLimits string

// stabilityRules is the *Stability* rules file of the command line,
// relative to the rules folder, and stabilityHeading its first line.
const (
	stabilityRules   = "stability.md"
	stabilityHeading = "# Stability"
)

// stabilityPage makes the reference page that stands beside the download:
// the release edition, the *Stability* rules of the command line, which
// rules is the file of, and the known limits. The edition is the release
// an unstamped build is the development of: buildinfo.DevelopmentVersion
// without its "-dev" mark.
func stabilityPage(rules string) (string, error) {
	section, err := stabilitySection(rules)
	if err != nil {
		return "", err
	}
	edition := strings.TrimSuffix(buildinfo.DevelopmentVersion, "-dev")
	source := rulesSource + "/" + stabilityRules

	var out strings.Builder
	fmt.Fprintf(&out, "%s from %s and internal/cli/helpgen/known-limits.md.tmpl. DO NOT EDIT. -->\n\n", generatedMarker, source)
	out.WriteString("# Stability and known limits\n\n")
	fmt.Fprintf(&out, "Release edition: %s.\n\n", edition)
	out.WriteString("What a script may rely on in this release, and what it may not, as the\n")
	fmt.Fprintf(&out, "[*Stability* rules](../../%s) of the [command-line contract](../../%s) state it.\n", source, cliSource)
	out.WriteString("A name in italics between brackets, such as (*Help*), is a part of\n")
	out.WriteString("[those rules](../../api/v1/spec/README.md), and a name in code, such as `exit_codes`, a key of\n")
	out.WriteString("that contract: the [exit codes](exit-codes.md), [environment variables](environment.md)\n")
	out.WriteString("and [output formats](output-formats.md) pages list their rows.\n\n")
	out.WriteString(section)
	out.WriteString("\n## Known limits\n\n")
	out.WriteString(knownLimits)
	fmt.Fprintf(&out, "\n---\n\nGenerated from [`%s`](../../%s) and [`internal/cli/helpgen/known-limits.md.tmpl`](../../internal/cli/helpgen/known-limits.md.tmpl) by `make generate`. Change these sources, not this page.\n",
		source, source)

	return out.String(), nil
}

// stabilitySection returns the body of the *Stability* rules file without
// its heading. A heading of the body is put one level down, since the body
// stands under the page's own heading, and a link of the body that is
// relative to the rules folder is made relative to the reference folder,
// where the page is.
func stabilitySection(rules string) (string, error) {
	body, ok := strings.CutPrefix(rules, stabilityHeading+"\n")
	if !ok {
		return "", fmt.Errorf("%s: the file does not begin with %q", stabilityRules, stabilityHeading)
	}

	var out strings.Builder
	fenced := false
	for line := range strings.Lines(strings.TrimSpace(body) + "\n") {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "#") {
			out.WriteString("#")
		}
		out.WriteString(line)
	}

	return relativeLink.ReplaceAllStringFunc(out.String(), func(link string) string {
		target := link[len("]("):]
		if target == "" || strings.HasPrefix(target, "/") || strings.Contains(target, ":") {
			return link
		}

		return "](" + path.Join("../..", rulesSource, target)
	}), nil
}

// relativeLink finds the start of a Markdown link's target, up to the end
// of its path. A link to a heading of the page itself has no path.
var relativeLink = regexp.MustCompile(`\]\([^)#\s]*`)
