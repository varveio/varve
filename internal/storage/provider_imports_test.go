// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestProductionProviderImports keeps provider SDK imports behind Swath,
// including in files selected only by build tags.
func TestProductionProviderImports(t *testing.T) {
	files := token.NewFileSet()
	for _, dir := range []string{"internal", "cmd"} {
		root := filepath.Join("..", "..", dir)
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}

			file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				// Swath remote.OpenWith cannot open anonymous datasets. Only
				// this adapter builds unsigned clients for the pinned objfile readers.
				if path == filepath.Join(root, "swathremote", "anonymous.go") {
					switch importPath {
					case "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob",
						"github.com/aws/aws-sdk-go-v2/aws",
						"github.com/aws/aws-sdk-go-v2/config",
						"github.com/aws/aws-sdk-go-v2/service/s3":
						continue
					}
				}
				for _, provider := range []string{"cloud.google.com/go", "google.golang.org/api", "github.com/aws", "github.com/Azure"} {
					if importPath == provider || strings.HasPrefix(importPath, provider+"/") {
						t.Errorf("%s imports provider SDK %q", files.Position(spec.Pos()), importPath)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
