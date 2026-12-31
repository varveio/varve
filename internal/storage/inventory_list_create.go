// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/varveio/swath/report"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// InventoryCreateRequest is createInventory's body as the lister takes it:
// either a live listing (with optional Anonymous) or a server-side provider
// report conversion (Report). AnonymousGiven and Report are mutually exclusive.
type InventoryCreateRequest struct {
	AnonymousGiven bool
	Anonymous      bool
	Report         *ReportCreateRequest
}

// preparedReport holds the validated metadata of a server-side report
// conversion request for pending-row insertion and concurrency matching.
// requestKey is non-empty if and only if the request is pinned.
type preparedReport struct {
	format     string
	requestKey string
}

// Create starts a listing (or server-side report conversion) of the whole
// storage id and answers the inventory and true; or joins a compatible active
// inventory and answers it with false; or refuses an incompatible active
// inventory with INVENTORY_IN_PROGRESS. The run goes on after Create returns,
// until it ends or Close stops it.
func (lister *InventoryLister) Create(ctx context.Context, id extid.StorageID, request InventoryCreateRequest) (InventoryRecord, bool, error) {
	if request.AnonymousGiven && request.Report != nil {
		return InventoryRecord{}, false, apierr.New(apierr.CodeInvalidRequest, `"report" is not taken beside "anonymous"`, map[string]any{"field": "report"})
	}

	var (
		place      listingPlace
		reportMeta *preparedReport
		err        error
	)
	if request.Report != nil {
		place, reportMeta, err = lister.readReportPlace(ctx, id, *request.Report)
	} else {
		if id.Type == extid.Filesystem && request.AnonymousGiven {
			return InventoryRecord{}, false, apierr.New(apierr.CodeInvalidRequest, `"anonymous" is not taken for a Filesystem`, map[string]any{"field": "anonymous"})
		}
		place, err = lister.readPlace(ctx, id, request.Anonymous)
	}
	if err != nil {
		return InventoryRecord{}, false, err
	}

	// A losing insert answers the listing another request recorded first,
	// which is checked again as any active one before it is joined or refused.
	// What is checked and what is listed are the one place read above, so a
	// move recorded meanwhile never has one place checked and another listed.
	for range 2 {
		active, found, err := lister.activeInventory(ctx, id)
		if err != nil {
			return InventoryRecord{}, false, err
		}
		if found {
			return joinOrConflict(active, reportMeta)
		}
		if err := lister.checkReachable(ctx, place); err != nil {
			return InventoryRecord{}, false, err
		}
		if err := lister.checkSource(ctx, place); err != nil {
			return InventoryRecord{}, false, err
		}

		record, created, err := lister.start(ctx, id, place.target, reportMeta)
		if err != nil || created {
			return record, created, err
		}
	}
	active, found, err := lister.activeInventory(ctx, id)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	if !found {
		return InventoryRecord{}, false, errListingsKeepEnding
	}
	return joinOrConflict(active, reportMeta)
}

// joinOrConflict decides whether an incoming createInventory request joins
// active (200) or conflicts with it (409 INVENTORY_IN_PROGRESS):
//   - live + live -> join
//   - live + report or report + live -> conflict
//   - report + report -> join only if both are pinned with the exact same key
//   - anything + a commit -> conflict
func joinOrConflict(active InventoryRecord, incoming *preparedReport) (InventoryRecord, bool, error) {
	if incoming == nil {
		if active.IsReport() || active.Ownership != InventoryManaged {
			return InventoryRecord{}, false, InventoryInProgress(active)
		}
		return active, false, nil
	}
	if !active.IsReport() {
		return InventoryRecord{}, false, InventoryInProgress(active)
	}
	if incoming.requestKey != "" && active.ReportRequestKey != "" && active.ReportRequestKey == incoming.requestKey {
		return active, false, nil
	}
	return InventoryRecord{}, false, InventoryInProgress(active)
}

