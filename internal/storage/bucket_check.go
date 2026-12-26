// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"maps"

	"github.com/varveio/varve/internal/apierr"
)

// FirstRegion is where an S3 Bucket whose region is not known is asked for:
// AWS answers there with the region of a Bucket that is in another.
const FirstRegion = "us-east-1"

// ReasonNotListable is the reason of a BucketCheck of a Bucket Varve does not
// list, such as an S3 directory bucket or an Azure container whose storage
// account does not say which namespace it has.
const ReasonNotListable = "not_listable"

// BucketCheck is whether a Bucket could be read.
type BucketCheck struct {
	// Reason is why it could not, "" when it was read: a reason of
	// BucketUnreachableError, or ReasonNotListable.
	Reason string
	// Suggested are the options that would make it readable, or complete
	// the ones it was read with; nil for none.
	Suggested map[string]string
}

// ToCheck is the record of bucket as a check reads it. An S3 Bucket given no
// region is asked for in FirstRegion, and assumed holds that region.
func (bucket NewBucket) ToCheck() (record BucketRecord, assumed map[string]string, err error) {
	protocol, _ := ProtocolOf(bucket.Provider)
	if region, has := protocol.Option(OptionRegion); has && region.Required && bucket.Options[OptionRegion] == "" {
		assumed = map[string]string{OptionRegion: FirstRegion}
		options := maps.Clone(assumed)
		maps.Copy(options, bucket.Options)
		bucket.Options = options
	}
	record, err = bucket.Record()
	return record, assumed, err
}

// BucketToCheck is ToCheck with the profile of the Bucket's cloud account. It
// is refused when only the server's clients read the Bucket: by the reader the
// record has for it, else by the one it would be added with.
func (s *Service) BucketToCheck(ctx context.Context, bucket NewBucket) (record BucketRecord, assumed map[string]string, err error) {
	if record, assumed, err = bucket.ToCheck(); err != nil {
		return BucketRecord{}, nil, err
	}
	if err := s.checkNewBucketCloudAccount(ctx, &record); err != nil {
		return BucketRecord{}, nil, err
	}

	placement := s.Placement()
	if !placement.ClientsRead {
		return record, assumed, nil
	}
	if record.Reader, err = s.recordedReader(ctx, record); err != nil {
		return BucketRecord{}, nil, err
	}
	if record.Reader == "" {
		record.Reader = placement.readerOf(nil)
	}
	if placement.OnlyClientsRead(record) {
		return BucketRecord{}, nil, apierr.New(apierr.CodeInvalidRequest, "the server does not read this Bucket; the client checks it itself (reader client)", map[string]any{
			"field":  "uri",
			"reason": ReasonClientReader,
		})
	}
	return record, assumed, nil
}
