// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command contracttool splits, bundles and compares the Varve authoring contracts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"go.yaml.in/yaml/v4"
)

func splitContract(data string) (string, files, error) {
	s, err := parse(data)
	if err != nil {
		return "", nil, err
	}
	if !blockCollection(s.root, yaml.MappingNode) {
		return "", nil, errors.New("expected a block mapping for the contract")
	}
	switch {
	case member(s.root, "openapi") != nil:
		f, err := splitAPI(s)
		return "openapi", f, err
	case member(s.root, "cli") != nil:
		f, err := splitCLI(s)
		return "cli", f, err
	default:
		return "", nil, errors.New("expected a cli or openapi contract")
	}
}

func bundleContract(kind string, input files) (string, error) {
	s, err := bundleSource(kind, input)
	if err != nil {
		return "", err
	}
	return s.block(0, len(s.lines)), nil
}

func bundleSource(kind string, input files) (source, error) {
	index := cliIndex
	if kind == "openapi" {
		index = apiIndex
	}
	data, ok := input[index]
	if !ok {
		return source{}, fmt.Errorf("%s:1: missing index %s", index, index)
	}
	s, err := parseSource(data, index, nil)
	if err != nil {
		return source{}, err
	}
	if !blockCollection(s.root, yaml.MappingNode) || member(s.root, kind) == nil {
		return source{}, s.errorf(s.root.Line, "expected a block mapping with a %s section", kind)
	}
	if kind == "cli" {
		return bundleCLI(s, input)
	}
	return bundleAPI(s, input)
}

func blob(ctx context.Context, rev, kind string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "show", "--no-textconv", "--end-of-options", rev+":api/v1/"+kind+".yaml")
	data, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git show: %s", strings.TrimSpace(string(e.Stderr)))
	}
	return string(data), err
}

func splitInputs(ctx context.Context, rev, out string, paths []string, w io.Writer) error {
	kinds := []string{"cli", "openapi"}
	var inputs []string
	switch {
	case rev != "" && len(paths) == 0:
		for _, kind := range kinds {
			body, err := blob(ctx, rev, kind)
			if err != nil {
				return err
			}
			inputs = append(inputs, body)
		}
	case rev == "" && len(paths) == 1:
		body, err := os.ReadFile(paths[0])
		if err != nil {
			return err
		}
		inputs = []string{string(body)}
	default:
		return errors.New("split expects one contract path or --rev REV")
	}
	trees := map[string]files{}
	for _, data := range inputs {
		kind, f, err := splitContract(data)
		if err != nil {
			return err
		}
		joined, err := bundleContract(kind, f)
		if err != nil {
			return fmt.Errorf("%s: split produced an invalid tree: %w", kind, err)
		}
		if joined != data {
			if err := compare(w, kind, data, joined); err != nil {
				return err
			}
		}
		trees[kind] = f
	}
	return writeTrees(out, trees)
}

func run(ctx context.Context, args []string, w io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected split, bundle or compare (see internal/contracttool/README.md)")
	}
	mode := args[0]
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	var out, rev, tree string
	switch mode {
	case "split":
		flags.StringVar(&rev, "rev", "", "read both contracts at this Git revision")
		flags.StringVar(&out, "out", "", "parent directory for new authoring trees")
	case "bundle", "compare":
		flags.StringVar(&tree, "tree", "api/v1", "parent directory of authoring trees")
		if mode == "compare" {
			flags.StringVar(&rev, "base", "", "Git revision to compare against")
		} else {
			flags.StringVar(&out, "out", "", "directory for single-file contracts")
		}
	default:
		return fmt.Errorf("unknown command %q", mode)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if mode != "compare" && out == "" {
		return errors.New("--out is required")
	}
	kinds := []string{"cli", "openapi"}
	if mode == "split" {
		return splitInputs(ctx, rev, out, flags.Args(), w)
	}
	if flags.NArg() > 1 {
		return errors.New("expected at most one contract name")
	}
	if flags.NArg() == 1 {
		kind := flags.Arg(0)
		if kind != "cli" && kind != "openapi" {
			return fmt.Errorf("unknown contract %q", kind)
		}
		kinds = []string{kind}
	}
	if mode == "compare" && rev == "" {
		return errors.New("--base is required")
	}
	var problems []error
	bundles := map[string]string{}
	for _, kind := range kinds {
		input, err := loadTree(tree, kind)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		s, err := bundleSource(kind, input)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", kind, err))
			continue
		}
		body := s.block(0, len(s.lines))
		if mode == "compare" {
			base, err := blob(ctx, rev, kind)
			if err == nil {
				err = compare(w, kind, base, body)
			}
			problems = append(problems, err)
		}
		if kind == "openapi" {
			problems = append(problems, validate(ctx, s))
		}
		bundles[kind] = body
	}
	if err := errors.Join(problems...); err != nil {
		return err
	}
	if mode == "bundle" {
		for _, kind := range kinds {
			if err := writeBundle(out, kind, bundles[kind]); err != nil {
				return err
			}
		}
	}
	return nil
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
