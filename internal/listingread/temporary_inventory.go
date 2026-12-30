// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func (source *liveReads) temporaryPatterns(ctx context.Context, id extid.StorageID, target *os.File, folder string, budget time.Duration) (summary pathshape.Summary, facts explore.LiveRead, err error) {
	rootFacts, err := swathlocal.ReadRootFacts(ctx, target)
	if err != nil {
		return summary, facts, liveReadError(ctx, err)
	}
	base, err := temporaryInventoryBase(source.recordHome)
	if err != nil {
		return summary, facts, err
	}
	dir, err := os.MkdirTemp(base, "varve-summary-")
	if err != nil {
		return summary, facts, temporaryInventoryError(err)
	}
	defer func() {
		if cleanup := os.RemoveAll(dir); cleanup != nil && err == nil {
			err = apierr.Wrap(apierr.CodeUnavailable, "cannot remove the temporary inventory", nil, cleanup)
		}
	}()

	file, err := os.Create(filepath.Join(dir, "listing.jsonl"))
	if err != nil {
		return summary, facts, temporaryInventoryError(err)
	}
	defer file.Close()

	listCtx, cancel := listingContext(ctx, budget)
	defer cancel()

	rows := &temporaryInventory{file: file, remaining: source.limits.summaryRowLimit()}
	options := command.ListOptions{
		Root:         &command.HeldRoot{Dir: target, URI: "varve:temporary"},
		Format:       "jsonl",
		NoLinkTarget: true,
		Columns:      []string{"key", "kind", "size", "allocated_bytes", "dev", "inode", "nlink"},
		Stdout:       rows, Stderr: io.Discard, Report: filepath.Join(dir, "report.json"),
	}
	if runtime.GOOS == "windows" {
		options.Metadata = "links"
	}
	if relative, err := filepath.Rel(folder, dir); err == nil && filepath.IsLocal(relative) {
		// The inventory may be on the Filesystem being listed. Exclude its
		// private directory, including the report and the file being written.
		options.ExcludeRegex = []string{"^" + regexp.QuoteMeta(filepath.ToSlash(relative)) + "(/|$)"}
	}

	var progress storage.LiveProgress
	options.Progress = func(update command.ListProgress) {
		progress = storage.LiveProgress{Phase: "listing", Entries: update.RowsFetched}
		if update.ObjectBytes != nil {
			progress.Bytes = *update.ObjectBytes
		}
		storage.ReportLiveProgress(ctx, progress)
	}
	result, listErr := command.List(listCtx, options)
	facts.Finished = storage.Instant(time.Now())
	if ctx.Err() != nil {
		return summary, facts, ctx.Err()
	}
	facts.Stopped = errors.Is(listCtx.Err(), context.DeadlineExceeded) && errors.Is(listErr, context.DeadlineExceeded)
	if rows.writeErr != nil {
		return summary, facts, temporaryInventoryError(rows.writeErr)
	}
	if listErr != nil && !facts.Stopped && !rows.limited && result.Class != "incomplete" {
		if result.Class == "disk_full" {
			return summary, facts, apierr.Wrap(apierr.CodeUnavailable, "the disk for the temporary inventory is full", nil, listErr)
		}
		// A folder the listing could not read is told as a live read
		// tells it, as du does: never as a write of the inventory.
		if errors.Is(listErr, os.ErrPermission) || errors.Is(listErr, listing.ErrAuth) || errors.Is(listErr, listing.ErrNotFound) || errors.Is(listErr, listing.ErrNotDirectory) || errors.Is(listErr, listing.ErrOtherDevice) {
			return summary, facts, liveReadError(ctx, listErr)
		}
		return summary, facts, temporaryInventoryError(listErr)
	}
	if !facts.Stopped && !rows.limited {
		if len(rows.partial) > 0 {
			return summary, facts, temporaryInventoryError(io.ErrUnexpectedEOF)
		}
		facts.Unread, err = temporaryInventoryUnread(options.Report)
		if err != nil {
			return summary, facts, liveReadError(ctx, err)
		}
	}

	progress.Phase = "finding patterns"
	storage.ReportLiveProgress(ctx, progress)
	discovery := patternDiscovery{rows: source.limits.summaryRowLimit()}
	read := filesystemPatternRead{oneFilesystem: true, root: rootFacts.Device, rootBlocks: rootFacts.AllocatedBytes, limit: source.limits.linkedFileLimit()}
	summary, err = read.compute(ctx, &discovery, rows, id, nil)
	if err != nil {
		return summary, facts, err
	}
	facts.Unread, facts.Omitted = max(facts.Unread, read.unread), read.omitted
	if rows.limited {
		return summary, facts, apierr.New(apierr.CodePathPatternsReadLimit, "the live listing exceeded the summary entry limit", map[string]any{
			"entries_read": source.limits.summaryRowLimit() + 1, "limit_entries": source.limits.summaryRowLimit(),
			"file_count": summary.Total.Count, "allocated_bytes": summary.Total.Size,
		})
	}

	return summary, facts, ctx.Err()
}

