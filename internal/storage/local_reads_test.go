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
	"slices"
	"strconv"
	"strings"
	"testing"
)

// localReads are the existing reads of the server's own disk, environment
// or provider clients in the production files of internal/server,
// internal/storage, internal/explore, internal/listingread and
// internal/listingrun, each with the number of its references in that
// file. A composition that builds listingread's reads (listingread.New) or
// a runner (listingrun.New) inherits those listed for it. A server composed
// over another store and other readers runs these packages too, so what
// they read of the process belongs behind a reader the composition gives
// (storage.Machine, storage.Readers, explore.Readers, a Backend member).
// Remove an entry when its read moves; add one only with the reason it
// cannot.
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

	"listingread/bucket_children.go swathsource.Open":                    {1, "a Bucket's live lister when Options.OpenLive is nil"},
	"listingread/live_read.go swathsource.Open":                          {2, "a Bucket's live lister when Options.OpenLive is nil, and the walk of a Filesystem root handed in"},
	"listingread/refresh_observer.go swathsource.Open":                   {1, "a Bucket's live lister when Options.OpenLive is nil"},
	"listingread/refresh_observer.go localfs.NewSource":                  {1, "a refresh of a Filesystem walks this machine's disk"},
	"listingread/swath_listing.go swathremote.OpenObjects":               {1, "an inventory kept in an object store, with the provider's environment, unless Options.LocalOnly"},
	"listingread/swath_listing.go swathremote.OpenAnonymousObjects":      {1, "an inventory kept in an object store, anonymously, unless Options.LocalOnly"},
	"listingread/import_folder.go localfs.OpenDirectory":                 {1, "an inventory kept in a folder of this machine (OpenImportFolder)"},
	"listingread/import_folder.go localfs.OpenMemberDirectory":           {1, "an inventory kept in a folder of this machine (OpenImportFolder)"},
	"listingread/import_folder.go localfs.OpenMember":                    {1, "an inventory kept in a folder of this machine (OpenImportFolder)"},
	"listingread/import_filesystem_scope.go localfs.OpenSearchDirectory": {3, "the scope of a Filesystem listing placed again on this machine's disk"},
	"listingread/import_filesystem_scope.go localfs.OpenMemberDirectory": {1, "the scope of a Filesystem listing placed again on this machine's disk"},
	"listingread/inventory_refresh.go localfs.OpenSearchDirectory":       {1, "the root of a Filesystem whose inventory a refresh reads"},
	"listingread/live_read.go localfs.OpenMemberDirectory":               {1, "the folder of a Filesystem root handed in that a live read walks"},
	"listingread/swath_import.go localfs.OpenDirectory":                  {1, "the root of a Filesystem listing an import reads"},
	"listingread/temporary_inventory.go os.TempDir":                      {1, "the temporary listing of a Filesystem's path patterns, under os.TempDir (Options.RecordHome)"},
	"listingread/temporary_inventory.go filepath.Abs":                    {1, "the temporary listing of a Filesystem's path patterns, under os.TempDir (Options.RecordHome)"},
	"listingread/temporary_inventory.go filepath.EvalSymlinks":           {2, "the temporary listing's folder checked against the record's home (Options.RecordHome)"},
	"listingread/temporary_inventory.go os.MkdirTemp":                    {1, "the temporary listing of a Filesystem's path patterns"},
	"listingread/temporary_inventory.go os.Create":                       {1, "the temporary listing of a Filesystem's path patterns"},
	"listingread/temporary_inventory.go os.Open":                         {1, "the temporary listing's report"},
	"listingread/temporary_inventory.go os.RemoveAll":                    {1, "the temporary listing, removed once read"},
	"listingread/range_version.go swathlist.LockVersions":                {1, "the owner lock of the managed inventory in use, at its recorded location, held while a version is written into its folder"},

	"listingrun/runner.go swathlist.OpenWorkspace":       {1, "the runner's own folders under Options.Home, made for a listing it holds"},
	"listingrun/runner.go swathlist.InspectWorkspace":    {1, "the runner's own folders under Options.Home, read"},
	"listingrun/runner.go swathsource.CheckListingHost":  {1, "whether a Bucket's host resolves, asked of this machine's resolver before a child starts"},
	"listingrun/details.go listingread.OpenImportFolder": {1, "a managed listing's folder under Options.Home, measured"},
	"listingrun/details.go localfs.OpenMemberDirectory":  {1, "a managed listing's version manifests under Options.Home"},
	"listingrun/details.go localfs.OpenDirectory":        {1, "a managed listing's version manifests under Options.Home"},
	"listingrun/environment.go os.Environ":               {1, "the variables a host allows its children (AllowedEnvironment), which it passes as Options.Environment"},
}

