// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// addTyped is what was typed to storage add, by a flag's long name: its
// values in the order typed, and none for a boolean flag. A flag not typed
// has no entry.
type addTyped map[string][]string

// conflictFlags are the flags of storage add that set the member a
// STORAGE_CONFLICT names in details.field; live_listing and settings.path_style
// are each set by one of two, and a key of tags by --tag.
var conflictFlags = map[string]string{
	"inventory_retention": "inventory-retention",
	"slug":                "slug",
	"description":         "description",
	"cloud_account_id":    "cloud-account",
	"anonymous":           "anonymous",
}

// providerSettingsFlags maps a request's selected provider and field to
// the CLI flag that supplies it. Both S3 and Azure have settings.region.
var providerSettingsFlags = map[apiv1.StorageProtocol]map[string]string{
	apiv1.StorageProtocolS3: {
		"settings.region":       "s3-region",
		"settings.profile":      "s3-profile",
		"settings.endpoint_url": "endpoint-url",
	},
	apiv1.StorageProtocolGcs: {
		"settings.location":       "gcs-location",
		"settings.location_type":  "gcs-location-type",
		"settings.data_locations": "gcs-data-location",
	},
	apiv1.StorageProtocolAzureBlob: {
		"settings.region":       "azure-region",
		"settings.account_kind": "azure-account-kind",
		"settings.redundancy":   "azure-redundancy",
	},
}

// The provider settings a patch takes only together (GCSPatch,
// AzureBlobPatch), in the order their step prints them.
var (
	gcsGroup   = []string{"gcs-location", "gcs-location-type", "gcs-data-location"}
	azureGroup = []string{"azure-region", "azure-account-kind", "azure-redundancy"}
)

// typedToAdd is what of storage add's flags was typed.
func typedToAdd(command *cobra.Command, given storageAddFlags) addTyped {
	values := map[string][]string{
		"slug":                {given.slug},
		"inventory-retention": {given.retention},
		"description":         {given.description},
		"tag":                 given.tags,
		"live-listing":        nil,
		"no-live-listing":     nil,
		"anonymous":           nil,
		"cloud-account":       {given.cloudAccount},
		"s3-region":           {given.s3Region},
		"s3-profile":          {given.profile},
		"no-s3-path-style":    nil,
		"s3-path-style":       nil,
		"gcs-location":        {given.location},
		"gcs-location-type":   {given.locationType},
		"gcs-data-location":   given.dataLocations,
		"azure-region":        {given.azureRegion},
		"azure-account-kind":  {given.accountKind},
		"azure-redundancy":    {given.redundancy},
	}

	typed := addTyped{}
	for name, value := range values {
		if command.Flags().Changed(name) {
			typed[name] = value
		}
	}

	return typed
}

// explainConflict prints storage add's STORAGE_CONFLICT with the step its
// field calls for (cli.yaml, *Errors*, STORAGE_CONFLICT). The one read it
// may make, of the Bucket recorded, is for a GCS location typed with a
// type other than dual-region. A field it does not know is printed as the
// operation answered it.
func (s *session) explainConflict(ctx context.Context, err error, typed addTyped) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	details := failureDetails(failure.Details())
	field := details.text("field")

	recorded := dataLocationsNone
	if readsRecordedBucket(s.storageProvider, field, typed) {
		recorded = s.recordedDataLocations(ctx, details.text("storage_id"))
	}

	text, known := conflictText(s.app.host, s.detailsLabel(ctx, details), s.storageProvider, field, typed, recorded)
	if !known {
		return err
	}

	return explained(failure, text)
}

// dataLocations is what storage add knows of the two data locations of
// the GCS Bucket recorded when it explains a conflict.
type dataLocations int

const (
	// dataLocationsNone: none are recorded, or the Bucket was not read.
	dataLocationsNone dataLocations = iota
	// dataLocationsTwo: the read found the two recorded.
	dataLocationsTwo
	// dataLocationsUnknown: the read was not answered with the Bucket.
	dataLocationsUnknown
)

// recordedDataLocations reads the Bucket recorded as storageID and says
// whether it has two data locations, or that the read did not tell.
func (s *session) recordedDataLocations(ctx context.Context, storageID string) dataLocations {
	storage, err := s.getStorage(ctx, storageID)
	if err != nil {
		return dataLocationsUnknown
	}

	gcs := readStorageSettings(*storage).gcs
	switch {
	case gcs == nil:
		return dataLocationsUnknown
	case gcs.DataLocations != nil:
		return dataLocationsTwo
	default:
		return dataLocationsNone
	}
}

// readsRecordedBucket says whether the step for field needs to know if the
// Bucket recorded has two data locations: the field is a GCS setting and
// the --gcs-location-type typed is not dual-region. With no --gcs-location-type
// typed, the type recorded stays, and the group's step runs as printed.
func readsRecordedBucket(provider apiv1.StorageProtocol, field string, typed addTyped) bool {
	locationType, typedType := typed["gcs-location-type"]

	return !lookupConflict(provider, field, typed) && provider == apiv1.StorageProtocolGcs && providerSettingsFlags[provider][field] != "" && typedType && locationType[0] != "dual-region"
}