// temporaryInventoryBase is os.TempDir with its links resolved, where a
// temporary listing is written; refused when it is inside recordHome, and
// not checked when recordHome is "".
func temporaryInventoryBase(recordHome string) (string, error) {
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", temporaryInventoryError(err)
	}

	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", temporaryInventoryError(err)
	}

	if recordHome != "" {
		home, err := filepath.EvalSymlinks(recordHome)
		if err != nil {
			return "", temporaryInventoryError(err)
		}
		if relative, err := filepath.Rel(home, base); err == nil && filepath.IsLocal(relative) {
			return "", apierr.New(apierr.CodeUnavailable, "the temporary inventory needs a directory outside the record", nil)
		}
	}

	return base, nil
}

func temporaryInventoryError(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return apierr.Wrap(apierr.CodeUnavailable, "the disk for the temporary inventory is full", nil, err)
	}

	return apierr.Wrap(apierr.CodeUnavailable, "cannot write the temporary inventory (check free disk space and permissions)", nil, err)
}

func temporaryInventoryUnread(report string) (int64, error) {
	file, err := os.Open(report)
	if err != nil {
		return 0, err
	}
	defer file.Close()

	var facts struct {
		Outcome struct {
			Unreadable int64 `json:"unreadable"`
		} `json:"outcome"`
	}
	if err := json.NewDecoder(file).Decode(&facts); err != nil {
		return 0, err
	}

	return facts.Outcome.Unreadable, nil
}

// temporaryInventory holds Swath's ordered JSONL inventory while one summary
// is in progress. A stopped writer leaves whole rows for the normal
// filesystem pattern passes, including names that require byte preservation.
type temporaryInventory struct {
	file      *os.File
	partial   []byte
	remaining int64
	limited   bool
	writeErr  error
}

var errSummaryEntryLimit = errors.New("live summary entry limit")

// Write accepts rows until the entry limit, retaining only complete lines.
func (inventory *temporaryInventory) Write(rows []byte) (int, error) {
	if inventory.writeErr != nil {
		return 0, inventory.writeErr
	}
	if inventory.limited {
		return 0, errSummaryEntryLimit
	}

	// The listing writer can split a row between writes. Keep that tail
	// in memory so a canceled run leaves only complete JSON records.
	previous := len(inventory.partial)
	pending := append(inventory.partial, rows...)
	end := bytes.LastIndexByte(pending, '\n') + 1
	count := int64(bytes.Count(pending[:end], []byte("\n")))
	if count > inventory.remaining {
		end = 0
		for range inventory.remaining {
			end += bytes.IndexByte(pending[end:], '\n') + 1
		}
		inventory.limited = true
	}
	written, err := inventory.file.Write(pending[:end])
	if err != nil {
		inventory.writeErr = err
		return max(0, written-previous), err
	}
	if inventory.limited {
		return max(0, written-previous), errSummaryEntryLimit
	}

	inventory.remaining -= count
	inventory.partial = append(pending[:0], pending[end:]...)
	return len(rows), nil
}

// temporaryKinds maps the kinds a local listing writes to an Entry's: a
// named pipe, a socket and a device are other entries, as a listing of
// the Filesystem in use reads them.
var temporaryKinds = map[string]listing.Kind{
	"dir": listing.KindDir, "file": listing.KindFile, "symlink": listing.KindSymlink,
	"hardlink": listing.KindHardlink,
	"other":    listing.KindOther, "unknown": listing.KindUnknown,
	"fifo": listing.KindOther, "socket": listing.KindOther, "char_device": listing.KindOther, "block_device": listing.KindOther,
}

// Walk replays the private inventory from the beginning for each pattern pass.
func (inventory *temporaryInventory) Walk(ctx context.Context, _ listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	if _, err := inventory.file.Seek(0, io.SeekStart); err != nil {
		return listing.WalkSummary{}, err
	}
	var summary listing.WalkSummary
	decode := json.NewDecoder(inventory.file)
	batch := make([]listing.Entry, 0, 1024)
	deliver := func() error {
		if len(batch) == 0 {
			return nil
		}
		summary.Entries += int64(len(batch))
		return emit(listing.WalkBatch{Entries: batch})
	}

	for {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		var row struct {
			Key       string  `json:"key"`
			Raw       []byte  `json:"key_base64"`
			Kind      string  `json:"kind"`
			Size      *int64  `json:"size"`
			Allocated *int64  `json:"allocated_bytes"`
			Device    *uint64 `json:"dev"`
			Inode     *uint64 `json:"inode"`
			Links     *uint32 `json:"nlink"`
		}
		if err := decode.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				return summary, deliver()
			}
			return summary, err
		}
		if row.Raw == nil {
			row.Raw = []byte(row.Key)
		}
		kind, known := temporaryKinds[row.Kind]
		if !known {
			return summary, listing.ErrUnsupported
		}
		batch = append(batch, listing.Entry{
			Key: row.Raw, Kind: kind, Size: row.Size, AllocatedBytes: row.Allocated,
			Device: row.Device, Inode: row.Inode, Links: row.Links,
		})
		if len(batch) == cap(batch) {
			if err := deliver(); err != nil {
				return summary, err
			}
			batch = batch[:0]
		}
	}
}
