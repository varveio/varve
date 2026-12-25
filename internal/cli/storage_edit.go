// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// storageEditRules are the relations of storage edit's flags: the pairs
// that exclude each other, in the contract's order, and that it needs one
// of its own.
var storageEditRules = rules{
	excludes: [][2]string{
		{"description", "remove-description"},
		{"live-listing", "no-live-listing"},
		{"anonymous", "no-anonymous"},
		{"anonymous", "s3-profile"},
		{"anonymous", "cloud-account"},
		{"s3-profile", "remove-s3-profile"},
		{"cloud-account", "remove-cloud-account"},
		{"gcs-location", "remove-gcs-location"},
		{"gcs-location-type", "remove-gcs-location"},
		{"gcs-data-location", "remove-gcs-location"},
		{"azure-region", "remove-azure-pricing"},
		{"azure-account-kind", "remove-azure-pricing"},
		{"azure-redundancy", "remove-azure-pricing"},
	},
	needsOneOf: append([]string{
		"slug", "live-listing", "no-live-listing", "inventory-retention", "no-inventory", "path",
		"anonymous", "no-anonymous", "reader", "s3-region", "s3-profile", "remove-s3-profile",
		"cloud-account", "remove-cloud-account",
		"gcs-location", "gcs-location-type", "gcs-data-location", "remove-gcs-location",
		"azure-region", "azure-account-kind", "azure-redundancy", "remove-azure-pricing", "all-containers",
	}, metadataFlagNames...),
}

// storageEditFlags are the values of storage edit's flags other than its
// description and tags.
type storageEditFlags struct {
	retention     string
	reader        string
	slug          string
	path          string
	s3Region      string
	profile       string
	cloudAccount  string
	location      string
	locationType  string
	dataLocations []string
	azureRegion   string
	accountKind   string
	redundancy    string
}

func (a *app) newStorageEdit() *cobra.Command {
	var (
		given    storageEditFlags
		metadata editFlags
	)
	command := &cobra.Command{
		Use:   "edit STORAGE",
		Short: "Change a storage's slug, description, tags and settings",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	flags := command.Flags()
	stringFlag(command, &given.slug, "slug", "", "SLUG", "A new slug")
	metadata.addDescriptionAndTags(command)
	flags.Bool("live-listing", false, "Let Varve read it directly")
	flags.Bool("no-live-listing", false, "Read it only from an inventory")
	stringFlag(command, &given.retention, "inventory-retention", "", "RETENTION", "Inventories made by Varve to keep: latest, two or all")
	flags.Bool("no-inventory", false, "Take the inventory in use out of use")
	stringFlag(command, &given.path, "path", "", "PATH", "Where the Filesystem's disk is mounted now")
	flags.Bool("anonymous", false, "A public bucket, read without credentials")
	flags.Bool("no-anonymous", false, "Read it with credentials again")
	stringFlag(command, &given.reader, "reader", "", "READER", "client: only the client that runs a command reads the Bucket; server: only the server")
	stringFlag(command, &given.s3Region, "s3-region", "", "REGION", "An S3 bucket's region")
	stringFlag(command, &given.profile, "s3-profile", "", "NAME", "The AWS profile that reads it")
	flags.Bool("remove-s3-profile", false, "Read it with its cloud account's profile again")
	stringFlag(command, &given.cloudAccount, "cloud-account", "", "CLOUD_ACCOUNT", "The cloud account it belongs to")
	flags.Bool("remove-cloud-account", false, "Unlink it from its cloud account")
	stringFlag(command, &given.location, "gcs-location", "", "LOCATION", "A GCS bucket's location")
	stringFlag(command, &given.locationType, "gcs-location-type", "", "TYPE", "region, dual-region or multi-region")
	arrayFlag(command, &given.dataLocations, "gcs-data-location", "", "REGION", "One of the two regions of a dual-region")
	flags.Bool("remove-gcs-location", false, "Forget a GCS bucket's stated location")
	stringFlag(command, &given.azureRegion, "azure-region", "", "REGION", "An Azure container's region, such as eastus")
	stringFlag(command, &given.accountKind, "azure-account-kind", "", "KIND", "An Azure account's kind: StorageV2 or BlobStorage")
	stringFlag(command, &given.redundancy, "azure-redundancy", "", "REDUNDANCY", "An Azure account's redundancy, such as LRS")
	flags.Bool("remove-azure-pricing", false, "Forget an Azure container's region, kind and redundancy")
	flags.Bool("all-containers", false, "Give an Azure container's region, kind and redundancy to every container of its storage account")

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := storageEditRules.check(command); err != nil {
			return err
		}
		storage, err := parseOperand(a.host, operandStorage, args[0])
		if err != nil {
			return err
		}
		patch, cloudAccount, err := storageEditPatch(a.host, command, given, &metadata)
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			storage, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			if patch.Protocol != nil {
				s.storageProvider = *patch.Protocol
			}
			var region wire.Field[string]
			if flags.Changed("s3-region") {
				region = wire.Of(given.s3Region)
			}
			if cloudAccount != "" || region.Set {
				if err := resolveStorageEdit(ctx, s, storage, cloudAccount, region, &patch); err != nil {
					return err
				}
			}

			var params *apiv1.UpdateStorageParams
			if all := typedFlags(flags)("all-containers"); all {
				params = &apiv1.UpdateStorageParams{AllContainers: &all}
			}
			response, err := s.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, storage, params, patch)
			if err != nil {
				if isCode(err, apierr.CodeStorageConflict) {
					return s.explainMove(ctx, err)
				}
				return err
			}
			updated, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), storageColumns(ctx, s), *updated)
			}
			out := command.OutOrStdout()
			if err := writeUpdated(out, s.rooted(ctx, *updated).label()); err != nil {
				return err
			}
			if azure := readStorageSettings(*updated).azure; params != nil && azure != nil {
				_, err := fmt.Fprintf(out, "Region, account kind and redundancy written to every container of %s\n", azure.StorageAccount)
				return err
			}
			return nil
		})
	}

	return command
}

