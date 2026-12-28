// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// storageFromResource is the one mapping of a Filesystem or Bucket to the
// wire; a Filesystem without a slug has a null one. A record the contract
// cannot show is INTERNAL rather than a response that breaks the schema.
// storageFromResource converts a persisted storage resource into its API
// representation. For a server whose home is not shown (NoHome), a managed or
// received inventory in use is shown by its stand-in name, and one whose
// handle lacks its ID is INTERNAL, so that the real folder it records is never
// shown. An external one is shown where it records.
func (backend Backend) storageFromResource(resource storage.Resource) (apiv1.Storage, error) {
	id := resource.ID()
	var slug *apiv1.Slug
	if name, ok := resource.Slug(); ok {
		slug = &name
	}

	tags := apiv1.Tags{}
	maps.Copy(tags, resource.Tags)
	attributes := apiv1.Attributes{}
	switch {
	case resource.Attributes != nil:
		maps.Copy(attributes, resource.Attributes)
	case resource.Filesystem != nil && resource.Filesystem.Attributes != nil:
		maps.Copy(attributes, resource.Filesystem.Attributes)
	case resource.Bucket != nil && resource.Bucket.Attributes != nil:
		maps.Copy(attributes, resource.Bucket.Attributes)
	}
	result := apiv1.Storage{
		ID:                 id.String(),
		Slug:               slug,
		Description:        resource.Description,
		Tags:               tags,
		Attributes:         attributes,
		InventoryRetention: apiv1.InventoryRetention(resource.InventoryRetention()),
		CreatedAt:          timestamp(resource.CreatedAt()),
		UpdatedAt:          timestamp(resource.UpdatedAt()),
	}

	if err := setStorageResponseSettings(&result, resource); err != nil {
		return apiv1.Storage{}, err
	}

	if handle := resource.InventoryHandle; handle != nil {
		result.InventoryID = inventoryID(handle.InventoryID)
		result.InventoryUse = inventoryUseWire(*handle)
		if (handle.Managed || handle.Received) && backend.NoHome {
			if handle.InventoryID == nil {
				return apiv1.Storage{}, apierr.New(apierr.CodeInternal, fmt.Sprintf("the record holds a managed or received inventory in use by %s without its ID", result.ID), nil)
			}
			shown := shownFolder(id, *handle.InventoryID)
			result.InventoryUse.Location = &shown
		}
	}

	return result, nil
}

func inventoryUseWire(handle storage.InventoryHandleRecord) *apiv1.InventoryUse {
	receipt := &apiv1.InventoryUse{
		Location:       &handle.Location,
		ManifestDigest: storage.ManifestDigest(handle.ManifestSHA256),
		PutInUseAt:     timestamp(handle.AttachedAt),
	}
	if !handle.PublishedAt.IsZero() {
		receipt.PublishedAt = new(timestamp(handle.PublishedAt))
	}
	if space := handle.Space; space != nil {
		receipt.Space = &apiv1.MeasuredSpace{
			TotalBytes:     space.TotalBytes,
			FreeBytes:      space.FreeBytes,
			AvailableBytes: space.AvailableBytes,
			MeasuredAt:     timestamp(space.MeasuredAt),
		}
	}

	return receipt
}

func bootVolumeGroup(group *storage.BootVolumeGroup) *apiv1.BootVolumeGroup {
	if group == nil {
		return nil
	}

	firmlinks := make([]apiv1.Firmlink, 0, len(group.Firmlinks))
	for _, firmlink := range group.Firmlinks {
		firmlinks = append(firmlinks, apiv1.Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath})
	}

	return &apiv1.BootVolumeGroup{Firmlinks: firmlinks}
}

// bootVolumeGroupFromWire is the group a client read on its own machine.
func bootVolumeGroupFromWire(group *apiv1.BootVolumeGroup) *storage.BootVolumeGroup {
	if group == nil {
		return nil
	}

	firmlinks := make([]storagepath.Firmlink, len(group.Firmlinks))
	for index, firmlink := range group.Firmlinks {
		firmlinks[index] = storagepath.Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}

	return &storage.BootVolumeGroup{Firmlinks: firmlinks}
}

