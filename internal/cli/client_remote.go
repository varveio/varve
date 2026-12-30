// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// treeProtocolOf returns named's remote or imported Filesystem protocol when
// named is a remote Filesystem whose protocol this binary knows.
func treeProtocolOf(named apiv1.Storage) (storage.TreeProtocol, bool) {
	if !named.IsRemoteFilesystem() {
		return storage.TreeProtocol{}, false
	}
	return storage.TreeProtocolNamed(*named.Protocol)
}

// readsRemoteFilesystemOnClient reports whether named is a listable remote
// Filesystem (such as hdfs://) configured with reader=client that this command
// must list on the client when talking to a remote server.
func (s *session) readsRemoteFilesystemOnClient(named apiv1.Storage) bool {
	if s.endpoint == "" || named.Reader == nil || *named.Reader != apiv1.StorageReaderClient {
		return false
	}
	proto, known := treeProtocolOf(named)
	return known && proto.Capabilities.List
}

// clientRemoteFilesystem is a listable remote Filesystem (such as HDFS) that
// this CLI lists on the client using persisted protocol options plus
// reader-local environment configuration and uploads to the server via
// drop-off.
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
	var options map[string]string
	if len(named.Options) > 0 {
		options = make(map[string]string, len(named.Options))
		for name, value := range named.Options {
			options[name] = fmt.Sprint(value)
		}
	}
	binding := storage.RemoteFilesystemBinding{
		Protocol: *named.Protocol,
		URI:      named.URI,
		Options:  options,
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

func (remote *clientRemoteFilesystem) read(context.Context, string, []string, clientLimits, *patchCapture, string) ([]apiv1.PathReadResult, *storage.EmptyStorage, error) {
	return nil, nil, storage.RemoteFilesystemNotLiveListable(remote.id, remote.binding)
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
	case remote.binding.Protocol == "hdfs" && swathlist.ListFailureReason(err) == "network":
		return "", newFailure(apierr.CodeUnavailable, map[string]any{"storage_id": string(remote.storage.ID)},
			remote.label+" could not be listed on the client: it could not reach a NameNode that "+swathlist.HDFSNameNodesVariable+" names")
	default:
		return "", newFailure(apierr.CodeUnavailable, map[string]any{"storage_id": string(remote.storage.ID)},
			remote.label+" could not be listed on the client")
	}
}
