// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command optiongen writes the flags of storage add, storage check and
// storage edit that give a Bucket's options into the command-line contract, from the protocols
// this binary has (storage.Protocols). It replaces what is between the
// "# options:begin" and "# options:end" lines of those commands' files.
//
// Usage: optiongen [-check] api/v1/cli/commands
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/storage"
)

func main() {
	check := flag.Bool("check", false, "report a stale file and write nothing")
	flag.Parse()
	if err := run(flag.Arg(0), storage.Protocols(), *check); err != nil {
		fmt.Fprintln(os.Stderr, "optiongen:", err)
		os.Exit(1)
	}
}

func run(commands string, protocols []storage.BucketProtocol, check bool) error {
	regions, err := render(protocols)
	if err != nil {
		return err
	}
	for name, given := range regions {
		path := filepath.Join(commands, name)
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rendered, err := splice(string(current), given)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if bytes.Equal(current, []byte(rendered)) {
			continue
		}
		if check {
			return fmt.Errorf("%s is stale; run make generate", path)
		}
		if err := os.WriteFile(path, []byte(rendered), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// render returns the regions of each command's file, by the file's name.
// Two options that take one flag are refused.
func render(protocols []storage.BucketProtocol) (map[string]map[string]string, error) {
	var addFlags, addExcludes, checkFlags, editFlags, editExcludes strings.Builder
	seen := map[string]string{}
	for _, protocol := range protocols {
		for _, option := range protocol.Options {
			at := protocol.Name + "." + option.Name
			if other, taken := seen[option.Flag]; taken {
				return nil, fmt.Errorf("%s and %s both take --%s", other, at, option.Flag)
			}
			seen[option.Flag] = at

			for _, form := range option.AddFlags() {
				writeFlag(&addFlags, protocol, option, form, true)
				optional := option
				optional.Required = false
				writeFlag(&checkFlags, protocol, optional, form, true)
			}
			writeExcludes(&addExcludes, protocol, option, option.AddFlags())
			for _, form := range option.EditFlags() {
				writeFlag(&editFlags, protocol, option, form, false)
			}
			writeExcludes(&editExcludes, protocol, option, option.EditFlags())
		}
	}
	return map[string]map[string]string{
		"storage-add.yaml":   {"flags": addFlags.String(), "excludes": addExcludes.String()},
		"storage-check.yaml": {"flags": checkFlags.String(), "excludes": addExcludes.String()},
		"storage-edit.yaml":  {"flags": editFlags.String(), "excludes": editExcludes.String()},
	}, nil
}

func writeFlag(out *strings.Builder, protocol storage.BucketProtocol, option storage.BucketOption, form storage.OptionFlag, add bool) {
	fmt.Fprintf(out, "      - name: %s\n", form.Name)
	if form.Value != "" {
		fmt.Fprintf(out, "        value: %s\n", form.Value)
	}
	if add {
		fmt.Fprintf(out, "        for: '%s://'\n", protocol.Scheme)
	}
	sends, help := "options."+option.Name, option.Help
	switch form.Sets {
	case storage.OptionSetTrue:
		sends += ": true"
	case storage.OptionSetFalse:
		sends, help = sends+": false", "Turn off --"+option.Flag
	case storage.OptionRemove:
		sends, help = sends+": null", "Undo --"+option.Flag
	}
	if add && option.Required {
		help += " (required for " + protocol.Scheme + "://)"
	}
	fmt.Fprintf(out, "        sends: %s\n        help: %s\n", quote(sends), quote(help))
}

func writeExcludes(out *strings.Builder, protocol storage.BucketProtocol, option storage.BucketOption, forms []storage.OptionFlag) {
	if len(forms) == 2 {
		fmt.Fprintf(out, "      - [%s, %s]\n", forms[0].Name, forms[1].Name)
	}
	if protocol.Anonymous && option.NamesCredential() && len(forms) > 0 {
		fmt.Fprintf(out, "      - [anonymous, %s]\n", option.Flag)
	}
}

func quote(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// splice replaces what is inside each region of text, and refuses a region
// that is missing or has no end.
func splice(text string, regions map[string]string) (string, error) {
	for name, body := range regions {
		begin, end := "# options:begin "+name+"\n", "# options:end "+name+"\n"
		before, rest, found := strings.Cut(text, begin)
		_, after, ended := strings.Cut(rest, end)
		if !found || !ended {
			return "", fmt.Errorf("no region %q", name)
		}
		text = before + begin + body + end + after
	}
	return text, nil
}
