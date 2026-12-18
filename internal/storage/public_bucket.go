// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
)

// PublicBucketRead is an unsigned read resolved against the record. A missing
// Bucket has only a provider binding. Its URI identifies the result.
type PublicBucketRead struct {
	service     *Service
	bucket      BucketRecord
	recorded    bool
	regionGiven bool
	Path        string
}

// StorageID returns the recorded identity, or nil for a transient read.
func (r PublicBucketRead) StorageID() *extid.StorageID {
	if !r.recorded {
		return nil
	}
	return new(bucketStorageID(r.bucket.ID))
}

// Region returns the S3 region used for this read, including a successful retry.
func (r PublicBucketRead) Region() *string {
	if r.bucket.Provider == BucketProviderS3 {
		return r.bucket.Region
	}
	return nil
}

// SplitBucketURI separates the Bucket address from its literal key. Key bytes
// are never URL-decoded, path-cleaned or interpreted as endpoint settings.
func SplitBucketURI(uri string) (root, path string, err error) {
	scheme, rest, ok := strings.Cut(uri, "://")
	protocol, known := ProtocolOfScheme(scheme)
	if !ok || !known {
		return "", "", invalidBucketMember("uri", "must name an S3, GCS or Azure Bucket")
	}
	name, path, _ := strings.Cut(rest, "/")
	root = scheme + "://" + name
	if protocol.NamespaceInAddress {
		var container string
		container, path, _ = strings.Cut(path, "/")
		if !ValidAzureStorageAccount(name) || !ValidAzureContainerName(container) {
			return "", "", invalidBucketMember("uri", "must name az://ACCOUNT/CONTAINER")
		}
		root += "/" + container
	}
	return root, path, nil
}

var publicBucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*[a-z0-9]$`)
var awsRegionName = regexp.MustCompile(`^([a-z0-9]+-){2,}[0-9]+$`)

// ValidAWSRegion checks the shape of an AWS region before using it to select
// a provider endpoint, including regions reported by S3 redirects.
func ValidAWSRegion(region string) bool {
	return len(region) <= 63 && awsRegionName.MatchString(region)
}

// ResolvePublicBucket applies recorded URI ambiguity and live-listing policy
// before constructing any transient binding. It contacts no provider.
func (s *Service) ResolvePublicBucket(ctx context.Context, uri, region string) (PublicBucketRead, error) {
	root, path, err := SplitBucketURI(uri)
	if err != nil {
		return PublicBucketRead{}, err
	}
	buckets, err := s.repository.ListBuckets(ctx)
	if err != nil {
		return PublicBucketRead{}, err
	}
	read := PublicBucketRead{service: s, Path: path, regionGiven: region != ""}
	var names []string
	for _, bucket := range buckets {
		if BucketURI(bucket) == root {
			names = append(names, bucket.Slug)
			read.bucket = bucket
		}
	}
	switch len(names) {
	case 0:
	case 1:
		read.recorded = true
		if !read.bucket.LiveListing {
			return PublicBucketRead{}, LiveListingOff(*read.StorageID())
		}
		if region != "" {
			return PublicBucketRead{}, invalidBucketMember("s3_region", "is only used for an unrecorded S3 Bucket")
		}
		return read, nil
	default:
		slices.Sort(names)
		return PublicBucketRead{}, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("%s names %d Buckets (%s); name one by its slug", root, len(names), strings.Join(names, ", ")), nil)
	}
	scheme, name, _ := strings.Cut(root, "://")
	protocol, _ := ProtocolOfScheme(scheme)
	binding := NewBucket{Provider: protocol.Provider, Name: name, Anonymous: new(true)}
	if protocol.NamespaceInAddress {
		binding.StorageAccount, binding.Name, _ = strings.Cut(name, "/")
	} else if !publicBucketName.MatchString(name) || strings.Contains(name, "..") {
		return PublicBucketRead{}, invalidBucketMember("uri", "must name a provider Bucket")
	}
	if region != "" && (scheme != "s3" || !ValidAWSRegion(region)) {
		return PublicBucketRead{}, invalidBucketMember("s3_region", "must name an AWS region for an unrecorded S3 Bucket")
	}
	if scheme == "s3" {
		if region == "" {
			region = "us-east-1"
		}
		binding.Region = &region
	}
	read.bucket, err = binding.binding()
	read.bucket.LiveListing = true
	read.bucket.Slug = root
	read.bucket.publicEndpoint = true
	return read, err
}

// retryPublicRead restarts an unsigned operation from scratch at most once.
// Neither the redirect URL nor an endpoint from the environment is used.
func retryPublicRead[T any](r *PublicBucketRead, read func(BucketRecord) (T, error)) (T, error) {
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
	if bucket.Provider == BucketProviderS3 && details["reason"] == "region_redirect" && !r.regionGiven {
		region, _ := details["region"].(string)
		if ValidAWSRegion(region) && region != *bucket.Region {
			bucket.Region = &region
			result, err = read(bucket)
			if err == nil {
				r.bucket.Region = bucket.Region
				return result, nil
			}
			if !errors.As(err, &failure) {
				return result, err
			}
			details = failure.Details()
		}
	}
	delete(details, "storage_id")
	uri := BucketURI(bucket)
	details["uri"] = uri
	message := failure.Message()
	switch details["reason"] {
	case "region_redirect":
		message = "S3 region discovery failed for " + uri + ". Retry with --s3-region REGION."
	case "not_found":
		message = uri + " was not found. Check the bucket name."
		if bucket.Provider == BucketProviderAzure {
			message = uri + " was not found. Check the container name."
		}
	case "network":
		message = uri + " could not be reached over the network. Check the connection and retry."
	case "host_not_found":
		host, _ := details["host"].(string)
		message = "the host " + host + " for " + uri + " was not found."
		switch bucket.Provider {
		case BucketProviderAzure:
			message += " Check the storage account name."
		case BucketProviderS3:
			message += " Check the bucket name and AWS region."
		}
	case "access_denied":
		if r.Path != "" && !strings.HasSuffix(r.Path, "/") {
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
func (s *Service) publicPricingBucket(ctx context.Context, bucket BucketRecord, budget time.Duration) (BucketRecord, time.Duration) {
	if bucket.Provider != BucketProviderGCS {
		return bucket, budget
	}
	reader, ok := s.bucketSource.(interface {
		PublicGCSLocation(context.Context, BucketRecord) (BucketLocation, error)
	})
	if !ok {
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
	location, err := reader.PublicGCSLocation(lookup, bucket)
	if budget > 0 {
		// Zero means unlimited to the listing reader.
		budget = max(time.Nanosecond, budget-time.Since(start))
	}
	if err != nil {
		return bucket, budget
	}
	location, err = normalizeBucketLocation(location)
	if err == nil {
		bucket.Region, bucket.LocationType, bucket.DualRegions = location.Region, location.LocationType, location.DualRegions
	}
	return bucket, budget
}

// Usage totals the requested prefix without saving the read.
func (r *PublicBucketRead) Usage(ctx context.Context, q UsageQuery, budget time.Duration) (Summary, error) {
	if id := r.StorageID(); id != nil {
		return r.service.SummarizeLive(ctx, *id, r.Path, q, budget, true)
	}
	return retryPublicRead(r, func(b BucketRecord) (Summary, error) {
		return r.service.summarize(ctx, bucketStorageID(b.ID), r.Path, q, usageSource{live: true, anonymous: true, budget: budget, transient: &b})
	})
}

// Patterns describes repeating names under the requested prefix.
func (r *PublicBucketRead) Patterns(ctx context.Context, budget time.Duration) (pathsummary.Summary, LiveRead, error) {
	if id := r.StorageID(); id != nil {
		return r.service.LivePathPatterns(ctx, *id, r.Path, budget, true)
	}
	var facts LiveRead
	report, err := retryPublicRead(r, func(b BucketRecord) (pathsummary.Summary, error) {
		id := bucketStorageID(b.ID)
		if err := validateEntriesPath(id, r.Path); err != nil {
			return pathsummary.Summary{}, err
		}
		source, err := r.service.bucketWalkSource()
		if err != nil {
			return pathsummary.Summary{}, err
		}
		var report pathsummary.Summary
		report, facts, err = source.LiveBucketPatterns(ctx, b, id, r.Path, budget)
		return report, err
	})
	return report, facts, err
}

// Entries lists one level and binds each continuation to this Bucket's URI.
func (r *PublicBucketRead) Entries(ctx context.Context, request EntriesRequest) (EntryPage, error) {
	request.Anonymous = true
	request.Source = new(EntrySourceLive)
	if id := r.StorageID(); id != nil {
		return r.service.ListEntries(ctx, *id, r.Path, request)
	}
	request.cursorURI = BucketURI(r.bucket)
	id := bucketStorageID(r.bucket.ID)
	if err := validateEntriesPath(id, r.Path); err != nil {
		return EntryPage{}, err
	}
	if r.bucket.Provider == BucketProviderS3 || r.bucket.Provider == BucketProviderGCS {
		request.publicCursorKey = r.service.publicCursorKey[:]
	}
	position, source, err := entryPosition(id, r.Path, request, nil)
	if err != nil {
		return EntryPage{}, err
	}

	if placement := position.placement; placement != nil && r.bucket.Provider == BucketProviderS3 {
		if r.regionGiven && *r.bucket.Region != *placement.Region {
			return EntryPage{}, invalidEntryCursor()
		}
		r.bucket.Region = placement.Region
	}
	return retryPublicRead(r, func(b BucketRecord) (EntryPage, error) {
		budget := request.MaxDuration
		if placement := position.placement; placement == nil {
			b, budget = r.service.publicPricingBucket(ctx, b, budget)
		} else if b.Provider == BucketProviderGCS {
			b.Region, b.LocationType, b.DualRegions = placement.Region, placement.LocationType, placement.DualRegions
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
			page.ObservedAt = r.service.now().UTC()
		}
		if page.Truncated {
			return page, nil
		}
		ordered := sortEntries(read.entries, id, request.Sort, request.Descending, nil)
		if request.publicCursorKey != nil {
			position.placement = &BucketLocation{Region: b.Region, LocationType: b.LocationType, DualRegions: b.DualRegions}
		}
		page.Items, page.NextCursor, err = cutPage(ordered, position, request, id, r.Path, source, nil)
		page.Total = new(int64(len(ordered)))
		return page, err
	})
}

func bucketStorageID(payload extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: payload}}
}
