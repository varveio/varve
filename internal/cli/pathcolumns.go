// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

// pathRow is one registered path in a list, from listPaths or queryPaths.
type pathRow struct {
	storageID    string
	path         string
	observation  *apiv1.Observation
	registeredAt apiv1.Timestamp
	tags         apiv1.Tags
	description  *string
	attributes   apiv1.Attributes
	match        *apiv1.PathMatch
}

func rowOfPath(path apiv1.Path) pathRow {
	return pathRow{
		storageID:    string(path.StorageID),
		path:         path.Path,
		observation:  path.Observation,
		registeredAt: path.RegisteredAt,
		tags:         path.Tags,
		description:  path.Description,
		attributes:   path.Attributes,
	}
}

func rowOfQueryItem(item apiv1.PathQueryItem) pathRow {
	return pathRow{
		storageID:    string(item.StorageID),
		path:         item.Path,
		observation:  item.Observation,
		registeredAt: item.RegisteredAt,
		tags:         item.Tags,
		description:  item.Description,
		attributes:   item.Attributes,
		match:        item.Match,
	}
}

// fileCount is subtree.file_count, 1 for a file or object, nil when the
// observation has none.
func (r pathRow) fileCount() *int64 {
	observation := r.observation
	switch {
	case observation == nil:
		return nil
	case observation.Kind == apiv1.ObservedKindFile || observation.Kind == apiv1.ObservedKindObject:
		one := int64(1)
		return &one
	case observation.Subtree != nil:
		return &observation.Subtree.FileCount
	default:
		return nil
	}
}

// registeredPathColumns are the columns of paths --nearest, also used by path receipts.
func (s *session) registeredPathColumns(ctx context.Context, list listFigures) []column[pathRow] {
	attributes := valueColumn("ATTRIBUTES", "attributes", func(r pathRow) any {
		if len(r.attributes) == 0 {
			return apiv1.Attributes{}
		}
		return r.attributes
	})
	attributes.show = tsvOnly
	return append(append(s.registeredColumns(ctx, list), attributes), subtreeLeftOutColumns()...)
}

// registeredColumns are the columns shared by paths, find and search, their
// size columns headed for list. A path prints as a TARGET with its
// storage's slug.
func (s *session) registeredColumns(ctx context.Context, list listFigures) []column[pathRow] {
	now := s.app.now()
	first, second := figureColumns(list, func(r pathRow) bool { return s.onDisk(ctx, r.storageID) }, func(r pathRow) (*int64, *int64, bool) {
		size, allocated, _ := observedSizes(r.observation)
		return size, allocated, observationIsLowerBound(r.observation)
	})
	return []column[pathRow]{
		{
			header:   "PATH",
			tsvNames: []string{"storage_id", "path"},
			fit:      true,
			text: func(r pathRow) string {
				return printableTarget(s.rowAddress(ctx, r.storageID, r.path))
			},
			tsv: func(r pathRow) []string { return []string{tsvValue(r.storageID), tsvValue(r.path)} },
		},
		valueColumn("KIND", "kind", func(r pathRow) any {
			if r.observation == nil {
				return nil
			}
			return string(r.observation.Kind)
		}),
		{
			header:   "FILES",
			tsvNames: []string{"file_count"},
			text:     func(r pathRow) string { return countCell(r.fileCount(), observationIsLowerBound(r.observation)) },
			tsv:      func(r pathRow) []string { return []string{tsvValue(r.fileCount())} },
		},
		first,
		{
			header:   "REFRESHED",
			tsvNames: []string{"observed_at"},
			text: func(r pathRow) string {
				if r.observation == nil {
					return "never"
				}
				return age(now, r.observation.ObservedAt)
			},
			tsv: func(r pathRow) []string {
				if r.observation == nil {
					return []string{tsvNull}
				}
				return []string{wireTime(r.observation.ObservedAt)}
			},
		},
		second,
		{
			header:   "MODIFIED",
			tsvNames: []string{"last_modified_at"},
			show:     wideOnly,
			text: func(r pathRow) string {
				_, _, modified := observedSizes(r.observation)
				return timeCell(now, modified)
			},
			tsv: func(r pathRow) []string {
				_, _, modified := observedSizes(r.observation)
				return []string{timeTSV(modified)}
			},
		},
		{
			header:   "COVERAGE",
			tsvNames: []string{"coverage"},
			show:     wideOnly,
			text: func(r pathRow) string {
				if r.observation == nil {
					return unknownCell
				}
				return string(r.observation.Coverage)
			},
			tsv: func(r pathRow) []string {
				if r.observation == nil {
					return []string{tsvNull}
				}
				return []string{string(r.observation.Coverage)}
			},
		},
		{
			header:   "REGISTERED",
			tsvNames: []string{"registered_at"},
			show:     wideOnly,
			text:     func(r pathRow) string { return age(now, r.registeredAt) },
			tsv:      func(r pathRow) []string { return []string{wireTime(r.registeredAt)} },
		},
		{
			header:   "TAGS",
			tsvNames: []string{"tags"},
			show:     wideOnly,
			text:     func(r pathRow) string { return tagPairs(r.tags) },
			tsv:      func(r pathRow) []string { return []string{tsvValue(map[string]string(r.tags))} },
		},
		{
			header:   "DESCRIPTION",
			tsvNames: []string{"description"},
			show:     wideOnly,
			text: func(r pathRow) string {
				if r.description == nil {
					return ""
				}
				return *r.description
			},
			tsv: func(r pathRow) []string { return []string{tsvValue(r.description)} },
		},
	}
}

