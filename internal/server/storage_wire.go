// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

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
	result := apiv1.Storage{
		ID:                 id.String(),
		Slug:               slug,
		Description:        resource.Description,
		Tags:               tags,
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

// storageRequestSettings projects a create or a patch into its domain request.
// The selected update carries its asserted storage identity into the domain transaction.
func storageRequestSettings(body *apiv1.CreateStorageRequest, patch *apiv1.StoragePatch) (*storage.NewFilesystem, storage.NewBucket, storage.StorageUpdate, error) {
	if patch != nil {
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
		if patch.CloudAccountID.Set {
			update.CloudAccount.Set = true
			if !patch.CloudAccountID.Null {
				account, err := extid.ParseAs(patch.CloudAccountID.Value, extid.CloudAccount)
				if err != nil {
					return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("cloud_account_id", "is not a cloud account ID")
				}
				update.CloudAccount.Value = &account.Payload
			}
		}

		if patch.Settings != nil {
			if patch.Kind == nil || !patch.Kind.Valid() {
				return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("kind", "must be filesystem or bucket")
			}
			if *patch.Kind == apiv1.StorageKindBucket && (patch.Protocol == nil || !patch.Protocol.Valid()) {
				return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("protocol", "is not a supported Bucket protocol")
			}
			var err error
			if *patch.Kind == apiv1.StorageKindFilesystem {
				var filesystem apiv1.FilesystemPatch
				filesystem, err = patch.Settings.AsFilesystemPatch()
				update.Filesystem = &storage.FilesystemUpdate{Path: fieldValue(filesystem.Path)}
			} else {
				err = bucketProjectionOf(*patch.Protocol).patch(*patch.Settings, &update)
			}
			if err != nil {
				return nil, storage.NewBucket{}, storage.StorageUpdate{}, err
			}
		}

		return nil, storage.NewBucket{}, update, nil
	}

	if body.Kind == apiv1.StorageKindFilesystem {
		if body.LookupLocation != nil {
			return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("lookup_location", "is not taken by a Filesystem")
		}
		filesystem, err := body.Settings.AsNewFilesystem()
		if err != nil {
			return nil, storage.NewBucket{}, storage.StorageUpdate{}, err
		}
		if body.CloudAccountID != nil {
			return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("cloud_account_id", "is not taken by a Filesystem, which belongs to no cloud account")
		}
		if body.Anonymous != nil && *body.Anonymous {
			return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("anonymous", "is not taken by a Filesystem, which is read on this machine")
		}
		if body.Reader != nil {
			return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("reader", "is not taken by a Filesystem, which is read on its own machine")
		}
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
				return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("settings.machine_id", "is not a machine ID")
			}
			request.Machine = &id.Payload
		}
		if body.Tags != nil {
			request.Tags = *body.Tags
		}
		return &request, storage.NewBucket{}, storage.StorageUpdate{}, nil
	}

	if body.Kind != apiv1.StorageKindBucket {
		return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("kind", "must be filesystem or bucket")
	}
	if body.Protocol == nil || !body.Protocol.Valid() {
		return nil, storage.NewBucket{}, storage.StorageUpdate{}, invalidMember("protocol", "is not a supported Bucket protocol")
	}
	bucket, err := newBucket(*body)
	if err != nil {
		return nil, storage.NewBucket{}, storage.StorageUpdate{}, err
	}

	if err := bucketProjectionOf(*body.Protocol).create(body.Settings, &bucket); err != nil {
		return nil, storage.NewBucket{}, storage.StorageUpdate{}, err
	}

	return nil, bucket, storage.StorageUpdate{}, nil
}

