// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// errRelinkChanged reports that the record or the disk changed while a
// relink looked: the registered paths under the path are not those looked
// at, or the disk spelled a moved path outside the spelling of the moved
// path above it. RelinkPath tries again.
var errRelinkChanged = errors.New("the paths changed during the relink")

// PathAlreadyRegisteredError reports a relink to a path that is
// registered, or has a registered path under it: Path is the first such
// path in path order.
type PathAlreadyRegisteredError struct {
	Path   string
	ToPath string
}

func (e *PathAlreadyRegisteredError) Error() string {
	return e.Path + " is registered already"
}

// RelinkSource is one registered path a relink would move, read from the
// record: the path, and the first key in Varve's namespace among its
// direct tags and attributes, empty when it has none.
type RelinkSource struct {
	Path        string
	ReservedKey string
}

// RelinkMove is one row a relink writes: the registered path it was, and
// the path it is written at.
type RelinkMove struct {
	From string
	To   string
}

// RelinkedPath is one path a relink moved: where it was, and its state as
// the relink's transaction left it.
type RelinkedPath struct {
	From  string
	State MetadataState
}

// RelinkPath registers path, and every registered path under it, at the
// same place under toPath instead, with their description, tags and
// attributes, all in one transaction. Nothing in the storage is moved,
// copied or measured: each path written is new, with no observation. A
// path that is not registered is ErrPathRecordNotFound.
//
// The refusals come in the order of relinkPath's checks: the path, then
// toPath, then a path that would move and carries a key of Varve's own,
// then the look at each path written, and last PATH_ALREADY_REGISTERED.
func (s *Service) RelinkPath(ctx context.Context, named NamedStorage, path, toPath string) ([]RelinkedPath, error) {
	if err := ValidatePath(named.ID, path); err != nil {
		return nil, err
	}

	for {
		moved, err := s.relinkOnce(ctx, named, path, toPath)
		if !errors.Is(err, errRelinkChanged) {
			return moved, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

// relinkOnce reads the paths that would move, checks them, looks at each
// path written and then writes, refusing with errRelinkChanged when the
// paths read at the write are not those looked at.
func (s *Service) relinkOnce(ctx context.Context, named NamedStorage, path, toPath string) ([]RelinkedPath, error) {
	sources, err := s.repository.RelinkSources(ctx, named, path)
	if err != nil {
		return nil, relinkError(named.ID, err)
	}
	if err := checkRelinkTarget(named.ID, path, toPath); err != nil {
		return nil, err
	}
	if err := checkRelinkKeys(sources); err != nil {
		return nil, err
	}

	moves, err := s.lookAtRelinkTargets(ctx, named.ID, path, toPath, sources)
	if err != nil {
		return nil, err
	}

	moved, err := s.repository.RelinkPath(ctx, named, moves, Instant(s.now()), func(current []RelinkSource) error {
		if err := checkRelinkKeys(current); err != nil {
			return err
		}
		if !slices.EqualFunc(current, moves, func(source RelinkSource, move RelinkMove) bool { return source.Path == move.From }) {
			return errRelinkChanged
		}

		return nil
	})
	if err != nil {
		return nil, relinkError(named.ID, err)
	}

	return moved, nil
}

// checkRelinkTarget refuses a toPath that is not a path of the storage's
// kind, or that is path itself, above it or under it; in a Bucket also one
// that ends in "/" when path does not, or the other way round. The root is
// above every path, so it is refused here.
func checkRelinkTarget(id extid.StorageID, path, toPath string) error {
	if err := ValidatePath(id, toPath); err != nil {
		return apierr.New(apierr.CodeInvalidPath, fmt.Sprintf(`"%s" is not a valid path for this storage`, toPath), map[string]any{"path": toPath})
	}

	refusal := ""
	switch {
	case toPath == path:
		refusal = "is the path itself"
	case slices.Contains(PathAndAbove(id, path), toPath):
		refusal = "is above the path"
	case slices.Contains(PathAndAbove(id, toPath), path):
		refusal = "is under the path"
	case storagepath.IsBucketObject(id.Type, path) != storagepath.IsBucketObject(id.Type, toPath):
		refusal = `must end in "/" when the path does, and only then`
	}
	if refusal != "" {
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"to_path" %s`, refusal), map[string]any{"field": "to_path"})
	}

	return nil
}

// checkRelinkKeys refuses to move a path that carries a key of Varve's own,
// naming the first such key in path order.
func checkRelinkKeys(sources []RelinkSource) error {
	for _, source := range sources {
		if source.ReservedKey != "" {
			return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is written by Varve itself: a path that carries it is not relinked`, source.ReservedKey), map[string]any{
				"key":    source.ReservedKey,
				"reason": "reserved",
			})
		}
	}

	return nil
}

// lookAtRelinkTargets gives each path that moves the path it is written
// at, with the look registerPath makes at a new path. toPath is looked at
// first; when the disk spells it otherwise, the target check is made
// again on that spelling, and the paths under it are placed under the
// spelling. A path under it that the disk spells outside the spelling of
// the nearest moved path above it is errRelinkChanged, so that no subtree
// is written split.
func (s *Service) lookAtRelinkTargets(ctx context.Context, id extid.StorageID, path, toPath string, sources []RelinkSource) ([]RelinkMove, error) {
	moves := make([]RelinkMove, 0, len(sources))
	for _, source := range sources {
		target := toPath + strings.TrimPrefix(source.Path, path)
		stored, err := s.lookAtNewPath(ctx, id, target)
		if err != nil {
			return nil, err
		}

		if source.Path == path && stored != toPath {
			if err := checkRelinkTarget(id, path, stored); err != nil {
				return nil, err
			}
			toPath = stored
		}
		if above, ok := nearestMoveAbove(id, moves, source.Path); ok && !slices.Contains(PathAndAbove(id, stored), above.To) {
			return nil, errRelinkChanged
		}
		moves = append(moves, RelinkMove{From: source.Path, To: stored})
	}

	return moves, nil
}

// nearestMoveAbove finds, among moves in path order, the move of the
// nearest path above path.
func nearestMoveAbove(id extid.StorageID, moves []RelinkMove, path string) (RelinkMove, bool) {
	above := PathAndAbove(id, path)[1:]
	for index := len(moves) - 1; index >= 0; index-- {
		if slices.Contains(above, moves[index].From) {
			return moves[index], true
		}
	}

	return RelinkMove{}, false
}

// relinkError maps the repository's refusals to the contract's errors.
func relinkError(id extid.StorageID, err error) error {
	var registered *PathAlreadyRegisteredError
	switch {
	case errors.Is(err, ErrPathIsRoot):
		return apierr.New(apierr.CodePathIsRoot, "the root of a storage is not relinked", map[string]any{
			"storage_id": id.String(),
		})
	case errors.As(err, &registered):
		return apierr.New(apierr.CodePathAlreadyRegistered, fmt.Sprintf("%s is registered already", registered.Path), map[string]any{
			"storage_id": id.String(),
			"path":       registered.Path,
			"to_path":    registered.ToPath,
		})
	default:
		return MapStorageNotFound(id, err)
	}
}