// lookupConflict reports whether the lookup could supply the conflicting field.
func lookupConflict(provider apiv1.StorageProtocol, field string, typed addTyped) bool {
	_, lookup := typed["lookup-location"]
	return lookup && (provider == apiv1.StorageProtocolS3 && field == "settings.region" ||
		provider == apiv1.StorageProtocolGcs && providerSettingsFlags[provider][field] != "")
}

// conflictText is the sentence and step of storage add's STORAGE_CONFLICT
// on field, for the storage slug recorded, given what was typed and what
// is known of the Bucket's data locations. known is false for a field
// storage add has no flag for.
func conflictText(h host, slug string, provider apiv1.StorageProtocol, field string, typed addTyped, recorded dataLocations) (text failureText, known bool) {
	flag, tagKey, known := conflictFlag(provider, field, typed)
	if !known {
		return failureText{}, false
	}
	named := "--" + flag
	if tagKey != "" {
		named += " " + tagKey
	}
	text.sentence = slug + " is recorded already, and its " + named + " is not the one given"

	switch {
	case lookupConflict(provider, field, typed):
		text.sentence = slug + " is recorded already, and its " + named + " is not the one this add would record"
		text.steps = []step{{"to compare", h.commandLine(programName+" storage show", slug)}}
	case field == "settings.path_style":
		text.steps = []step{{
			"path style is fixed when a Bucket is added",
			"leave out " + named + " to keep " + printable(slug) + " as it is",
		}}
	case provider == apiv1.StorageProtocolGcs && strings.HasPrefix(field, "settings.") && recorded == dataLocationsTwo:
		text.steps = []step{{
			printable(slug) + " is recorded with two data locations, which only a dual-region has",
			"forget its location first (--remove-gcs-location), then state the new one",
		}}
	case provider == apiv1.StorageProtocolGcs && strings.HasPrefix(field, "settings.") && recorded == dataLocationsUnknown:
		text.steps = []step{{
			printable(slug) + " could not be read again",
			"if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one",
		}}
	case provider == apiv1.StorageProtocolGcs && strings.HasPrefix(field, "settings."):
		text.steps = changeStep(h, slug, groupWords(gcsGroup, typed))
	case provider == apiv1.StorageProtocolAzureBlob && strings.HasPrefix(field, "settings."):
		text.steps = changeStep(h, slug, groupWords(azureGroup, typed))
	default:
		text.steps = changeStep(h, slug, flagWords(flag, tagKey, typed))
	}

	return text, true
}

// conflictFlag is the long name of the flag that sets field, and for a
// key of tags the key. Of --live-listing and --no-live-listing, and of
// --s3-path-style and --no-s3-path-style, it is the one typed.
func conflictFlag(provider apiv1.StorageProtocol, field string, typed addTyped) (flag, tagKey string, known bool) {
	if key, isTag := strings.CutPrefix(field, "tags."); isTag {
		return "tag", key, true
	}
	if field == "live_listing" {
		if _, off := typed["no-live-listing"]; off {
			return "no-live-listing", "", true
		}
		return "live-listing", "", true
	}
	if provider == apiv1.StorageProtocolS3 && field == "settings.path_style" {
		if _, off := typed["no-s3-path-style"]; off {
			return "no-s3-path-style", "", true
		}
		return "s3-path-style", "", true
	}

	flag = conflictFlags[field]
	if flag == "" && field != "settings.endpoint_url" {
		flag = providerSettingsFlags[provider][field]
	}
	return flag, "", flag != ""
}

// flagWords are the words of one flag as it was typed: of --tag, the last
// pair typed whose key is tagKey. A flag not typed has none.
func flagWords(flag, tagKey string, typed addTyped) []string {
	values, given := typed[flag]
	switch {
	case !given:
		return nil
	case tagKey != "":
		pair := ""
		for _, value := range values {
			if key, _, _ := parseKeyValue(value); key == tagKey {
				pair = value
			}
		}
		if pair == "" {
			return nil
		}
		return []string{"--tag", pair}
	case len(values) == 0:
		return []string{"--" + flag}
	default:
		return []string{"--" + flag, values[len(values)-1]}
	}
}

// groupWords are the words of every flag of group that was typed, in the
// group's order, each value of a repeated flag in the order typed.
func groupWords(group []string, typed addTyped) []string {
	var words []string
	for _, flag := range group {
		for _, value := range typed[flag] {
			words = append(words, "--"+flag, value)
		}
	}

	return words
}

// changeStep is the step that runs storage edit with words, or none when
// nothing of the field was typed.
func changeStep(h host, slug string, words []string) []step {
	if len(words) == 0 {
		return nil
	}

	return []step{{"to change it", h.commandLine(programName+" storage edit", append([]string{slug}, words...)...)}}
}

// explainMove prints storage edit's STORAGE_CONFLICT, a move to where
// another Filesystem is recorded: "STORAGE is recorded at that path",
// STORAGE the other's label. Any other field is printed as the operation
// answered it.
func (s *session) explainMove(ctx context.Context, err error) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	details := failureDetails(failure.Details())
	if details.text("field") != "settings.path" {
		return err
	}

	return explained(failure, failureText{sentence: s.detailsLabel(ctx, details) + " is recorded at that path"})
}