// tagPairs writes tags as key=value in key order, separated by a space.
func tagPairs(tags apiv1.Tags) string {
	pairs := make([]string, 0, len(tags))
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		pairs = append(pairs, key+"="+tags[key])
	}

	return strings.Join(pairs, " ")
}

// onDisk says whether the storage with ID id prints its figures as space on
// disk, as a machine's Filesystem does; a Bucket's are sizes, and so are those
// of a Filesystem of no machine, whose listings record no space on disk
// (api/v1/spec/cli/output-human.md#read-a-byte-figure, *Read a byte figure*).
// A Filesystem that cannot be read is taken for a machine's.
func (s *session) onDisk(ctx context.Context, id string) bool {
	if !strings.HasPrefix(id, string(extid.Filesystem)+"_") {
		return false
	}
	if s.target != nil && s.target.storage.ID == id {
		return s.target.storage.ShownOnDisk()
	}
	storage, err := s.getStorage(ctx, id)

	return err != nil || storage.ShownOnDisk()
}

// onDiskText is a space on disk in words: "4.0 KiB on disk", and
// "— on disk" when it is not known.
func onDiskText(size *int64) string {
	return sizeOrUnknown(size) + " on disk"
}

// mixedFigures is the note under a list whose rows are of a machine's
// Filesystem and of a Bucket: their figures under SIZE differ.
// mixedRemoteFigures is that note where a row that shows its size is of a
// Filesystem of no machine.
const (
	mixedFigures       = "Filesystem rows show space on disk. Bucket rows show size."
	mixedRemoteFigures = "Rows of a machine's Filesystem show space on disk. The other rows show size."
)

// listFigures says which figure a list's rows show, their space on disk or
// their size, which heads its size columns (figureColumns), and whether the
// list is printed wide with both of them. remote says that a row that shows
// its size is of a Filesystem.
type listFigures struct {
	disk, size, remote, wide bool
}

// figuresOfRows is listFigures of rows, id being a row's storage ID.
func figuresOfRows[T any](ctx context.Context, s *session, rows []T, id func(T) string) listFigures {
	var list listFigures
	for _, row := range rows {
		storage := id(row)
		if s.onDisk(ctx, storage) {
			list.disk = true
			continue
		}
		list.size = true
		list.remote = list.remote || strings.HasPrefix(storage, string(extid.Filesystem)+"_")
	}

	return list
}

// storageFigures is listFigures of a list of one storage's rows.
func storageFigures(storage apiv1.Storage) listFigures {
	disk := storage.ShownOnDisk()

	return listFigures{disk: disk, size: !disk}
}

// diskOnly says that every row shows its space on disk.
func (list listFigures) diskOnly() bool {
	return list.disk && !list.size
}

// note writes mixedFigures under a list of both figures in a table, whose
// SIZE holds each row's own figure; a wide list of both has every row's size
// under SIZE and needs none.
func (list listFigures) note(a *app, command *cobra.Command) {
	switch {
	case !list.disk || !list.size || list.wide:
	case list.remote:
		a.note(command, mixedRemoteFigures)
	default:
		a.note(command, mixedFigures)
	}
}

// figureColumns are a list's two size columns, size_bytes and then
// allocated_bytes in tsv. When every row shows its space on disk, the first
// is headed ON DISK and holds it, and the second, in wide, is SIZE and holds
// the size. Otherwise the first is headed SIZE and the second ON DISK; the
// second holds every row's space on disk, — where none is recorded. The first
// holds every row's size in wide, and in a table a row's own figure, the space
// on disk of the rows disk is true for, which the list's note says
// (listFigures.note). figures are a row's size, its space on disk and whether
// they are lower bounds.
func figureColumns[T any](list listFigures, disk func(T) bool, figures func(T) (*int64, *int64, bool)) (column[T], column[T]) {
	ownFigure := list.diskOnly() || !list.wide
	first := column[T]{
		header:   "SIZE",
		tsvNames: []string{"size_bytes"},
		text: func(row T) string {
			size, allocated, bounded := figures(row)
			if ownFigure && disk(row) {
				size = allocated
			}
			return sizeCell(size, bounded)
		},
		tsv: func(row T) []string {
			size, _, _ := figures(row)
			return []string{tsvValue(size)}
		},
	}
	second := column[T]{
		header:   "ON DISK",
		tsvNames: []string{"allocated_bytes"},
		show:     wideOnly,
		text: func(row T) string {
			_, allocated, bounded := figures(row)
			return sizeCell(allocated, bounded)
		},
		tsv: func(row T) []string {
			_, allocated, _ := figures(row)
			return []string{tsvValue(allocated)}
		},
	}
	if list.diskOnly() {
		first.header, second.header = "ON DISK", "SIZE"
		second.text = func(row T) string {
			size, _, bounded := figures(row)
			return sizeCell(size, bounded)
		}
	}

	return first, second
}

// countCell is a count in a cell: ≥ before a lower bound, — when unknown.
func countCell(count *int64, truncated bool) string {
	if count == nil {
		return unknownCell
	}

	return cellBound(strconv.FormatInt(*count, 10), truncated)
}

// sizeCell is countCell for a size.
func sizeCell(size *int64, truncated bool) string {
	if size == nil {
		return unknownCell
	}

	return cellBound(formatBytes(*size), truncated)
}

// timeCell is a time in a cell, an age; — when there is none.
func timeCell(now time.Time, at *apiv1.Timestamp) string {
	if at == nil {
		return unknownCell
	}

	return age(now, *at)
}

func timeTSV(at *apiv1.Timestamp) string {
	if at == nil {
		return tsvNull
	}

	return wireTime(*at)
}
