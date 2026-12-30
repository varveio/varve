// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// PublicBucketRead is an unsigned read resolved against the record. A missing
// Bucket has only a provider binding. Its URI identifies the result.
type PublicBucketRead struct {
	service          *Service
	bucket           storage.BucketRecord
	recorded         bool
	allowRegionRetry bool
	Path             string
}

// StorageID returns the recorded identity, or nil for a transient read.
func (r PublicBucketRead) StorageID() *extid.StorageID {
	if !r.recorded {
		return nil
	}
	return new(bucketStorageID(r.bucket.ID))
}

// Options returns the protocol of an unrecorded Bucket and the options it was
// read with, the region found by a retry included; none for a recorded one.
func (r PublicBucketRead) Options() (storage.BucketProtocol, map[string]string) {
	if r.recorded {
		return storage.BucketProtocol{}, nil
	}
	protocol, _ := storage.ProtocolOf(r.bucket.Provider)
	return protocol, r.bucket.Options
}

var publicBucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*[a-z0-9]$`)

// ResolvePublicBucket applies recorded URI ambiguity and live-read policy
// before constructing any transient binding. It contacts no provider.
func (s *Service) ResolvePublicBucket(ctx context.Context, uri string, options map[string]string) (PublicBucketRead, error) {
	bucket, path, aliased, err := storage.SplitPublicBucketURI(uri, options)
	if err != nil {
		return PublicBucketRead{}, err
	}
	root := bucket.URI()
	buckets, err := s.store.ListBuckets(ctx)
	if err != nil {
		return PublicBucketRead{}, err
	}
	explicitRegion := options[storage.OptionRegion] != ""
	expandedEndpoint := bucket.Options[storage.OptionEndpointURL]
	read := PublicBucketRead{
		service:          s,
		Path:             path,
		allowRegionRetry: expandedEndpoint == "" && !explicitRegion,
	}
	var names []string
	for _, recorded := range buckets {
		if storage.BucketURI(recorded) != root {
			continue
		}
		if aliased && recorded.Endpoint() != expandedEndpoint {
			continue
		}
		names = append(names, recorded.Slug)
		read.bucket = recorded
	}
	switch len(names) {
	case 0:
	case 1:
		read.recorded = true
		if err := s.checkLiveBucket(*read.StorageID(), read.bucket); err != nil {
			return PublicBucketRead{}, err
		}
		if len(options) > 0 && (!aliased || !recordedOptionsMatch(read.bucket, options)) {
			return PublicBucketRead{}, invalidBucketMember("option", "is not taken for a recorded Bucket, which is read by its own options")
		}
		return read, nil
	default:
		slices.Sort(names)
		return PublicBucketRead{}, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("%s names %d Buckets (%s); name one by its slug", root, len(names), strings.Join(names, ", ")), nil)
	}
	protocol, _ := storage.ProtocolOf(bucket.Provider)
	if !protocol.NamespaceInAddress() && (!publicBucketName.MatchString(bucket.Name) || strings.Contains(bucket.Name, "..")) {
		return PublicBucketRead{}, invalidBucketMember("uri", "must name a provider Bucket")
	}
	if !aliased {
		bucket.Options = maps.Clone(options)
		if region, needed := protocol.Option(storage.OptionRegion); needed && region.Required {
			if !explicitRegion {
				bucket.Options = map[string]string{storage.OptionRegion: storage.FirstRegion}
				maps.Copy(bucket.Options, options)
			}
			if !storage.ValidAWSRegion(bucket.Options[storage.OptionRegion]) {
				return PublicBucketRead{}, invalidBucketMember("options.region", "must name an AWS region")
			}
		}
	}
	read.bucket, err = storage.NewPublicBucketRecord(bucket)
	return read, err
}

func recordedOptionsMatch(recorded storage.BucketRecord, options map[string]string) bool {
	for name, value := range options {
		if recorded.Options[name] != value {
			return false
		}
	}
	return true
}

// retryPublicRead restarts an unsigned operation from scratch at most once.
// Neither the redirect URL nor an endpoint from the environment is used.
func retryPublicRead[T any](r *PublicBucketRead, read func(storage.BucketRecord) (T, error)) (T, error) {
	bucket := r.bucket
	result, err := read(bucket)
	if err == nil || r.recorded {
		return result, err
	}
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return result, err
	}
	details := failure.Details()
	if bucket.Provider == storage.BucketProviderS3 && details["reason"] == "region_redirect" && r.allowRegionRetry {
		region, _ := details["region"].(string)
		if storage.ValidAWSRegion(region) && region != bucket.Region() {
			bucket = bucket.WithOption(storage.OptionRegion, region)
			result, err = read(bucket)
			if err == nil {
				r.bucket = bucket
				return result, nil
			}
			if !errors.As(err, &failure) {
				return result, err
			}
			details = failure.Details()
		}
	}
	delete(details, "storage_id")
	uri := storage.BucketURI(bucket)
	details["uri"] = uri
	message := failure.Message()
	switch details["reason"] {
	case "region_redirect":
		message = "S3 region discovery failed for " + uri + ": the option \"region\" names it."
	case "not_found":
		message = uri + " was not found. Check the bucket name."
		if bucket.Provider == storage.BucketProviderAzure {
			message = uri + " was not found. Check the container name."
		}
	case "network":
		message = uri + " could not be reached over the network. Check the connection and retry."
	case "host_not_found":
		host, _ := details["host"].(string)
		message = "the host " + host + " for " + uri + " was not found."
		switch bucket.Provider {
		case storage.BucketProviderAzure:
			message += " Check the storage account name."
		case storage.BucketProviderS3:
			message += " Check the bucket name and AWS region."
		}
	case "access_denied":
		if !storagepath.IsKeyPrefix(r.Path) {
			message = "anonymous access to " + uri + "/" + r.Path + " was denied. Check that the object allows public reads."
		} else {
			message = "anonymous listing of " + uri + " was denied. Check that the bucket allows public listing."
		}
	}
	return result, apierr.Wrap(failure.Code(), message, details, err)
}

const publicGCSMetadataTimeout = 2 * time.Second

// publicPricingBucket supplies optional placement and the remaining listing budget.
// Metadata permission on GCS is independent of permission to list objects.
func (s *Service) publicPricingBucket(ctx context.Context, bucket storage.BucketRecord, budget time.Duration) (storage.BucketRecord, time.Duration) {
	if bucket.Provider != storage.BucketProviderGCS {
		return bucket, budget
	}
	if s.bucketSource == nil {
		return bucket, budget
	}
	// An optional metadata request must not hold up a usable public listing.
	timeout := publicGCSMetadataTimeout
	if budget > 0 {
		timeout = min(timeout, budget/10)
	}
	start := time.Now()
	lookup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	location, err := s.bucketSource.PublicGCSLocation(lookup, bucket)
	if budget > 0 {
		// Zero means unlimited to the listing reader.
		budget = max(time.Nanosecond, budget-time.Since(start))
	}
	if err != nil {
		return bucket, budget
	}
	location, err = storage.NormalizeGCSLocation(location)
	if err == nil {
		bucket.Pricing = bucket.Pricing.PriceAt(location)
	}
	return bucket, budget
}

// Usage totals the requested prefix without saving the read.
func (r *PublicBucketRead) Usage(ctx context.Context, q UsageQuery, budget time.Duration) (Summary, error) {
	if id := r.StorageID(); id != nil {
		return r.service.SummarizeLive(ctx, *id, r.Path, q, budget, true)
	}
	return retryPublicRead(r, func(b storage.BucketRecord) (Summary, error) {
		return r.service.summarize(ctx, bucketStorageID(b.ID), r.Path, q, usageSource{live: true, anonymous: true, budget: budget, transient: &b})
	})
}

// Patterns describes repeating names under the requested prefix.
func (r *PublicBucketRead) Patterns(ctx context.Context, budget time.Duration) (pathshape.Summary, LiveRead, error) {
	if id := r.StorageID(); id != nil {
		return r.service.LivePathPatterns(ctx, *id, r.Path, budget, true)
	}
	var facts LiveRead
	report, err := retryPublicRead(r, func(b storage.BucketRecord) (pathshape.Summary, error) {
		id := bucketStorageID(b.ID)
		if err := validateEntriesPath(id, r.Path); err != nil {
			return pathshape.Summary{}, err
		}
		source, err := r.service.bucketWalkSource()
		if err != nil {
			return pathshape.Summary{}, err
		}
		var report pathshape.Summary
		report, facts, err = source.LiveBucketPatterns(ctx, b, id, r.Path, budget)
		return report, err
	})
	return report, facts, err
}

// Entries lists one level and binds each continuation to this Bucket's URI.
func (r *PublicBucketRead) Entries(ctx context.Context, request EntriesRequest) (EntryPage, error) {
	request.Anonymous = true
	request.Source = new(storage.EntrySourceLive)
	if id := r.StorageID(); id != nil {
		return r.service.ListEntries(ctx, *id, r.Path, request)
	}
	request.cursorURI = storage.BucketURI(r.bucket)
	if endpoint := r.bucket.Endpoint(); endpoint != "" {
		request.cursorURI = endpoint + "/" + request.cursorURI
	}
	id := bucketStorageID(r.bucket.ID)
	if err := validateEntriesPath(id, r.Path); err != nil {
		return EntryPage{}, err
	}
	if r.bucket.Provider == storage.BucketProviderS3 || r.bucket.Provider == storage.BucketProviderGCS {
		request.publicCursorKey = r.service.publicCursorKey[:]
	}
	position, source, err := entryPosition(id, r.Path, request, nil)
	if err != nil {
		return EntryPage{}, err
	}

	if placement := position.placement; placement != nil && r.bucket.Provider == storage.BucketProviderS3 {
		if !r.allowRegionRetry && r.bucket.Region() != *placement.Region {
			return EntryPage{}, invalidEntryCursor()
		}
		r.bucket = r.bucket.WithOption(storage.OptionRegion, *placement.Region)
	}
	return retryPublicRead(r, func(b storage.BucketRecord) (EntryPage, error) {
		budget := request.MaxDuration
		if placement := position.placement; placement == nil {
			b, budget = r.service.publicPricingBucket(ctx, b, budget)
		} else if b.Provider == storage.BucketProviderGCS {
			b.Pricing = b.Pricing.PriceAt(*placement)
		}
		cost, err := bucketContentsCost(b)
		if err != nil {
			return EntryPage{}, err
		}
		if err := position.usePricing(cost); err != nil {
			return EntryPage{}, err
		}
		read, err := r.service.bucketLevel(ctx, id, b, r.Path, budget, nil, true, cost)
		if err != nil {
			return EntryPage{}, err
		}
		page := EntryPage{Source: source, ObservedAt: read.observedAt, Truncated: read.truncated, UnreadEntries: unreadOfPage(read), ExcludedBelow: read.excludedBelow, Items: []Entry{}}
		if cost != nil {
			page.Pricing = cost.prices
		}
		if page.ObservedAt.IsZero() {
			page.ObservedAt = storage.Instant(r.service.now())
		}
		if page.Truncated {
			return page, nil
		}
		ordered := sortEntries(read.entries, id, request.Sort, request.Descending, nil)
		if request.publicCursorKey != nil {
			position.placement = b.Location()
		}
		page.Items, page.NextCursor, err = cutPage(ordered, position, request, id, r.Path, source, nil)
		page.Total = new(int64(len(ordered)))
		return page, err
	})
}

func bucketStorageID(payload extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: payload}}
}