// readReportPlace validates a server-side report conversion request against
// the format catalog, target storage compatibility, server reader policy,
// fail-closed report.Validate, --allow-import-from, CheckListingRead, and
// required helper availability.
func (lister *InventoryLister) readReportPlace(ctx context.Context, id extid.StorageID, req ReportCreateRequest) (listingPlace, *preparedReport, error) {
	format, ok := LookupReportFormat(req.Format)
	if !ok {
		return listingPlace{}, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("unknown report format %q", req.Format), map[string]any{"field": "report.format"})
	}
	if !format.ServerSupported {
		return listingPlace{}, nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s is local-only and cannot be converted on the server", format.Name), map[string]any{"field": "report.format"})
	}

	targetInfo, err := lister.readReportTarget(ctx, id)
	if err != nil {
		return listingPlace{}, nil, err
	}
	if err := CheckReportTarget(format, targetInfo, "report.format"); err != nil {
		return listingPlace{}, nil, err
	}

	effectiveOptions, err := ResolveImpliedReportOptions(format, targetInfo, req.Options, func(name string) string {
		return "report.options." + name
	})
	if err != nil {
		return listingPlace{}, nil, err
	}
	validated, err := ValidateReportRequest(format.Name, req.Location, effectiveOptions, report.ValidationPolicy{}, "report.")
	if err != nil {
		return listingPlace{}, nil, err
	}

	if err := lister.support.Placement().checkReportLocation(format.Name, validated.Source); err != nil {
		return listingPlace{}, nil, err
	}
	if strings.HasPrefix(validated.Source, "s3://") || strings.HasPrefix(validated.Source, "gs://") {
		if canonical, err := ListingLocation(validated.Source); err == nil {
			if err := lister.support.CheckListingRead(ctx, canonical); err != nil {
				if inside, ok := errors.AsType[*ClientBucketError](err); ok {
					return listingPlace{}, nil, apierr.New(apierr.CodeInvalidRequest, `"report.location" is in a Bucket that only the client reads (reader client)`, map[string]any{
						"field":      "report.location",
						"reason":     ReasonClientReader,
						"storage_id": inside.bucketID(),
					})
				}
				return listingPlace{}, nil, err
			}
		}
	}

	if format.Tool.Requirement == report.ToolRequired && !format.ServerAvailable(lister.toolAvailable) {
		return listingPlace{}, nil, apierr.New(
			apierr.CodeUnavailable,
			fmt.Sprintf("converting %s reports on this server requires %s, which is not installed", format.Name, format.Tool.Name),
			map[string]any{"reason": "tool_unavailable", "tool": format.Tool.Name},
		)
	}

	var requestKey string
	if validated.IsPinned() {
		requestKey = ReportRequestKey(format.Name, validated.Source, validated.Options)
	}
	target := ListingTarget{
		Report: &ReportConversionTarget{
			Format:  format.Name,
			Source:  validated.Source,
			Options: validated.Options,
		},
	}
	return listingPlace{target: target}, &preparedReport{
		format:     format.Name,
		requestKey: requestKey,
	}, nil
}

// readReportTarget loads the storage id and enforces server-side reader
// permission before converting a report for it.
func (lister *InventoryLister) readReportTarget(ctx context.Context, id extid.StorageID) (ReportTarget, error) {
	if id.Type == extid.Filesystem {
		record, err := lister.store.GetFilesystemByID(ctx, id.Payload)
		if err != nil {
			return ReportTarget{}, err
		}
		if record.Remote != nil {
			if err := lister.support.Placement().CheckServerReadRemote(id, *record.Remote); err != nil {
				return ReportTarget{}, err
			}
		}
		return ReportTargetForFilesystem(record), nil
	}
	record, err := lister.store.GetBucketByID(ctx, id.Payload)
	if errors.Is(err, ErrBucketNotFound) {
		return ReportTarget{}, ErrStorageNotFound
	}
	if err != nil {
		return ReportTarget{}, err
	}
	if err := lister.support.Placement().CheckServerRead(record); err != nil {
		return ReportTarget{}, err
	}
	return ReportTargetForBucket(record), nil
}

// checkSource is the root check of each attempt of a listing of place,
// made before a create or a resume records it: a create that joins the
// active listing starts none, and is not checked. A Bucket has no root to
// check.
func (lister *InventoryLister) checkSource(ctx context.Context, place listingPlace) error {
	if lister.source == nil || place.filesystem == nil {
		return nil
	}
	return lister.source.CheckFilesystemSource(ctx, place.filesystem.CurrentLocator)
}

// activeInventory is the storage's active inventory that a process
// carries (check 5), read by ReadSettled, so the decision is never taken
// on a row that a process recorded and then died with.
func (lister *InventoryLister) activeInventory(ctx context.Context, id extid.StorageID) (InventoryRecord, bool, error) {
	records, err := lister.ReadSettled(ctx, func() ([]InventoryRecord, error) {
		record, found, err := lister.store.ActiveInventory(ctx, id)
		if err != nil || !found {
			return nil, err
		}
		return []InventoryRecord{record}, nil
	})
	if err != nil || len(records) == 0 {
		return InventoryRecord{}, false, err
	}
	return records[0], true, nil
}

// start records the pending inventory and starts its listing. What shows
// that this process carries it is taken before the row is written, so no
// reader ever settles a listing that is only starting.
func (lister *InventoryLister) start(ctx context.Context, id extid.StorageID, target ListingTarget, reportMeta *preparedReport) (InventoryRecord, bool, error) {
	requestedAt := Instant(lister.now())
	inventoryID, err := extid.NewPayload(requestedAt, lister.random)
	if err != nil {
		return InventoryRecord{}, false, err
	}
	attemptCtx, err := lister.carry(carriedWork{inventory: inventoryID})
	if err != nil {
		return InventoryRecord{}, false, err
	}
	process, err := lister.runner.Hold(id, inventoryID)
	if err != nil {
		lister.drop(carriedWork{inventory: inventoryID})
		return InventoryRecord{}, false, err
	}

	pending := PendingInventory{ID: inventoryID, StorageID: id, RequestedAt: requestedAt, Anonymous: target.Anonymous}
	if reportMeta != nil {
		pending.ReportFormat = reportMeta.format
		pending.ReportRequestKey = reportMeta.requestKey
	}
	record, created, err := lister.store.InsertPendingInventory(ctx, pending)
	if err != nil || !created {
		lister.drop(carriedWork{inventory: inventoryID})
		return record, false, errors.Join(err, process.Abandon())
	}

	go lister.run(attemptCtx, process, record, target)
	return record, true, nil
}