// storageUpdateFromWire is a patch as the domain applies it.
func storageUpdateFromWire(patch apiv1.StoragePatch) (storage.StorageUpdate, error) {
	update := storage.StorageUpdate{
		Slug:               fieldValue(patch.Slug),
		Description:        setting(patch.Description),
		LiveListing:        fieldValue(patch.LiveListing),
		Anonymous:          fieldValue(patch.Anonymous),
		Reader:             (*storage.BucketReader)(fieldValue(patch.Reader)),
		InventoryRetention: (*storage.InventoryRetention)(fieldValue(patch.InventoryRetention)),
	}
	if patch.Tags.Set {
		update.ClearTags = patch.Tags.Null
		update.Tags = patch.Tags.Value
	}
	if patch.Attributes.Set {
		update.RemoveAttributes = patch.Attributes.Null
		update.Attributes = patch.Attributes.Value
	}
	if patch.AddAttributes != nil {
		update.AddAttributes = *patch.AddAttributes
	}
	if patch.RemoveAttributeValues != nil {
		update.RemoveAttributeValues = *patch.RemoveAttributeValues
	}
	if patch.CloudAccountID.Set {
		update.CloudAccount.Set = true
		if !patch.CloudAccountID.Null {
			account, err := extid.ParseAs(patch.CloudAccountID.Value, extid.CloudAccount)
			if err != nil {
				return storage.StorageUpdate{}, invalidMember("cloud_account_id", "is not a cloud account ID")
			}
			update.CloudAccount.Value = &account.Payload
		}
	}
	if patch.Filesystem != nil {
		update.Filesystem = &storage.FilesystemUpdate{Path: fieldValue(patch.Filesystem.Path)}
	}
	if patch.Options != nil {
		update.Options = make(map[string]*string, len(*patch.Options))
		for name, value := range *patch.Options {
			update.Options[name] = nil
			if value != nil {
				update.Options[name] = new(fmt.Sprint(value))
			}
		}
	}
	if patch.PricingSettings.Set {
		update.Pricing = pricingUpdate(patch.PricingSettings.Value)
		if patch.PricingSettings.Null {
			update.Pricing = &storage.PricingUpdate{Clear: true}
		}
	}

	return update, nil
}

func pricingUpdate(patch apiv1.PricingSettingsPatch) *storage.PricingUpdate {
	return &storage.PricingUpdate{
		Location: setting(patch.Location), LocationType: setting(patch.LocationType), DataLocations: setting(patch.DataLocations),
		Region: setting(patch.Region), AccountKind: setting(patch.AccountKind), Redundancy: setting(patch.Redundancy),
	}
}

// newFilesystem is a request for a Filesystem as the domain adds it. It
// refuses the members that only a Bucket takes.
func newFilesystem(body apiv1.CreateStorageRequest) (storage.NewFilesystem, error) {
	switch {
	case body.LookupLocation != nil:
		return storage.NewFilesystem{}, invalidMember("lookup_location", "is not taken by a Filesystem")
	case body.CloudAccountID != nil:
		return storage.NewFilesystem{}, invalidMember("cloud_account_id", "is not taken by a Filesystem, which belongs to no cloud account")
	case body.Anonymous != nil && *body.Anonymous:
		return storage.NewFilesystem{}, invalidMember("anonymous", "is not taken by a Filesystem, which is read on this machine")
	case body.Reader != nil:
		return storage.NewFilesystem{}, invalidMember("reader", "is not taken by a Filesystem, which is read on its own machine")
	}

	filesystem := body.Filesystem
	request := storage.NewFilesystem{
		Folder:             filesystem.Path,
		MountOnly:          filesystem.MountOnly != nil && *filesystem.MountOnly,
		MountOnlyFalse:     filesystem.MountOnly != nil && !*filesystem.MountOnly,
		WriteMarker:        filesystem.WriteMarker != nil && *filesystem.WriteMarker,
		RefreshStated:      body.Refresh != nil,
		BootVolumeGroup:    bootVolumeGroupFromWire(filesystem.BootVolumeGroup),
		Slug:               body.Slug,
		Description:        body.Description,
		LiveListing:        body.LiveListing,
		InventoryRetention: (*storage.InventoryRetention)(body.InventoryRetention),
	}
	if filesystem.MachineID != nil {
		id, err := extid.ParseMachineID(*filesystem.MachineID)
		if err != nil {
			return storage.NewFilesystem{}, invalidMember("filesystem.machine_id", "is not a machine ID")
		}
		request.Machine = &id.Payload
	}
	if body.Tags != nil {
		request.Tags = *body.Tags
	}
	if body.Attributes != nil {
		request.Attributes = *body.Attributes
	}
	return request, nil
}

// checkOptionTypes refuses a boolean for an option of provider's protocol
// that is text, and text for one that is a boolean. An option the protocol
// does not have is left for the domain to refuse.
func checkOptionTypes(provider storage.BucketProvider, values apiv1.OptionValues) error {
	protocol, _ := storage.ProtocolOf(provider)
	for _, name := range slices.Sorted(maps.Keys(values)) {
		option, known := protocol.Option(name)
		if !known || values[name] == nil {
			continue
		}
		_, given := values[name].(bool)
		switch wanted := option.Type == source.OptionBool; {
		case wanted && !given:
			return invalidMember("options."+name, "is not a boolean")
		case !wanted && given:
			return invalidMember("options."+name, "is not a string")
		}
	}
	return nil
}

// optionsFromWire is a request's options as the record keeps them, as text.
func optionsFromWire(values apiv1.OptionValues) map[string]string {
	options := make(map[string]string, len(values))
	for name, value := range values {
		options[name] = fmt.Sprint(value)
	}
	return options
}

