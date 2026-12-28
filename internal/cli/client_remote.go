// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// readsRemoteFilesystemOnClient reports whether named is a listable remote
// Filesystem (such as hdfs://) configured with reader=client that this command
// must list on the client when talking to a remote server.
func (s *session) readsRemoteFilesystemOnClient(named apiv1.Storage) bool {
	if s.endpoint == "" || named.Kind != apiv1.StorageKindFilesystem || named.Filesystem != nil || named.Protocol == nil || named.Reader == nil || *named.Reader != apiv1.BucketReaderClient {
		return false
	}
	proto, known := storage.RemoteFilesystemProtocolNamed(*named.Protocol)
	return known && proto.Capabilities.List
}

// clientRemoteFilesystem is a listable remote Filesystem (such as HDFS) that
// this CLI lists on the client using reader-local environment configuration
// and uploads to the server via drop-off.
type clientRemoteFilesystem struct {
	storage apiv1.Storage
	id      extid.StorageID
	binding storage.RemoteFilesystemBinding
	label   string
}

func (s *session) clientRemoteFilesystemFor(ctx context.Context, named apiv1.Storage) (*clientRemoteFilesystem, error) {
	if !s.readsRemoteFilesystemOnClient(named) {
		return nil, nil
	}
	id, err := extid.ParseStorageID(string(named.ID))
	if err != nil {
		return nil, err
	}
	binding := storage.RemoteFilesystemBinding{
		Protocol: *named.Protocol,
		URI:      named.URI,
		Reader:   storage.ReaderClient,
	}
	return &clientRemoteFilesystem{
		storage: named,
		id:      id,
		binding: binding,
		label:   s.storageLabel(ctx, string(named.ID)),
	}, nil
}

func (remote *clientRemoteFilesystem) named() apiv1.Storage {
	return remote.storage
}

func (remote *clientRemoteFilesystem) read(context.Context, string, []string, clientLimits, *patchCapture, string) ([]apiv1.PathReadResult, error) {
	return nil, storage.RemoteFilesystemNotLiveListable(remote.id, remote.binding)
}

func (remote *clientRemoteFilesystem) recheck(context.Context, string) error {
	return nil
}

func (remote *clientRemoteFilesystem) list(ctx context.Context, s *session, temporary string) (string, error) {
	listing, err := swathlist.RemoteFilesystemListing(remote.binding, func(name string) (string, bool) {
		value := s.app.host.env(name)
		return value, value != ""
	})
	if err != nil {
		return "", newFailure(apierr.CodeInvalidRequest, map[string]any{"storage_id": string(remote.storage.ID)}, err.Error())
	}
	listed, err := swathlist.ListBucket(ctx, listing, temporary, io.Discard)
	switch {
	case err == nil:
		return listed, nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	default:
		return "", newFailure(apierr.CodeUnavailable, map[string]any{"storage_id": string(remote.storage.ID)},
			remote.label+" could not be listed on the client")
	}
}
