// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
)

// connectLocal opens the record of the home VARVE_HOME names, or the default
// home, creating it when it has none, and returns a client that serves the
// v1 handler over it in this process, with the function that closes the
// record. It calls note when the open upgraded the record.
func connectLocal(ctx context.Context, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
	return connectHome(ctx, service.OpenBackend, note)
}

func connectLocalWith(options service.Options) cli.Connect {
	return func(ctx context.Context, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return connectHome(ctx, func(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
			return service.OpenBackendWith(ctx, home, version, options)
		}, note)
	}
}

// readLocal is connectLocal for a command that only reads: a home with no
// record is left as it is, and read as an empty record.
func readLocal(ctx context.Context, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
	return connectHome(ctx, service.OpenReadBackend, note)
}

func readLocalWith(options service.Options) cli.Connect {
	return func(ctx context.Context, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return connectHome(ctx, func(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error) {
			return service.OpenReadBackendWith(ctx, home, version, options)
		}, note)
	}
}

// openRecord is how a connection opens the record of a home.
type openRecord func(ctx context.Context, home service.Home, version string) (server.Backend, func() error, error)

func connectHome(ctx context.Context, open openRecord, note func(string)) (*apiv1.ClientWithResponses, func() error, error) {
	home, err := service.ResolveHome()
	if err != nil {
		return nil, nil, err
	}
	backend, closeRecord, err := open(ctx, home, version)
	if err != nil {
		return nil, nil, err
	}
	if record, ok := backend.Store.(upgradedRecord); ok {
		if from, to, upgraded := record.Upgraded(); upgraded {
			note(upgradedSentence(from, to))
		}
	}
	backend.Build = settledStamp()

	client, err := apiclient.Local(service.NewAPIHandler(backend))
	if err != nil {
		return nil, nil, errors.Join(err, closeRecord())
	}
	return client, closeRecord, nil
}

// upgradedRecord is a record whose open may have upgraded it in place, as
// the local record's does (sqlite.Store.Upgraded).
type upgradedRecord interface {
	Upgraded() (from, to int64, ok bool)
}

// upgradedSentence says that an open upgraded the record from schema
// version from to version to, which earlier releases cannot open.
func upgradedSentence(from, to int64) string {
	return fmt.Sprintf("record upgraded from schema %d to %d; earlier releases of Varve can no longer open it", from, to)
}