// storageEditPatch builds every member of the updateStorage patch that the
// flags alone decide, and returns the cloud account to resolve:
// --cloud-account waits for the reads of resolveStorageEdit.
func storageEditPatch(h host, command *cobra.Command, given storageEditFlags, metadata *editFlags) (apiv1.StoragePatch, string, error) {
	typed := typedFlags(command.Flags())
	patch := apiv1.StoragePatch{}
	var err error
	if patch.Description, patch.Tags, err = thingMetadataPatch(command, metadata); err != nil {
		return patch, "", err
	}

	if typed("slug") {
		patch.Slug = wire.Of(given.slug)
	}
	if typed("inventory-retention") {
		patch.InventoryRetention = wire.Of(apiv1.InventoryRetention(given.retention))
	}
	switch {
	case typed("live-listing"):
		patch.LiveListing = wire.Of(true)
	case typed("no-live-listing"):
		patch.LiveListing = wire.Of(false)
	}
	if typed("no-inventory") {
		patch.InventoryID = wire.Null[string]()
	}
	if err := writeStorageSettings(h, storageUpdate{patch: &patch, flags: given}, command.Flags()); err != nil {
		return patch, "", err
	}

	switch {
	case typed("anonymous"):
		patch.Anonymous = wire.Of(true)
	case typed("no-anonymous"):
		patch.Anonymous = wire.Of(false)
	}
	if typed("reader") {
		reader, err := parseReader(given.reader)
		if err != nil {
			return patch, "", err
		}
		patch.Reader = wire.Of(reader)
	}

	switch {
	case typed("remove-cloud-account"):
		patch.CloudAccountID = wire.Null[string]()
	case typed("cloud-account"):
		name, err := parseOperand(h, operandCloudAccount, given.cloudAccount)
		if err != nil {
			return patch, "", err
		}
		return patch, name, nil
	}
	return patch, "", nil
}

// resolveStorageEdit makes the checks and sets the members that need the
// storage read first: --s3-region is refused as a mistake when it is not
// shaped like an AWS region for an S3 Bucket with no endpoint, and
// --cloud-account is set by the ID of the account named.
func resolveStorageEdit(ctx context.Context, s *session, storage, cloudAccount string, region wire.Field[string], patch *apiv1.StoragePatch) error {
	current, err := s.getStorage(ctx, storage)
	if err != nil {
		return err
	}

	if s3 := readStorageSettings(*current).s3; region.Set && s3 != nil && s3.EndpointURL == nil {
		if err := checkAWSRegion(region.Value); err != nil {
			return err
		}
	}

	if cloudAccount == "" {
		return nil
	}
	account, err := getCloudAccount(ctx, s, cloudAccount)
	if err != nil {
		return err
	}

	patch.CloudAccountID = wire.Of(account.ID)
	if current.Protocol != nil {
		s.link = accountLink{bucket: *current.Protocol, account: account.Provider}
	}
	return nil
}
