// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/wire"
)

type storageSettings struct {
	filesystem *apiv1.FilesystemSettings
	s3         *apiv1.S3Settings
	gcs        *apiv1.GCSSettings
	azure      *apiv1.AzureBlobSettings
}

// r2Endpoint reports whether the Bucket is at a Cloudflare R2 endpoint, whose
// refreshed prefix Varve does not write into its inventory
// (swathsource.WalkRefused).
func (settings storageSettings) r2Endpoint() bool {
	return settings.s3 != nil && swathsource.WalkRefused(storage.BucketRecord{Provider: storage.BucketProviderS3, EndpointURL: settings.s3.EndpointURL})
}

// readStorageSettings selects the typed settings by the storage kind and
// provider; a Bucket of a provider with no typed settings has none.
func readStorageSettings(storage apiv1.Storage) storageSettings {
	if storage.Kind == apiv1.StorageKindFilesystem {
		return storageSettings{filesystem: decodedSettings(storage.Settings.AsFilesystemSettings())}
	}
	if storage.Kind == apiv1.StorageKindBucket && storage.Protocol != nil {
		if read, typed := settingsReaders[*storage.Protocol]; typed {
			return read(storage.Settings)
		}
	}
	return storageSettings{}
}

// settingsReaders read the typed settings of each provider that has them.
var settingsReaders = map[apiv1.StorageProtocol]func(apiv1.StorageSettings) storageSettings{
	apiv1.StorageProtocolS3: func(settings apiv1.StorageSettings) storageSettings {
		return storageSettings{s3: decodedSettings(settings.AsS3Settings())}
	},
	apiv1.StorageProtocolGcs: func(settings apiv1.StorageSettings) storageSettings {
		return storageSettings{gcs: decodedSettings(settings.AsGCSSettings())}
	},
	apiv1.StorageProtocolAzureBlob: func(settings apiv1.StorageSettings) storageSettings {
		return storageSettings{azure: decodedSettings(settings.AsAzureBlobSettings())}
	},
}

func decodedSettings[T any](value T, err error) *T {
	if err != nil {
		return nil
	}
	return &value
}

type storageCreate struct {
	body  *apiv1.CreateStorageRequest
	form  addForm
	word  string
	flags storageAddFlags
}

type storageUpdate struct {
	patch *apiv1.StoragePatch
	flags storageEditFlags
}

// writeStorageSettings projects the operand and flags onto the settings
// and selectors of a create or update request.
func writeStorageSettings[T storageCreate | storageUpdate](h host, request T, flags *pflag.FlagSet) error {
	changed := typedFlags(flags)
	switch request := any(request).(type) {
	case storageCreate:
		body, form, word := request.body, request.form, request.word
		switch form {
		case addPath:
			path, err := serverPath(h, "PATH", word)
			if err != nil {
				return err
			}
			filesystem := apiv1.NewFilesystem{Path: path}
			if changed("mount-only") {
				filesystem.MountOnly = boolOf(true)
			}
			if changed("write-marker") {
				filesystem.WriteMarker = boolOf(true)
			}
			body.Kind = apiv1.StorageKindFilesystem
			if changed("no-refresh") {
				body.Refresh = boolOf(false)
			}
			return body.Settings.FromNewFilesystem(filesystem)

		default:
			protocol, _ := storage.ProtocolOfScheme(strings.TrimSuffix(string(form), "://"))
			identity := protocol.IdentityMembers()
			name, err := uriBucket(word, string(form), len(identity))
			if err != nil {
				return err
			}
			// A URI that names fewer components than the identity sends
			// the missing ones empty, for the operation to refuse.
			components := strings.SplitN(name, "/", len(identity))
			components = append(components, make([]string, len(identity)-len(components))...)
			body.Kind = apiv1.StorageKindBucket
			body.Protocol = new(apiv1.StorageProtocol(protocol.Name))
			if settings, typed := addSettings[form]; typed {
				return settings(request, components, changed)
			}

			members := make(map[string]string, len(identity))
			for i, member := range identity {
				members[member] = components[i]
			}
			encoded, err := json.Marshal(members)
			if err != nil {
				return err
			}
			return body.Settings.UnmarshalJSON(encoded)
		}

	case storageUpdate:
		patch, given := request.patch, request.flags
		s3, gcs, azure := s3Patch(changed, given), gcsPatch(changed, given), azurePatch(changed, given)
		count := 0
		for _, selected := range []bool{changed("path"), s3 != nil, gcs != nil, azure != nil} {
			if selected {
				count++
			}
		}
		if count > 1 {
			return newFailure(apierr.CodeInvalidRequest, nil, "settings flags for different storage kinds or protocols cannot be combined")
		}
		if count == 0 {
			return nil
		}

		patch.Settings = new(apiv1.StorageSettingsPatch)
		if changed("path") {
			path, err := serverPath(h, "PATH", given.path)
			if err != nil {
				return err
			}
			patch.Kind = new(apiv1.StorageKindFilesystem)
			return patch.Settings.FromFilesystemPatch(apiv1.FilesystemPatch{Path: wire.Of(path)})
		}

		patch.Kind = new(apiv1.StorageKindBucket)
		switch {
		case s3 != nil:
			patch.Protocol = new(apiv1.StorageProtocolS3)
			return patch.Settings.FromS3Patch(*s3)
		case gcs != nil:
			patch.Protocol = new(apiv1.StorageProtocolGcs)
			return patch.Settings.FromGCSPatch(*gcs)
		default:
			patch.Protocol = new(apiv1.StorageProtocolAzureBlob)
			return patch.Settings.FromAzureBlobPatch(*azure)
		}
	}

	return nil
}