func setStorageResponseSettings(result *apiv1.Storage, resource storage.Resource) error {
	if record := resource.Filesystem; record != nil {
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

		return result.Settings.FromFilesystemSettings(apiv1.FilesystemSettings{
			VolumeID:        volumeID,
			MachineID:       extid.NewMachineID(record.Machine.ID).String(),
			Path:            path,
			MarkerRequired:  record.MarkerExpected,
			BootVolumeGroup: bootVolumeGroup(record.BootVolumeGroup),
		})
	}

	record := *resource.Bucket
	// A protocol this binary does not know is shown as stored, with no
	// URI and an empty settings object.
	protocol := apiv1.StorageProtocol(storage.ProviderName(record.Provider))

	result.Kind = apiv1.StorageKindBucket
	result.URI = storage.BucketURI(record)
	result.LiveListing = record.LiveListing
	result.Anonymous = record.Anonymous
	reader := apiv1.BucketReader(record.Reader)
	result.Reader = &reader
	result.InventoryID = inventoryID(record.InventoryID)
	result.Protocol = &protocol
	if record.CloudAccount != nil {
		account := extid.ID{Type: extid.CloudAccount, Payload: *record.CloudAccount}.String()
		result.CloudAccountID = &account
	}

	var err error
	if protocol, known := storage.ProtocolOf(record.Provider); known {
		err = bucketProjectionOf(apiv1.StorageProtocol(protocol.Name)).read(record, result)
	} else {
		err = result.Settings.FromOpaqueStorageSettings(apiv1.OpaqueStorageSettings{})
	}
	if err != nil {
		return err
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

// bucketProjection is one provider's projection of a Bucket's settings
// between the wire and the domain: a create's settings onto the new Bucket,
// a patch's onto the update, and a record's onto the response.
type bucketProjection struct {
	create func(apiv1.NewStorageSettings, *storage.NewBucket) error
	patch  func(apiv1.StorageSettingsPatch, *storage.StorageUpdate) error
	read   func(storage.BucketRecord, *apiv1.Storage) error
}

// bucketProjections are the typed projections of the providers whose
// Buckets have settings beyond their identity.
var bucketProjections = map[apiv1.StorageProtocol]bucketProjection{
	apiv1.StorageProtocolS3:        {createS3, patchS3, readS3},
	apiv1.StorageProtocolGcs:       {createGCS, patchGCS, readGCS},
	apiv1.StorageProtocolAzureBlob: {createAzure, patchAzure, readAzure},
}

// bucketProjectionOf is the projection of provider, one the contract
// names: its typed one, or else that of its identity members alone.
func bucketProjectionOf(provider apiv1.StorageProtocol) bucketProjection {
	if projection, found := bucketProjections[provider]; found {
		return projection
	}
	protocol, _ := storage.ProtocolNamed(string(provider))
	return identityProjection(protocol)
}

// identityProjection is the projection of a protocol whose Buckets have no
// settings beyond their identity: its identity members are the Bucket's
// namespace, when its address holds one, and its name. Any other member a
// create or a patch states is refused, since nothing would keep it.
func identityProjection(protocol storage.BucketProtocol) bucketProjection {
	identity := protocol.IdentityMembers()
	return bucketProjection{
		create: func(settings apiv1.NewStorageSettings, bucket *storage.NewBucket) error {
			members, err := settingsMembers(settings, identity)
			if err != nil {
				return err
			}
			values := make([]string, len(identity))
			for i, name := range identity {
				if json.Unmarshal(members[name], &values[i]) != nil {
					return invalidMember("settings."+name, "is not a string")
				}
			}

			bucket.Provider = protocol.Provider
			bucket.Name = values[len(values)-1]
			if protocol.NamespaceInAddress {
				bucket.StorageAccount = values[0]
			}
			return nil
		},
		patch: func(settings apiv1.StorageSettingsPatch, update *storage.StorageUpdate) error {
			update.Unset = protocol.Provider
			_, err := settingsMembers(settings, nil)
			return err
		},
		read: func(record storage.BucketRecord, result *apiv1.Storage) error {
			values := []string{record.Name}
			if protocol.NamespaceInAddress {
				values = []string{record.Namespace, record.Name}
			}
			// The members are written in the schema's order, as a typed
			// settings object's are.
			object := []byte{'{'}
			for i, name := range identity {
				member, err := json.Marshal(map[string]string{name: values[i]})
				if err != nil {
					return err
				}
				if i > 0 {
					object = append(object, ',')
				}
				object = append(object, member[1:len(member)-1]...)
			}
			return result.Settings.UnmarshalJSON(append(object, '}'))
		},
	}
}

// settingsMembers are the members of a settings object, refusing, in the
// order of their names, the first that is not one of kept.
func settingsMembers(settings json.Marshaler, kept []string) (map[string]json.RawMessage, error) {
	raw, err := settings.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if !slices.Contains(kept, name) {
			return nil, invalidMember("settings."+name, "is not kept by this varve")
		}
	}

	return members, nil
}

func createS3(settings apiv1.NewStorageSettings, bucket *storage.NewBucket) error {
	s3, err := settings.AsNewS3Bucket()
	if err != nil {
		return err
	}
	bucket.Provider = storage.BucketProviderS3
	bucket.Name = s3.Bucket
	bucket.Region = &s3.Region
	bucket.EndpointURL = s3.EndpointURL
	bucket.PathStyle = s3.PathStyle
	bucket.AWSProfile = s3.Profile
	return nil
}

func patchS3(settings apiv1.StorageSettingsPatch, update *storage.StorageUpdate) error {
	s3, err := settings.AsS3Patch()
	update.S3 = &storage.S3Update{Region: fieldValue(s3.Region), Profile: setting(s3.Profile)}
	return err
}

func readS3(record storage.BucketRecord, result *apiv1.Storage) error {
	if record.Region == nil {
		return apierr.New(apierr.CodeInternal, fmt.Sprintf("the record holds %s without a region", result.ID), nil)
	}
	return result.Settings.FromS3Settings(apiv1.S3Settings{
		Bucket:      record.Name,
		Region:      *record.Region,
		EndpointURL: record.EndpointURL,
		PathStyle:   record.UsePathStyle != nil && *record.UsePathStyle,
		Profile:     record.AWSProfile,
	})
}

func createGCS(settings apiv1.NewStorageSettings, bucket *storage.NewBucket) error {
	gcs, err := settings.AsNewGCSBucket()
	if err != nil {
		return err
	}
	bucket.Provider = storage.BucketProviderGCS
	bucket.Name = gcs.Bucket
	bucket.Region = gcs.Location
	bucket.LocationType = (*string)(gcs.LocationType)
	if gcs.DataLocations != nil {
		bucket.DataLocations = *gcs.DataLocations
	}
	return nil
}

func patchGCS(settings apiv1.StorageSettingsPatch, update *storage.StorageUpdate) error {
	gcs, err := settings.AsGCSPatch()
	update.GCS = &storage.GCSUpdate{
		Location: setting(gcs.Location), LocationType: setting(gcs.LocationType), DataLocations: setting(gcs.DataLocations),
	}
	return err
}

func readGCS(record storage.BucketRecord, result *apiv1.Storage) error {
	return result.Settings.FromGCSSettings(apiv1.GCSSettings{
		Bucket:        record.Name,
		Location:      record.Region,
		LocationType:  (*apiv1.GCSLocationType)(record.LocationType),
		DataLocations: dataLocations(record.DualRegions),
	})
}

func createAzure(settings apiv1.NewStorageSettings, bucket *storage.NewBucket) error {
	azure, err := settings.AsNewAzureBlobContainer()
	if err != nil {
		return err
	}
	bucket.Provider = storage.BucketProviderAzure
	bucket.Name = azure.Container
	bucket.StorageAccount = azure.StorageAccount
	bucket.Region = azure.Region
	bucket.AccountKind = (*string)(azure.AccountKind)
	bucket.Redundancy = (*string)(azure.Redundancy)
	return nil
}

func patchAzure(settings apiv1.StorageSettingsPatch, update *storage.StorageUpdate) error {
	azure, err := settings.AsAzureBlobPatch()
	update.Azure = &storage.AzureUpdate{
		Region: setting(azure.Region), AccountKind: setting(azure.AccountKind), Redundancy: setting(azure.Redundancy),
	}
	return err
}

func readAzure(record storage.BucketRecord, result *apiv1.Storage) error {
	return result.Settings.FromAzureBlobSettings(apiv1.AzureBlobSettings{
		StorageAccount: record.Namespace,
		Container:      record.Name,
		Region:         record.Region,
		AccountKind:    (*apiv1.AzureAccountKind)(record.AccountKind),
		Redundancy:     (*apiv1.AzureRedundancy)(record.Redundancy),
	})
}