// localEntryPoints are this package's own functions that read the
// process's disk, environment or provider clients, which a call
// elsewhere would reach without a new reference to os or a source open:
// a reference to one, other than its declaration, is a local read.
var localEntryPoints = map[string]bool{
	"readBucketLocation": true,
}

// swathlistReads are swathlist's functions that open a folder of listings
// or read or change a listing's files by their path.
var swathlistReads = []string{
	"OpenWorkspace", "InspectWorkspace",
	"ReadProgress", "ReadReport", "ReadManifest",
	"LockVersions", "CreateLock", "ProbeLock",
	"RemoveInventoryFiles", "RemoveStorageFolder",
}

// TestNoNewLocalReads fails on a reference, in a production file of
// internal/server, internal/storage, internal/explore, internal/listingread
// or internal/listingrun of any build, to one of these, unless localReads
// lists it:
//   - an os function that reads or changes the disk, the environment, the
//     host or the process (an os type, error or mode, and os.SameFile,
//     which compares what was read, pass);
//   - a filepath function that reads the disk;
//   - anything of io/ioutil, os/user or internal/buildinfo, whose settling
//     reads the executable (a composer passes a settled server.BuildStamp);
//   - a Swath source open, a live lister's (swathsource) or an object
//     store's (swathremote);
//   - a localfs open of a path, or its walking source;
//   - an open of a folder of listings (listingread.OpenImportFolder,
//     swathlist's OpenWorkspace and InspectWorkspace), and the host check
//     of a Bucket (swathsource.CheckHost, CheckListingHost);
//   - one of swathlist's functions that read or change the files of a
//     listing by its path (ReadProgress, ReadReport, ReadManifest,
//     LockVersions, CreateLock, ProbeLock, RemoveInventoryFiles,
//     RemoveStorageFolder), not through a Workspace opened for it;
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
		"SameFile": true, "Root": true,
	}
	guarded := map[string]bool{
		"os": true, "path/filepath": true, "io/ioutil": true, "os/user": true,
		"github.com/varveio/varve/internal/buildinfo": true, "github.com/varveio/swath/source": true,
		"github.com/varveio/varve/internal/swathsource": true, "github.com/varveio/varve/internal/swathremote": true,
		"github.com/varveio/varve/internal/localfs": true, "github.com/varveio/varve/internal/listingread": true,
		"github.com/varveio/varve/internal/swathlist": true,
	}
	reads := func(importPath, name string) bool {
		switch importPath {
		case "os":
			return !harmlessOS[name] && !strings.HasPrefix(name, "Err") && !strings.HasPrefix(name, "Mode")
		case "path/filepath":
			return name == "EvalSymlinks" || name == "Abs" || name == "Glob" || name == "Walk" || name == "WalkDir"
		case "io/ioutil", "os/user", "github.com/varveio/varve/internal/buildinfo":
			return true
		case "github.com/varveio/swath/source", "github.com/varveio/varve/internal/swathremote":
			return strings.HasPrefix(name, "Open")
		case "github.com/varveio/varve/internal/swathsource":
			// OpenInventory reads a dataset already opened.
			return (strings.HasPrefix(name, "Open") && name != "OpenInventory") || name == "CheckHost" || name == "CheckListingHost"
		case "github.com/varveio/varve/internal/localfs":
			return strings.HasPrefix(name, "Open") || name == "NewSource"
		case "github.com/varveio/varve/internal/listingread":
			return name == "OpenImportFolder"
		case "github.com/varveio/varve/internal/swathlist":
			return slices.Contains(swathlistReads, name)
		}
		return false
	}

	found := map[string]int{}
	files := token.NewFileSet()
	for _, dir := range []string{"server", "storage", "explore", "listingread", "listingrun"} {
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