// optionsToWire are options as an answer has them, each of its type. An
// endpoint this binary refuses, which another one stored, is shown without
// what can hold a secret.
func optionsToWire(protocol storage.BucketProtocol, options map[string]string) apiv1.OptionValues {
	values := make(apiv1.OptionValues, len(options))
	for name, value := range options {
		values[name] = value
		if option, _ := protocol.Option(name); option.Type == source.OptionBool {
			values[name] = value == "true"
		}
		if name == storage.OptionEndpointURL && !protocol.TakesOption(name, value) {
			values[name] = withoutSecrets(value)
		}
	}
	return values
}

// withoutSecrets is an endpoint without a user, a query or a fragment.
func withoutSecrets(endpoint string) string {
	endpoint, _, _ = strings.Cut(endpoint, "#")
	endpoint, _, _ = strings.Cut(endpoint, "?")
	host := 0
	if scheme := strings.Index(endpoint, "://"); scheme >= 0 {
		host = scheme + len("://")
	}
	if user := strings.LastIndex(endpoint, "@"); user >= host {
		return endpoint[:host] + endpoint[user+1:]
	}
	return endpoint
}

func pricingSettings(pricing storage.BucketPricing) *apiv1.PricingSettings {
	if pricing.IsZero() {
		return nil
	}
	return &apiv1.PricingSettings{
		Location: pricing.Location, LocationType: (*apiv1.GCSLocationType)(pricing.LocationType), DataLocations: dataLocations(pricing.DataLocations),
		Region: pricing.Region, AccountKind: (*apiv1.AzureAccountKind)(pricing.AccountKind), Redundancy: (*apiv1.AzureRedundancy)(pricing.Redundancy),
	}
}

func setStorageResponseSettings(result *apiv1.Storage, resource storage.Resource) error {
	if record := resource.Filesystem; record != nil {
		if record.Remote != nil {
			protocolName := record.Remote.Protocol
			result.Kind = apiv1.StorageKindFilesystem
			result.URI = record.Remote.URI
			result.LiveListing = record.LiveListing
			result.InventoryID = inventoryID(record.InventoryID)
			result.Protocol = &protocolName
			result.Filesystem = nil
			result.Options = apiv1.OptionValues{}
			for k, v := range record.Remote.Options {
				result.Options[k] = v
			}
			if proto, known := storage.RemoteFilesystemProtocolNamed(record.Remote.Protocol); known && proto.Capabilities.List {
				reader := apiv1.BucketReader(record.Remote.Reader)
				result.Reader = &reader
			}
			return nil
		}

		path, ok := record.MachinePath()
		if !ok {
			return apierr.New(apierr.CodeInternal, fmt.Sprintf("the record holds %s at a place it cannot show", result.ID), nil)
		}

		result.Kind = apiv1.StorageKindFilesystem
		result.URI = record.CurrentLocator
		result.LiveListing = record.LiveListing
		result.InventoryID = inventoryID(record.InventoryID)
		var volumeID *apiv1.FilesystemVolumeID
		if id := record.VolumeID; id != nil {
			volumeID = &apiv1.FilesystemVolumeID{Kind: string(id.Kind), Value: id.Value}
		}

		result.Filesystem = &apiv1.FilesystemSettings{
			VolumeID:        volumeID,
			MachineID:       extid.NewMachineID(record.Machine.ID).String(),
			Path:            path,
			MarkerRequired:  record.MarkerExpected,
			BootVolumeGroup: bootVolumeGroup(record.BootVolumeGroup),
		}
		return nil
	}

	record := *resource.Bucket
	// A protocol this binary does not know is shown as stored, with no URI
	// and no options.
	name := storage.ProviderName(record.Provider)
	protocol, _ := storage.ProtocolOf(record.Provider)

	result.Kind = apiv1.StorageKindBucket
	result.URI = storage.BucketURI(record)
	result.LiveListing = record.LiveListing
	result.Anonymous = record.Anonymous
	reader := apiv1.BucketReader(record.Reader)
	result.Reader = &reader
	result.InventoryID = inventoryID(record.InventoryID)
	result.Protocol = &name
	result.Options = optionsToWire(protocol, record.Options)
	result.PricingSettings = pricingSettings(record.Pricing)
	if record.CloudAccount != nil {
		account := extid.ID{Type: extid.CloudAccount, Payload: *record.CloudAccount}.String()
		result.CloudAccountID = &account
	}

	prices, err := storage.BucketPrices(record)
	if err != nil {
		return apierr.Wrap(apierr.CodeUnavailable, "storage could not read its rate card", nil, err)
	}
	result.Pricing = pricingFromDomain(prices)

	return nil
}

func dataLocations(regions []string) *[]string {
	if len(regions) == 0 {
		return nil
	}

	return &regions
}

func inventoryID(value *extid.Payload) *apiv1.InventoryID {
	if value == nil {
		return nil
	}

	id := extid.NewInventoryID(*value).String()
	return &id
}
