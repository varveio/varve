// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// readsBucketOnClient reports whether named is a Bucket this command must read
// itself, through a server that refuses to.
func (s *session) readsBucketOnClient(named apiv1.Storage) bool {
	return s.endpoint != "" && named.Kind == apiv1.StorageKindBucket && named.Reader != nil && *named.Reader == apiv1.BucketReaderClient
}

// clientBucket is a Bucket this command reads with the credentials of its own
// environment.
type clientBucket struct {
	storage apiv1.Storage
	id      extid.StorageID
	binding storage.BucketRefreshBinding
	record  storage.BucketRecord
	open    OpenBucket
}

// clientBucketFor returns the Bucket named as this command reads it, nil when
// the server reads it. The S3 profile is its own, else its cloud account's. It
// uses no credentials when the Bucket or the argument is anonymous. A Bucket
// no lister here reads is STORAGE_NOT_LISTABLE.
func (s *session) clientBucketFor(ctx context.Context, named apiv1.Storage, anonymous bool) (*clientBucket, error) {
	if !s.readsBucketOnClient(named) {
		return nil, nil
	}
	if s.app.openBucket == nil {
		return nil, newFailure(apierr.CodeUnavailable, nil, "this "+programName+" cannot read "+s.storageLabel(ctx, string(named.ID))+", which the client reads")
	}
	id, err := extid.ParseStorageID(string(named.ID))
	if err != nil {
		return nil, err
	}

	settings := readStorageSettings(named)
	var record storage.BucketRecord
	switch {
	case settings.s3 != nil:
		pathStyle := settings.s3.PathStyle
		record = storage.BucketRecord{
			Provider: storage.BucketProviderS3, Name: settings.s3.Bucket, Region: &settings.s3.Region,
			EndpointURL: settings.s3.EndpointURL, UsePathStyle: &pathStyle, AWSProfile: settings.s3.Profile,
		}
		if record.AWSProfile == nil && named.CloudAccountID != nil {
			account, err := getCloudAccount(ctx, s, *named.CloudAccountID)
			if err != nil {
				return nil, err
			}
			if account.Aws != nil {
				record.CloudAccountAWSProfile = account.Aws.Profile
			}
		}
	case settings.gcs != nil:
		record = storage.BucketRecord{Provider: storage.BucketProviderGCS, Name: settings.gcs.Bucket}
	case settings.azure != nil:
		record = storage.BucketRecord{Provider: storage.BucketProviderAzure, Namespace: settings.azure.StorageAccount, Name: settings.azure.Container}
	default:
		protocol := ""
		if named.Protocol != nil {
			protocol = string(*named.Protocol)
		}
		return nil, newFailure(apierr.CodeStorageNotListable, map[string]any{"storage_id": string(named.ID), "protocol": protocol},
			programName+" does not read "+s.storageLabel(ctx, string(named.ID))+": it does not know every setting of its protocol")
	}
	record.Slug = s.storageLabel(ctx, string(named.ID))
	record.Anonymous = named.Anonymous
	record.Reader = storage.ReaderClient
	if err := storage.CheckClientRead(id, storage.FilesystemRecord{}, record); err != nil {
		return nil, err
	}
	if err := swathlist.IgnoreEndpointEnvironment(); err != nil {
		return nil, err
	}

	binding := storage.BucketRefreshBinding{
		Provider: record.Provider, Name: record.Name, Region: record.Region, EndpointURL: record.EndpointURL,
		UsePathStyle: record.UsePathStyle, AWSProfile: record.ReadProfile(), StorageAccount: record.Namespace,
		Anonymous: anonymous || named.Anonymous,
	}
	return &clientBucket{storage: named, id: id, binding: binding, record: record, open: s.app.openBucket}, nil
}

func (bucket *clientBucket) named() apiv1.Storage {
	return bucket.storage
}

// read fails as the server's live refresh does. A provider that refuses or
// cannot be reached is STORAGE_UNREACHABLE; a read the lister cannot vouch for
// is STORAGE_NOT_LISTABLE.
func (bucket *clientBucket) read(ctx context.Context, path string, paths []string, limits clientLimits, patch *patchCapture, _ string) ([]apiv1.PathReadResult, error) {
	observer, err := bucket.open(ctx, bucket.id, bucket.binding, readerVersion)
	if err != nil {
		return nil, bucket.failure(ctx, err)
	}
	if closer, ok := observer.(io.Closer); ok {
		defer closer.Close()
	}

	results, err := observeOnClient(ctx, observer, path, paths, limits, patch)
	if err != nil {
		return nil, bucket.failure(ctx, err)
	}
	return results, nil
}

// failure is err, a failure to read the Bucket, as the server words it.
func (bucket *clientBucket) failure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, storage.ErrNotListable) {
		return storage.ReadNotListable(bucket.id, bucket.record)
	}
	return storage.BucketUnreachable(bucket.id, err)
}

// recheck has nothing to check: a Bucket is the one its settings name.
func (bucket *clientBucket) recheck(context.Context, string) error {
	return nil
}

// list uses the settings and credentials of a read.
func (bucket *clientBucket) list(ctx context.Context, s *session, temporary string) (string, error) {
	var listing swathlist.Listing
	if bucket.binding.Provider == storage.BucketProviderAzure {
		listing = swathlist.AzureListing(bucket.binding.StorageAccount, bucket.binding.Name, bucket.binding.Anonymous)
	} else {
		profile := ""
		if bucket.binding.AWSProfile != nil {
			profile = *bucket.binding.AWSProfile
		}
		var err error
		listing, err = swathlist.BucketListing(bucket.binding, s.app.host.env("STORAGE_EMULATOR_HOST"), bucket.binding.Anonymous, profile)
		if err != nil {
			return "", err
		}
	}
	listed, err := swathlist.ListBucket(ctx, listing, temporary, io.Discard)
	switch reason := swathlist.ListFailureReason(err); {
	case err == nil:
		return listed, nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case reason != "":
		return "", storage.BucketUnreachable(bucket.id, &storage.BucketUnreachableError{Reason: reason, Err: err})
	default:
		return "", newFailure(apierr.CodeUnavailable, map[string]any{"storage_id": string(bucket.storage.ID)},
			bucket.record.Slug+" could not be listed on the client")
	}
}

// clientReaderFor returns the reader of named when this command reads it, nil
// when the server does. anonymous reads a Bucket without credentials. refusal
// says why the disk of a Filesystem of the machine VARVE_MACHINE names cannot
// be read here. No server reads that disk, so the caller skips the read or
// fails with refusal.
func (s *session) clientReaderFor(ctx context.Context, named apiv1.Storage, anonymous bool) (reader clientReader, refusal *diskRefusal, err error) {
	if named.Kind == apiv1.StorageKindBucket {
		bucket, err := s.clientBucketFor(ctx, named, anonymous)
		if bucket == nil || err != nil {
			return nil, nil, err
		}
		return bucket, nil, nil
	}
	if anonymous {
		return nil, nil, nil
	}
	disk, refusal, err := s.clientDiskFor(ctx, named)
	if disk == nil || err != nil {
		return nil, refusal, err
	}
	return disk, nil, nil
}
