// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// apiVersion is info.version of api/v1/openapi.yaml, the contract this
// server answers.
const apiVersion = "1.0.0"

// GetRecord answers where the record is kept and its own machine, or,
// while it has none, the slug the machine would be given. It also reports
// this build and its features. Asking creates nothing.
func (ops *operations) GetRecord(ctx context.Context, request apiv1.GetRecordRequestObject) (apiv1.GetRecordResponseObject, error) {
	if !ops.servesStorage() || (ops.backend.Home == "" && !ops.backend.NoHome) {
		return nil, errNotImplemented
	}
	if view := request.Params.View; view != nil && !view.Valid() {
		return nil, invalidParameter("view", "view is not a view a record answers")
	}
	status, err := readStatusRequest(request.Params)
	if err != nil {
		return nil, err
	}

	server := serverBuild(ops.backend.Build)
	if ops.backend.Name != "" {
		server.Name = &ops.backend.Name
	}
	server.Features = ops.featuresWithPathPatterns()
	server.DefaultBucketReader = apiv1.BucketReader(ops.backend.Service.Placement().DefaultBucketReader)
	server.DropOffs = ops.dropOffOffers()
	record := apiv1.Record{Server: server}
	if !ops.backend.NoHome {
		record.HomePath = &ops.backend.Home
	}
	var own *storage.MachineRecord
	if request.Params.View != nil {
		snapshot, err := ops.backend.Store.ReadStatus(ctx, status.snapshot)
		if errors.Is(err, storage.ErrMachineNotFound) && status.snapshot.Machine != nil {
			return nil, machineNotFound(status.snapshot.Machine.ID.String())
		}
		if err != nil {
			return nil, domainError(err, "")
		}
		record.Status, err = recordStatus(snapshot, status)
		if err != nil {
			return nil, err
		}
		own = snapshot.OwnMachine
	} else {
		own, err = ops.backend.Store.GetRecordMachine(ctx)
		if err != nil {
			return nil, machineError(err, "")
		}
	}

	if own != nil {
		machine := machineFromRecord(*own)
		record.OwnMachine = &machine
		return apiv1.GetRecord200JSONResponse(record), nil
	}

	// A read-only server reads no host name: it reports none.
	if !ops.backend.ReadOnly {
		record.DefaultMachineSlug, err = ops.backend.Service.DefaultMachineSlug(ctx)
		if err != nil {
			return nil, machineError(err, "")
		}
	}

	return apiv1.GetRecord200JSONResponse(record), nil
}

// serverBuild is the wire form of a settled stamp, the values varve
// version prints, with no features: a commit or a build time the stamp
// does not know is null.
func serverBuild(build BuildStamp) apiv1.Server {
	name, version, api := "varve", build.Version, apiVersion
	answer := apiv1.Server{Name: &name, Version: &version, APIVersion: &api}
	if build.Commit != "" && build.Commit != "unknown" {
		answer.Commit = &build.Commit
	}
	if at, err := time.Parse(time.RFC3339Nano, build.Date); err == nil {
		answer.BuiltAt = &apiv1.Timestamp{Time: at}
	}

	return answer
}

func recordFeatures() []string {
	features := []string{
		"live.s3",          // The S3 adapter supports live contents and observations.
		"live.gcs",         // The GCS adapter supports live contents and observations.
		"live.azure_blob",  // The Azure adapter supports live contents and observations.
		"inventory.create", // The inventory lister runs whole-storage listings for create, resume, and root refresh.
		"query.groups",     // queryPaths supports grouped totals.
	}
	if storagepath.SupportsLiveFilesystem() {
		features = append(features, "live.filesystem")
	}
	return features
}

// UpdateRecordMachine applies a machine's patch to the record's own
// machine, creating it first when the record has none; a refused patch
// creates none.
func (ops *operations) UpdateRecordMachine(ctx context.Context, request apiv1.UpdateRecordMachineRequestObject) (apiv1.UpdateRecordMachineResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	update, err := machineUpdate(request.Body)
	if err != nil {
		return nil, err
	}

	updated, err := ops.backend.Service.UpdateRecordMachine(ctx, update)
	if err != nil {
		return nil, machineError(err, "")
	}

	return apiv1.UpdateRecordMachine200JSONResponse(machineFromRecord(updated)), nil
}
