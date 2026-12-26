// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathrun"
)

// InventorySupervised reports whether the workspace's supervisor lock is
// held. An unreadable workspace or lock leaves supervision unknown.
func (runner Runner) InventorySupervised(ctx context.Context, storageID extid.StorageID, id extid.Payload) *bool {
	workspace, err := runner.inspect(storageID)
	if err != nil {
		return nil
	}
	defer workspace.Close()

	held, err := workspace.ProbeSupervisor(ctx, workspace.Files(extid.NewInventoryID(id).String()))
	if err != nil {
		return nil
	}
	return &held
}

// InventoryResumeReason reads the workspace without claiming it. The
// resume operation makes its own decision after acquiring ownership.
func (runner Runner) InventoryResumeReason(storageID extid.StorageID, id extid.Payload) storage.InventoryResumeReason {
	workspace, err := runner.inspect(storageID)
	if err != nil {
		return workspaceResumeReason(false, false, err)
	}
	defer workspace.Close()

	return workspaceResumeReason(workspace.ResumeFolder(workspace.Files(extid.NewInventoryID(id).String())))
}

func workspaceResumeReason(checkpointed, empty bool, err error) storage.InventoryResumeReason {
	switch {
	case errors.Is(reopenError(err), storage.ErrListingFilesMissing):
		return storage.InventoryResumeMissing
	case err != nil:
		return ""
	case checkpointed:
		return storage.InventoryResumeCheckpoint
	case empty:
		return storage.InventoryResumeNotStarted
	default:
		return storage.InventoryResumeAnew
	}
}

// Progress maps the current Swath sample to the reported counts and
// phase.
func (runner Runner) Progress(storageID extid.StorageID, id extid.Payload) *storage.InventoryProgress {
	workspace, err := runner.inspect(storageID)
	if err != nil {
		return nil
	}
	defer workspace.Close()

	sample, err := workspace.ReadProgress(workspace.Files(extid.NewInventoryID(id).String()))
	if err != nil || sample == nil {
		return nil
	}
	return &storage.InventoryProgress{
		EntryCount:         sample.RowsFetched,
		RetainedEntryCount: sample.RowsRetained,
		SizeBytes:          sample.ObjectBytes,
		UpdatedAt:          sample.AsOf,
		Phase:              inventorySamplePhase(sample.State),
	}
}

// inventorySamplePhase maps Swath's progress state to a public phase.
func inventorySamplePhase(state string) storage.InventoryProgressPhase {
	switch state {
	case "listing":
		return storage.InventoryProgressListing
	case "draining":
		return storage.InventoryProgressDraining
	case "publishing":
		return storage.InventoryProgressPublishing
	case "done", "failed":
		return storage.InventoryProgressFinished
	default:
		return ""
	}
}

