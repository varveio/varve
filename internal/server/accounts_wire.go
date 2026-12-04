// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"maps"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// cloudAccountWire is the one mapping of a cloud account to the wire.
func cloudAccountWire(record storage.CloudAccountRecord) apiv1.CloudAccount {
	tags := apiv1.Tags{}
	maps.Copy(tags, record.Tags)

	var aws *apiv1.AWSAccountSettings
	if record.Provider == storage.CloudProviderAWS {
		aws = &apiv1.AWSAccountSettings{Profile: record.AWSProfile}
	}

	return apiv1.CloudAccount{
		ID:                extid.ID{Type: extid.CloudAccount, Payload: record.ID}.String(),
		Slug:              record.Slug,
		Name:              record.Name,
		Provider:          apiv1.CloudProvider(record.Provider),
		ProviderAccountID: record.ProviderAccountID,
		Description:       record.Description,
		Tags:              tags,
		Aws:               aws,
		BucketCount:       record.BucketCount,
		CreatedAt:         timestamp(record.CreatedAt),
		UpdatedAt:         timestamp(record.UpdatedAt),
	}
}

// newCloudAccount is the domain's request to add the cloud account body
// describes.
func newCloudAccount(body apiv1.CreateCloudAccountRequest) storage.NewCloudAccount {
	request := storage.NewCloudAccount{
		Name:              body.Name,
		Slug:              body.Slug,
		Provider:          storage.CloudProvider(body.Provider),
		ProviderAccountID: body.ProviderAccountID,
		Description:       body.Description,
		AWS:               body.Aws != nil,
	}
	if body.Tags != nil {
		request.Tags = *body.Tags
	}
	if body.Aws != nil {
		request.AWSProfile = body.Aws.Profile
	}

	return request
}

// cloudAccountEdit is the domain's form of a cloud account's patch. Null
// is refused for the members that cannot be removed; when several are
// null, the first of slug, name and aws is named.
func cloudAccountEdit(patch apiv1.CloudAccountPatch) (storage.CloudAccountEdit, error) {
	fixed := []struct {
		field string
		null  bool
	}{
		{"slug", patch.Slug.Null},
		{"name", patch.Name.Null},
		{"aws", patch.Aws.Null},
	}
	for _, member := range fixed {
		if member.null {
			return storage.CloudAccountEdit{}, invalidMember(member.field, "cannot be removed")
		}
	}

	edit := storage.CloudAccountEdit{
		Slug:              present(patch.Slug),
		Name:              present(patch.Name),
		ProviderAccountID: patchMember(patch.ProviderAccountID),
		Description:       patchMember(patch.Description),
		ClearTags:         patch.Tags.Null,
		Tags:              patch.Tags.Value,
		AWS:               patch.Aws.Set,
		AWSProfile:        patchMember(patch.Aws.Value.Profile),
	}

	return edit, nil
}

// present is a patch member's value, nil when it is absent.
func present[T any](field wire.Field[T]) *T {
	if !field.Set || field.Null {
		return nil
	}

	return &field.Value
}

func patchMember[T any](field wire.Field[T]) storage.PatchMember[T] {
	return storage.PatchMember[T]{Set: field.Set, Value: present(field)}
}

// cloudAccountList is what a cursor of listCloudAccounts binds: the
// operation and the limit.
func cloudAccountList(limit int) listRequest {
	return listRequest{Operation: "listCloudAccounts", Limit: limit}
}

// cloudAccountPage is the page of the slug-ordered records after the slug
// after.
func cloudAccountPage(sorted []storage.CloudAccountRecord, after string, limit int) apiv1.CloudAccountPage {
	page := apiv1.CloudAccountPage{Items: []apiv1.CloudAccount{}, Total: int64(len(sorted))}
	for _, record := range sorted {
		if after != "" && record.Slug <= after {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = cloudAccountList(limit).next(page.Items[limit-1].Slug)
			break
		}
		page.Items = append(page.Items, cloudAccountWire(record))
	}

	return page
}
