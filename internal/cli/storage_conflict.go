// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// addTyped is what was typed to storage add, by a flag's long name: its
// values in the order typed, and none for a boolean flag. A flag not typed
// has no entry.
type addTyped map[string][]string

// conflictFlags are the flags of storage add that set the member a
// STORAGE_CONFLICT names in details.field; live_listing is set by
// one of two, a key of tags by --tag, and an option or a pricing setting by its
// settingFlag.
var conflictFlags = map[string]string{
	"inventory_retention": "inventory-retention",
	"slug":                "slug",
	"description":         "description",
	"cloud_account_id":    "cloud-account",
	"anonymous":           "anonymous",
}

// The pricing settings a patch takes only together (PricingSettings), in the
// order their step prints them.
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
		"attr":                given.attributes,
		"attr-json":           given.attrJSON,
		"live-listing":        nil,
		"no-live-listing":     nil,
		"anonymous":           nil,
		"cloud-account":       {given.cloudAccount},
		"gcs-location":        {given.pricing.location},
		"gcs-location-type":   {given.pricing.locationType},
		"gcs-data-location":   given.pricing.dataLocations,
		"azure-region":        {given.pricing.azureRegion},
		"azure-account-kind":  {given.pricing.accountKind},
		"azure-redundancy":    {given.pricing.redundancy},
	}

	for _, name := range optionFlagNames(false) {
		values[name] = nil
		if value, takes := given.options.values[name]; takes {
			values[name] = []string{*value}
		}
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
	if readsRecordedBucket(s.storageProtocol, field, typed) {
		recorded = s.recordedDataLocations(ctx, details.text("storage_id"))
	}

	text, known := conflictText(s.app.host, s.detailsLabel(ctx, details), s.storageProtocol, field, typed, recorded)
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
	recorded, err := s.getStorage(ctx, storageID)
	switch {
	case err != nil || !isProtocol(*recorded, storage.BucketProviderGCS):
		return dataLocationsUnknown
	case recorded.PricingSettings != nil && recorded.PricingSettings.DataLocations != nil:
		return dataLocationsTwo
	default:
		return dataLocationsNone
	}
}

// readsRecordedBucket says whether the step for field needs to know if the
// Bucket recorded has two data locations: the field is a GCS setting and
// the --gcs-location-type typed is not dual-region. With no --gcs-location-type
// typed, the type recorded stays, and the group's step runs as printed.
func readsRecordedBucket(protocol, field string, typed addTyped) bool {
	locationType, typedType := typed["gcs-location-type"]

	return !lookupConflict(protocol, field, typed) && slices.Contains(gcsGroup, settingFlag(protocol, field)) && typedType && locationType[0] != "dual-region"
}

// lookupConflict reports whether the lookup could supply the conflicting field.
func lookupConflict(protocol, field string, typed addTyped) bool {
	_, lookup := typed["lookup-location"]
	return lookup && (field == "options.region" || slices.Contains(gcsGroup, settingFlag(protocol, field)))
}

// conflictText is the sentence and step of storage add's STORAGE_CONFLICT
// on field, for the storage slug recorded, given what was typed and what
// is known of the Bucket's data locations. known is false for a field
// storage add has no flag for.
func conflictText(h host, slug string, protocol, field string, typed addTyped, recorded dataLocations) (text failureText, known bool) {
	flag, tagKey, known := conflictFlag(protocol, field, typed)
	if !known {
		return failureText{}, false
	}
	named := "--" + flag
	if tagKey != "" {
		named += " " + tagKey
	}
	text.sentence = slug + " is recorded already, and its " + named + " is not the one given"

	switch {
	case lookupConflict(protocol, field, typed):
		text.sentence = slug + " is recorded already, and its " + named + " is not the one this add would record"
		text.steps = []step{{"to compare", h.commandLine(programName+" storage show", slug)}}
	case slices.Contains(gcsGroup, flag) && recorded == dataLocationsTwo:
		text.steps = []step{{
			printable(slug) + " is recorded with two data locations, which only a dual-region has",
			"forget its location first (--remove-gcs-location), then state the new one",
		}}
	case slices.Contains(gcsGroup, flag) && recorded == dataLocationsUnknown:
		text.steps = []step{{
			printable(slug) + " could not be read again",
			"if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one",
		}}
	case slices.Contains(gcsGroup, flag):
		text.steps = changeStep(h, slug, groupWords(gcsGroup, typed))
	case slices.Contains(azureGroup, flag):
		text.steps = changeStep(h, slug, groupWords(azureGroup, typed))
	default:
		text.steps = changeStep(h, slug, flagWords(flag, tagKey, typed))
	}

	return text, true
}

// conflictFlag is the long name of the flag that sets field, and for a
// key of tags or attributes the key. Of a flag and its --no- form it is the one typed.
func conflictFlag(protocol, field string, typed addTyped) (flag, tagKey string, known bool) {
	if key, isTag := strings.CutPrefix(field, "tags."); isTag {
		return "tag", key, true
	}
	if key, isAttr := strings.CutPrefix(field, "attributes."); isAttr {
		for _, pair := range typed["attr-json"] {
			if k, _, _ := parseKeyValue(pair); k == key {
				return "attr-json", key, true
			}
		}
		return "attr", key, true
	}
	if field == "live_listing" {
		if _, off := typed["no-live-listing"]; off {
			return "no-live-listing", "", true
		}
		return "live-listing", "", true
	}

	flag = conflictFlags[field]
	if flag == "" {
		flag = settingFlag(protocol, field)
	}
	if _, off := typed["no-"+flag]; off {
		flag = "no-" + flag
	}
	return flag, "", flag != ""
}

// flagWords are the words of one flag as it was typed: of --tag or --attr-json,
// the last pair typed whose key is tagKey; of --attr, every pair typed whose key
// is tagKey so repeated string-set flags stay intact. A flag not typed has none.
func flagWords(flag, tagKey string, typed addTyped) []string {
	values, given := typed[flag]
	switch {
	case !given:
		return nil
	case tagKey != "" && flag == "attr":
		var words []string
		for _, value := range values {
			if key, _, _ := parseKeyValue(value); key == tagKey {
				words = append(words, "--attr", value)
			}
		}
		return words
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
		return []string{"--" + flag, pair}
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
	if details.text("field") != "filesystem.path" {
		return err
	}

	return explained(failure, failureText{sentence: s.detailsLabel(ctx, details) + " is recorded at that path"})
}