// InventoryStoredBytes measures a managed inventory's initial and retained
// version manifests and the distinct listing files they name; the initial
// one is manifest.json, never the version swath's CURRENT names. Each is
// read with the reads' limits (listingread.Reads.DatasetLimits), in one
// read the reads admit (listingread.Reads.Admit). An unreadable manifest
// or listing file, or a read not admitted, leaves the size unknown.
func (runner Runner) InventoryStoredBytes(ctx context.Context, storageID extid.StorageID, id extid.Payload, digest string) *int64 {
	if runner.home == "" && runner.homeFolder == nil {
		return nil
	}
	ctx, release, err := runner.reads.Admit(ctx)
	if err != nil {
		return nil
	}
	defer release()
	var (
		folder   *listingread.ImportFolder
		runRoot  *os.Root
		location string
	)
	if runner.homeFolder != nil {
		workspace, err := swathlist.InspectWorkspaceIn(runner.homeFolder, inventoriesFolder, storageID.String())
		if err != nil {
			return nil
		}
		runRoot, err = workspace.OpenFolder(workspace.Files(extid.NewInventoryID(id).String()))
		_ = workspace.Close()
		if err != nil {
			return nil
		}
		folder = listingread.ImportFolderOf(runRoot)
	} else {
		location = filepath.Join(runner.home, inventoriesFolder, storageID.String(), extid.NewInventoryID(id).String())
		folder, err = listingread.OpenImportFolder(ctx, location)
		if err != nil {
			return nil
		}
	}
	defer func() { _ = folder.Close() }()

	dataset, err := runner.reads.OpenFolderVersion(ctx, folder, digest)
	if err != nil {
		return nil
	}
	limits := runner.reads.DatasetLimits()
	initialDigest := strings.ToLower(digest)
	lineage := dataset.Metadata().InitialManifestSHA256
	var sizes []int64
	files := make(map[string]struct{})
	collect := func(dataset *reader.Dataset) {
		manifest := dataset.Metadata().Manifest
		sizes = append(sizes, int64(len(manifest.Manifest)))
		for _, part := range manifest.Files() {
			files[part.Path] = struct{}{}
		}
		_ = dataset.Close()
	}
	collect(dataset)

	if lineage != nil {
		initial, err := reader.Open(ctx, folder, seekparquet.OpenOptions{ManifestPath: seekparquet.ManifestName, Limits: limits})
		if err != nil {
			return nil
		}
		initialDigest = *lineage
		if listingread.ManifestSHA256(initial.Metadata()) != initialDigest {
			_ = initial.Close()
			return nil
		}
		collect(initial)
	}

	var versions []string
	if runRoot != nil {
		versions, err = retainedManifestDigestsIn(runRoot)
	} else {
		versions, err = retainedManifestDigests(ctx, location, folder)
	}
	if err != nil {
		return nil
	}
	for _, version := range versions {
		if version == initialDigest || strings.EqualFold(version, digest) {
			continue
		}
		path := inventoryVersionManifestDir + "/" + version + ".json"
		dataset, err := reader.Open(ctx, folder, seekparquet.OpenOptions{ManifestPath: path, Limits: limits})
		if err != nil {
			var semantic *reader.SemanticError
			var limit *seekparquet.LimitError
			code := seekparquet.RefusalCodeOf(err)
			parseLimit := errors.As(err, &limit) &&
				(limit.Limit == seekparquet.LimitManifestNesting || limit.Limit == seekparquet.LimitParts)
			parseFailure := code == seekparquet.CodeInvalidManifest || code == seekparquet.CodeUnsupportedVersion ||
				errors.As(err, &semantic) || parseLimit
			if parseFailure && unrelatedManifest(ctx, folder, path, initialDigest, limits.ManifestBytes) {
				continue
			}
			return nil
		}
		metadata := dataset.Metadata()
		if parent := metadata.InitialManifestSHA256; parent == nil || *parent != initialDigest {
			_ = dataset.Close()
			continue
		}
		if listingread.ManifestSHA256(metadata) != version {
			_ = dataset.Close()
			return nil
		}
		collect(dataset)
	}

	for path := range files {
		file, err := folder.Open(ctx, path)
		if err != nil {
			return nil
		}
		sizes = append(sizes, file.Size())
		_ = file.Close()
	}
	return swathrun.DatasetSize(0, sizes)
}

// unrelatedManifest checks only the lineage of a readable JSON object
// that failed full manifest parsing, of at most manifestBytes, zero for
// the reader's default. An unknown lineage leaves the measurement
// unresolved when the candidate cannot be decoded.
func unrelatedManifest(ctx context.Context, folder *listingread.ImportFolder, path, initialDigest string, manifestBytes int64) bool {
	file, err := folder.Open(ctx, path)
	if err != nil {
		return false
	}
	defer file.Close()

	// SeekParquet's default manifest size limit.
	manifestLimit := cmp.Or(manifestBytes, 64<<20)
	size := file.Size()
	if size < 0 || size > manifestLimit {
		return false
	}
	raw, err := io.ReadAll(io.NewSectionReader(file, 0, size))
	if err != nil || int64(len(raw)) != size {
		return false
	}

	input := manifestJSON(raw)
	var parent string
	return input.readLineage(0, &parent) && len(input.trimSpace()) == 0 && parent != initialDigest
}

// manifestJSON reads the lineage from a size-bounded manifest. It validates
// skipped values without the standard decoder's container depth limit.
type manifestJSON []byte

func (input *manifestJSON) readLineage(level int, parent *string) bool {
	if !input.take('{') {
		return false
	}
	if input.take('}') {
		return true
	}

	// SeekParquet matches extension keys exactly, while Swath decodes
	// the parent as a struct field.
	objects := [...]string{"extensions", "swath"}
	for {
		key, ok := input.readKey()
		if !ok {
			return false
		}
		switch {
		case level < len(objects) && key == objects[level]:
			if raw := input.trimSpace(); len(raw) > 0 && raw[0] == '{' {
				if !input.readLineage(level+1, parent) {
					return false
				}
			} else if !bytes.Equal(input.scalar(), []byte("null")) {
				return false
			}
		case level == len(objects) && strings.EqualFold(key, "initial_manifest_sha256"):
			var value *string
			if err := json.Unmarshal(input.scalar(), &value); err != nil {
				return false
			}
			*parent = ""
			if value != nil {
				*parent = *value
			}
		default:
			if !input.skipValue() {
				return false
			}
		}
		if !input.take(',') {
			return input.take('}')
		}
	}
}

