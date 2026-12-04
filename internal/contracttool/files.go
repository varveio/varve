// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var simpleName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type files map[string]string

func (f files) add(name, data string) error {
	if !safeFile(name) {
		return fmt.Errorf("invalid fragment path %q", name)
	}
	if _, found := f[name]; found {
		return fmt.Errorf("duplicate fragment %q", name)
	}
	f[name] = data
	return nil
}

func safeFile(name string) bool {
	if !fs.ValidPath(name) || path.Ext(name) != ".yaml" || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if !simpleName.MatchString(part) {
			return false
		}
	}
	return true
}

func take(input files, used map[string]bool, name string) (string, error) {
	if !safeFile(name) {
		return "", fmt.Errorf("escaping or invalid fragment path %q", name)
	}
	if used[name] {
		return "", fmt.Errorf("duplicate indexed fragment %q", name)
	}
	body, ok := input[name]
	if !ok {
		return "", fmt.Errorf("missing indexed fragment %q", name)
	}
	used[name] = true
	return body, nil
}

func checkUsed(input files, used map[string]bool) error {
	for _, name := range slices.Sorted(maps.Keys(input)) {
		if !used[name] {
			return fmt.Errorf("%s:1: unindexed file", name)
		}
	}
	return nil
}

func loadTree(parent, kind string) (files, error) {
	base, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	info, err := base.Lstat(kind)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s: expected a directory, symlinks are not allowed", kind)
	}
	root, err := base.OpenRoot(kind)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	out := files{}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: expected a regular file, symlinks are not allowed", name)
		}
		base := d.Name()
		swap, _ := path.Match(".*.swp", base)
		if base == ".DS_Store" || strings.HasSuffix(base, "~") || swap {
			return nil
		}
		data, err := root.ReadFile(filepath.FromSlash(name))
		if err == nil {
			out[name] = string(data)
		}
		return err
	})
	return out, err
}

// A split publishes only complete, new contract directories. Refusing an
// existing tree protects edits and prevents stale fragments on repeated runs.
func writeTrees(parent string, trees map[string]files) error {
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".contracttool-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	kinds := slices.Sorted(maps.Keys(trees))
	for _, kind := range kinds {
		dest := filepath.Join(parent, kind)
		if _, err := os.Lstat(dest); err == nil {
			return fmt.Errorf("%s already exists", dest)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for name, body := range trees[kind] {
			if !safeFile(name) {
				return fmt.Errorf("invalid fragment path %q", name)
			}
			file := filepath.Join(stage, kind, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				return err
			}
			_, err = f.WriteString(body)
			if err := errors.Join(err, f.Close()); err != nil {
				return err
			}
		}
	}
	for _, kind := range kinds {
		if err := os.Rename(filepath.Join(stage, kind), filepath.Join(parent, kind)); err != nil {
			return err
		}
	}
	return nil
}

func writeBundle(parent, kind, body string) error {
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(parent, "."+kind+"-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(parent, kind+".yaml"))
}
