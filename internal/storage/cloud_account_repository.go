// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"maps"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// CloudAccountRepository stores cloud accounts.
type CloudAccountRepository interface {
	// ListCloudAccounts returns the cloud accounts in slug order.
	ListCloudAccounts(context.Context) ([]CloudAccountRecord, error)
	GetCloudAccountByID(context.Context, extid.Payload) (CloudAccountRecord, error)
	// AddCloudAccount runs decide over every cloud account in slug order in
	// one transaction and stores the record it returns when create is true.
	// decide must not call the repository, may run more than once on
	// transaction retry, and must be safe to rerun.
	AddCloudAccount(ctx context.Context, decide func(accounts []CloudAccountRecord) (record CloudAccountRecord, create bool, err error)) (CloudAccountRecord, bool, error)
	// EditCloudAccount applies edit to the cloud account ref names, read
	// in the same transaction, with every cloud account in slug order
	// beside it, and returns what it stored; an unchanged result keeps the
	// update time. edit must not call the repository, may run more than once
	// on transaction retry, and must be safe to rerun.
	EditCloudAccount(ctx context.Context, ref CloudAccountRef, now time.Time, edit func(current CloudAccountRecord, accounts []CloudAccountRecord) (CloudAccountRecord, error)) (CloudAccountRecord, error)
	// RemoveCloudAccount deletes the row of the cloud account ref names,
	// read in the same transaction, once check allows it, and returns it
	// as it was. check gets the cloud account, must not call the repository,
	// may run more than once on transaction retry, and must be safe to rerun.
	// One a Bucket belongs to, although check allows it, is
	// ErrCloudAccountInUse, and nothing is deleted.
	RemoveCloudAccount(ctx context.Context, ref CloudAccountRef, check func(account CloudAccountRecord) error) (CloudAccountRecord, error)
}

// CloudAccountRef names one cloud account as a request does: by its slug
// when Slug is not "", otherwise by its ID. A write resolves it in its own
// transaction, so a slug that no longer names the cloud account when the
// write begins names nothing.
type CloudAccountRef struct {
	ID   extid.Payload
	Slug string
}

// CloudProvider identifies whose account a cloud account is.
type CloudProvider string

const (
	// CloudProviderAWS is an AWS account.
	CloudProviderAWS CloudProvider = "aws"
	// CloudProviderGCP is a Google Cloud project.
	CloudProviderGCP CloudProvider = "gcp"
	// CloudProviderAzure is an Azure subscription.
	CloudProviderAzure CloudProvider = "azure"
)

// CloudAccountRecord is the adapter-neutral persisted cloud account.
type CloudAccountRecord struct {
	ID       extid.Payload
	Slug     string
	Name     string
	Provider CloudProvider
	// ProviderAccountID is the provider's own ID for the account; nil when
	// not stated.
	ProviderAccountID *string
	// AWSProfile is the default profile for an AWS account's Buckets.
	AWSProfile  *string
	Description *string
	Tags        map[string]string
	// BucketCount is the number of Bucket bindings that refer to this account.
	BucketCount int64
	// UnreadSettings reports that the stored settings hold one this binary
	// does not know, which a newer binary wrote: the account is shown with
	// the settings it knows, and is not changed.
	UnreadSettings bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// SameCloudAccountValues reports whether two cloud accounts hold the same
// writable values.
func SameCloudAccountValues(left, right CloudAccountRecord) bool {
	return left.Slug == right.Slug &&
		left.Name == right.Name &&
		equalText(left.ProviderAccountID, right.ProviderAccountID) &&
		equalText(left.AWSProfile, right.AWSProfile) &&
		equalText(left.Description, right.Description) &&
		maps.Equal(left.Tags, right.Tags)
}