// addSettings write the settings of the forms whose providers have settings
// beyond the identity the URI gives, components; any other form's settings
// are its identity members alone.
var addSettings = map[addForm]func(request storageCreate, components []string, changed func(string) bool) error{
	addS3:    addS3Settings,
	addGCS:   addGCSSettings,
	addAzure: addAzureSettings,
}

func addS3Settings(request storageCreate, components []string, changed func(string) bool) error {
	given := request.flags
	if !changed("s3-region") {
		return mistakef("%s needs --s3-region", displayWord(request.word))
	}
	s3 := apiv1.NewS3Bucket{Bucket: components[0], Region: given.s3Region}
	if changed("endpoint-url") {
		s3.EndpointURL = &given.endpointURL
	} else if err := checkAWSRegion(given.s3Region); err != nil {
		return err
	}
	switch {
	case changed("s3-path-style"):
		s3.PathStyle = boolOf(true)
	case changed("no-s3-path-style"):
		s3.PathStyle = boolOf(false)
	}
	if changed("s3-profile") {
		s3.Profile = &given.profile
	}
	return request.body.Settings.FromNewS3Bucket(s3)
}

func addGCSSettings(request storageCreate, components []string, changed func(string) bool) error {
	given := request.flags
	gcs := apiv1.NewGCSBucket{Bucket: components[0]}
	if changed("gcs-location") {
		gcs.Location = &given.location
	}
	if changed("gcs-location-type") {
		locationType := apiv1.GCSLocationType(given.locationType)
		gcs.LocationType = &locationType
	}
	if changed("gcs-data-location") {
		gcs.DataLocations = &given.dataLocations
	}
	return request.body.Settings.FromNewGCSBucket(gcs)
}

func addAzureSettings(request storageCreate, components []string, changed func(string) bool) error {
	given := request.flags
	azure := apiv1.NewAzureBlobContainer{StorageAccount: components[0], Container: components[1]}
	if changed("azure-region") {
		azure.Region = &given.azureRegion
	}
	if changed("azure-account-kind") {
		kind := apiv1.AzureAccountKind(given.accountKind)
		azure.AccountKind = &kind
	}
	if changed("azure-redundancy") {
		redundancy := apiv1.AzureRedundancy(given.redundancy)
		azure.Redundancy = &redundancy
	}
	return request.body.Settings.FromNewAzureBlobContainer(azure)
}

// s3Patch is the S3 settings patch, or nil when no S3 settings flag was given.
func s3Patch(typed func(string) bool, given storageEditFlags) *apiv1.S3Patch {
	if !slices.ContainsFunc([]string{"s3-region", "s3-profile", "remove-s3-profile"}, typed) {
		return nil
	}

	s3 := apiv1.S3Patch{}
	if typed("s3-region") {
		s3.Region = wire.Of(given.s3Region)
	}
	switch {
	case typed("s3-profile"):
		s3.Profile = wire.Of(given.profile)
	case typed("remove-s3-profile"):
		s3.Profile = wire.Null[string]()
	}
	return &s3
}

// gcsPatch is the GCS settings patch, or nil when no GCS settings flag was given.
func gcsPatch(typed func(string) bool, given storageEditFlags) *apiv1.GCSPatch {
	if !slices.ContainsFunc([]string{"gcs-location", "gcs-location-type", "gcs-data-location", "remove-gcs-location"}, typed) {
		return nil
	}

	gcs := apiv1.GCSPatch{}
	if typed("remove-gcs-location") {
		gcs.Location = wire.Null[string]()
		gcs.LocationType = wire.Null[string]()
		gcs.DataLocations = wire.Null[[]string]()
	}
	if typed("gcs-location") {
		gcs.Location = wire.Of(given.location)
	}
	if typed("gcs-location-type") {
		gcs.LocationType = wire.Of(given.locationType)
	}
	if typed("gcs-data-location") {
		gcs.DataLocations = wire.Of(given.dataLocations)
	}
	return &gcs
}

// azurePatch is the Azure settings patch, or nil when no flag of them was given.
func azurePatch(typed func(string) bool, given storageEditFlags) *apiv1.AzureBlobPatch {
	if !slices.ContainsFunc([]string{"azure-region", "azure-account-kind", "azure-redundancy", "remove-azure-pricing"}, typed) {
		return nil
	}

	azure := apiv1.AzureBlobPatch{}
	if typed("remove-azure-pricing") {
		azure.Region = wire.Null[string]()
		azure.AccountKind = wire.Null[string]()
		azure.Redundancy = wire.Null[string]()
	}
	if typed("azure-region") {
		azure.Region = wire.Of(given.azureRegion)
	}
	if typed("azure-account-kind") {
		azure.AccountKind = wire.Of(given.accountKind)
	}
	if typed("azure-redundancy") {
		azure.Redundancy = wire.Of(given.redundancy)
	}
	return &azure
}