// skipValue validates one JSON value with an explicit stack of closing
// delimiters. The manifest size bounds the stack even for untrusted input.
func (input *manifestJSON) skipValue() bool {
	var closers []byte
	for {
		switch {
		case input.take('{'):
			if !input.take('}') {
				closers = append(closers, '}')
				if !input.skipKey() {
					return false
				}
				continue
			}
		case input.take('['):
			if !input.take(']') {
				closers = append(closers, ']')
				continue
			}
		default:
			if !json.Valid(input.scalar()) {
				return false
			}
		}

		for len(closers) > 0 && input.take(closers[len(closers)-1]) {
			closers = closers[:len(closers)-1]
		}
		if len(closers) == 0 {
			return true
		}
		if !input.take(',') || (closers[len(closers)-1] == '}' && !input.skipKey()) {
			return false
		}
	}
}

func (input *manifestJSON) readKey() (string, bool) {
	raw := input.scalar()
	var key string
	ok := len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &key) == nil && input.take(':')
	return key, ok
}

func (input *manifestJSON) skipKey() bool {
	raw := input.scalar()
	return len(raw) > 0 && raw[0] == '"' && json.Valid(raw) && input.take(':')
}

// scalar isolates a JSON literal for validation by encoding/json.
func (input *manifestJSON) scalar() []byte {
	raw := input.trimSpace()
	end := 0
	if len(raw) > 0 && raw[0] == '"' {
		end = 1
		for end < len(raw) {
			ch := raw[end]
			end++
			if ch == '"' {
				break
			}
			if ch == '\\' && end < len(raw) {
				end++
			}
		}
	} else {
		for end < len(raw) && !strings.ContainsRune(" \t\r\n{}[],:", rune(raw[end])) {
			end++
		}
	}
	*input = raw[end:]
	return raw[:end]
}

func (input *manifestJSON) take(ch byte) bool {
	raw := input.trimSpace()
	if len(raw) == 0 || raw[0] != ch {
		return false
	}
	*input = raw[1:]
	return true
}

func (input *manifestJSON) trimSpace() []byte {
	*input = bytes.TrimLeft(*input, " \t\r\n")
	return *input
}

// inventoryVersionManifestDir is where Swath writes later manifests.
const inventoryVersionManifestDir = "manifests"

// retainedManifestDigestsIn lists Swath's digest-named version manifests
// through the already-open inventory run folder root without reopening any
// path, following links, or blocking on a named pipe.
func retainedManifestDigestsIn(root *os.Root) ([]string, error) {
	manifests, err := swathlist.OpenChildFolder(root, inventoryVersionManifestDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer manifests.Close()
	entries, err := fs.ReadDir(manifests.FS(), ".")
	if err != nil {
		return nil, err
	}
	var digests []string
	for _, entry := range entries {
		digest, ok := strings.CutSuffix(entry.Name(), ".json")
		if ok && len(digest) == 64 && strings.Trim(digest, "0123456789abcdef") == "" {
			digests = append(digests, digest)
		}
	}
	return digests, nil
}

// retainedManifestDigests lists Swath's digest-named version manifests.
// Match the directory opened for enumeration to the one reached from the
// anchored inventory folder before reading it. The relative opener on its
// own grants search access only.
func retainedManifestDigests(ctx context.Context, location string, folder *listingread.ImportFolder) ([]string, error) {
	member, err := localfs.OpenMemberDirectory(ctx, folder.Directory(), inventoryVersionManifestDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer member.Close()
	expected, err := member.Stat()
	if err != nil {
		return nil, err
	}
	dir, err := localfs.OpenDirectory(ctx, filepath.Join(location, inventoryVersionManifestDir))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(expected, info) {
		return nil, fs.ErrInvalid
	}

	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var digests []string
	for _, name := range names {
		digest, ok := strings.CutSuffix(name, ".json")
		if ok && len(digest) == 64 && strings.Trim(digest, "0123456789abcdef") == "" {
			digests = append(digests, digest)
		}
	}
	return digests, nil
}
