// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// localReads are the existing reads of the server's own disk, environment
// or provider clients in the production files of internal/server,
// internal/storage and internal/explore, each with the number of its
// references in that file. A server composed over another store and other
// readers runs these packages too, so what they read of the process belongs
// behind a reader the composition gives (storage.Machine, storage.Readers,
// explore.Readers, a Backend member). Remove an entry when its read moves;
// add one only with the reason it cannot.
var localReads = map[string]struct {
	count  int
	reason string
}{
	"server/inventories_wire.go os.Lstat":               {1, "whether a managed inventory's folder in the home is there to resume"},
	"storage/bucket_location_lookup.go os.Getenv":       {1, "the GCS emulator's host, for ProviderLocations"},
	"storage/bucket_location_lookup.go source.Open":     {2, "the provider's lookup from this process, ProviderLocations"},
	"storage/inventory_import.go filepath.EvalSymlinks": {2, "an imported listing's folder against the home's inventory store"},
	"storage/inventory_import.go os.Stat":               {1, "an imported listing's folder against the home's inventory store"},
	"storage/inventory_import.go os.ReadDir":            {1, "an imported listing's folder against the home's inventory store"},
	"storage/service.go readBucketLocation":             {1, "ProviderLocations, the lookup internal/service gives"},
}

// localEntryPoints are this package's own functions that read the
// process's disk, environment or provider clients, which a call
// elsewhere would reach without a new reference to os or a source open:
// a reference to one, other than its declaration, is a local read.
var localEntryPoints = map[string]bool{
	"readBucketLocation": true,
}

// TestNoNewLocalReads fails on a reference, in a production file of
// internal/server, internal/storage or internal/explore of any build, to
// one of these, unless localReads lists it:
//   - an os function that reads or changes the disk, the environment, the
//     host or the process (an os type, error or mode, and os.SameFile,
//     which compares what was read, pass);
//   - a filepath function that reads the disk;
//   - anything of io/ioutil, os/user or internal/buildinfo, whose settling
//     reads the executable (a composer passes a settled server.BuildStamp);
//   - a Swath source open;
//   - one of localEntryPoints.
//
// It also fails on a dot import of any of those packages. It reads names,
// not types, so it cannot see a read through a method of a value, such as
// an *os.File handed in; through a helper package it does not list; or
// through an unexported helper missing from localEntryPoints. What a
// composition gives (storage.Machine, storage.Readers) is the composer's
// to read and is not a read of these packages.
func TestNoNewLocalReads(t *testing.T) {
	harmlessOS := map[string]bool{
		"File": true, "FileInfo": true, "FileMode": true, "DirEntry": true,
		"PathError": true, "LinkError": true, "SyscallError": true,
		"PathSeparator": true, "PathListSeparator": true, "IsPathSeparator": true,
		"IsNotExist": true, "IsExist": true, "IsPermission": true, "IsTimeout": true,
		"SameFile": true,
	}
	guarded := map[string]bool{
		"os": true, "path/filepath": true, "io/ioutil": true, "os/user": true,
		"github.com/varveio/varve/internal/buildinfo": true, "github.com/varveio/swath/source": true,
	}
	reads := func(importPath, name string) bool {
		switch importPath {
		case "os":
			return !harmlessOS[name] && !strings.HasPrefix(name, "Err") && !strings.HasPrefix(name, "Mode")
		case "path/filepath":
			return name == "EvalSymlinks" || name == "Abs" || name == "Glob" || name == "Walk" || name == "WalkDir"
		case "io/ioutil", "os/user", "github.com/varveio/varve/internal/buildinfo":
			return true
		case "github.com/varveio/swath/source":
			return strings.HasPrefix(name, "Open")
		}
		return false
	}

	found := map[string]int{}
	files := token.NewFileSet()
	for _, dir := range []string{"server", "storage", "explore"} {
		entries, err := os.ReadDir(filepath.Join("..", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(files, filepath.Join("..", dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			imported := map[string]string{} // local name -> import path
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				local := path.Base(importPath)
				if spec.Name != nil {
					local = spec.Name.Name
				}
				if local == "." && guarded[importPath] {
					t.Errorf("%s: a dot import of %s hides its reads from this guard", files.Position(spec.Pos()), importPath)
				}
				imported[local] = importPath
			}
			declared := map[*ast.Ident]bool{}
			for _, decl := range file.Decls {
				if function, ok := decl.(*ast.FuncDecl); ok {
					declared[function.Name] = true
				}
			}
			ast.Inspect(file, func(node ast.Node) bool {
				if ident, ok := node.(*ast.Ident); ok && localEntryPoints[ident.Name] && !declared[ident] {
					site := dir + "/" + name + " " + ident.Name
					found[site]++
					if found[site] > localReads[site].count {
						t.Errorf("%s: %s reads the server's own disk, environment or provider: give it through a reader of the composition, or list it in localReads with its reason", files.Position(ident.Pos()), ident.Name)
					}
					return true
				}
				selector, ok := node.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := selector.X.(*ast.Ident)
				if !ok || !reads(imported[pkg.Name], selector.Sel.Name) {
					return true
				}
				site := dir + "/" + name + " " + pkg.Name + "." + selector.Sel.Name
				found[site]++
				if found[site] > localReads[site].count {
					t.Errorf("%s: %s.%s reads the server's own disk, environment or host: give it through a reader of the composition, or list it in localReads with its reason", files.Position(selector.Pos()), pkg.Name, selector.Sel.Name)
				}
				return true
			})
		}
	}
	for site, listed := range localReads {
		if found[site] < listed.count {
			t.Errorf("localReads lists %d of %s, which has %d: remove what moved", listed.count, site, found[site])
		}
	}
}
