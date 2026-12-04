// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// GetMachineUsage reads the selected machine's combined inventory tree,
// with the parts and filters it asks for.
func (ops *operations) GetMachineUsage(ctx context.Context, request apiv1.GetMachineUsageRequestObject) (apiv1.GetMachineUsageResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}

	params := request.Params
	asked, err := usageAskedOf(apiv1.GetUsageParams{
		Depth: params.Depth, Sort: params.Sort, View: params.View, Include: params.Include,
		Tag: params.Tag, SizeBand: params.SizeBand, Extension: params.Extension,
		ModifiedAtGte: params.ModifiedAtGte, ModifiedAtLt: params.ModifiedAtLt,
		Resolution: (*apiv1.GetUsageParamsResolution)(params.Resolution),
	})
	if err != nil {
		return nil, err
	}
	path := "/"
	if params.Path != nil {
		path = *params.Path
	}

	machine, err := ops.resolveUsageMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}
	id := extid.NewMachineID(machine.ID)
	summary, err := ops.backend.Service.SummarizeMachine(ctx, id, path, asked.query)
	if err != nil {
		return nil, machineError(err, request.Machine)
	}

	return machineUsageFromDomain(id, summary, asked)
}

// resolveUsageMachine reads the record's own machine for "-", and
// otherwise accepts the ID or slug of any recorded machine.
func (ops *operations) resolveUsageMachine(ctx context.Context, param string) (storage.MachineRecord, error) {
	if param != recordMachineParam {
		return ops.resolveMachine(ctx, param)
	}

	machine, err := ops.backend.Store.GetRecordMachine(ctx)
	if err != nil {
		return storage.MachineRecord{}, machineError(err, param)
	}
	if machine == nil {
		return storage.MachineRecord{}, machineError(storage.ErrMachineNotFound, param)
	}
	return *machine, nil
}

// machineUsageResponse is a machine's usage report with the estimates it
// was asked for, as usageResponse has them.
type machineUsageResponse struct {
	apiv1.MachineUsage
	MedianBytes                **int64 `json:"median_bytes,omitempty"`
	LargestOnePercentSizeBytes **int64 `json:"largest_one_percent_size_bytes,omitempty"`
}

func (response machineUsageResponse) VisitGetMachineUsageResponse(w http.ResponseWriter) error {
	return writeUsageResponse(w, response)
}

func machineUsageFromDomain(id extid.MachineID, summary storage.MachineUsageSummary, asked usageAsked) (machineUsageResponse, error) {
	figures, err := usageFromDomain(summary.Reference, summary.Summary)
	if err != nil {
		return machineUsageResponse{}, err
	}
	if figures.InventoryID == nil {
		return machineUsageResponse{}, unanswerable("inventory_id")
	}
	sortUsage(&figures, asked.sort)
	body := apiv1.MachineUsage{
		MachineID:         id.String(),
		Path:              figures.Path,
		ObservedAt:        figures.ObservedAt,
		Kind:              figures.Kind,
		Entry:             figures.Entry,
		Coverage:          figures.Coverage,
		UnreadEntries:     figures.UnreadEntries,
		UnreadEntriesOnly: figures.UnreadEntriesOnly,
		NestedMountCount:  figures.NestedMountCount,
		Subtree:           figures.Subtree,
		Direct:            figures.Direct,
		Children:          figures.Children,
		Classes:           figures.Classes,
		Registered:        figures.Registered,
		Unregistered:      figures.Unregistered,
		Largest:           figures.Largest,
		Inputs:            make([]apiv1.MachineUsageInput, 0, len(summary.Inputs)),
	}
	body.ObservedFrom = apiv1.FilesystemInventory{
		StorageID:   figures.StorageID,
		InventoryID: *figures.InventoryID,
	}
	for _, input := range summary.Inputs {
		body.Inputs = append(body.Inputs, apiv1.MachineUsageInput{
			StorageID:   input.StorageID.String(),
			InventoryID: extid.NewInventoryID(input.InventoryID).String(),
			Path:        input.Path,
			ObservedAt:  timestamp(input.ObservedAt),
		})
	}
	if len(summary.Uncounted) > 0 {
		omissions := make([]apiv1.UncountedFilesystem, 0, len(summary.Uncounted))
		for _, omission := range summary.Uncounted {
			path, _ := storagepath.LocatorMachinePath(omission.Mount.Filesystem.CurrentLocator)
			omissions = append(omissions, apiv1.UncountedFilesystem{
				StorageID: omission.Mount.ID().String(),
				Path:      path,
				Reason:    apiv1.UncountedFilesystemReason(omission.Reason),
			})
		}
		slices.SortStableFunc(omissions, func(left, right apiv1.UncountedFilesystem) int {
			return strings.Compare(left.Path, right.Path)
		})
		body.UncountedFilesystems = omissions
	} else {
		body.UncountedFilesystems = []apiv1.UncountedFilesystem{}
	}

	parts, estimates := asked.parts.fromDomain(summary.Summary, true, summary.AbsolutePath)
	body.PanelPath, body.Unfiltered, body.Timeline, body.Ages = parts.PanelPath, parts.Unfiltered, parts.Timeline, parts.Ages
	body.SizeBands, body.Types, body.LargestFiles = parts.SizeBands, parts.Types, parts.LargestFiles
	body.Described, body.Inspection, body.Tags, body.Hints = parts.Described, parts.Inspection, parts.Tags, parts.Hints
	body.Kinds, body.Space = parts.Kinds, parts.Space

	return machineUsageResponse{MachineUsage: body, MedianBytes: estimates.median, LargestOnePercentSizeBytes: estimates.largest}, nil
}
