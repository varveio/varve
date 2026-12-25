// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// Listing is the one document a listing child reads on its standard input:
// the fields of swath's command.ListOptions that varve uses, or, with
// Resume, the run in Output to carry on. Output and Report are names in the
// folder the child is anchored to; Workspace.StartInventory sets both.
type Listing struct {
	Source         string `json:"source,omitempty"`
	Output         string `json:"output"`
	Report         string `json:"report"`
	Resume         bool   `json:"resume,omitempty"`
	Anonymous      bool   `json:"anonymous,omitempty"`
	FilesystemRoot bool   `json:"filesystem_root,omitempty"`
	OneFileSystem  bool   `json:"one_file_system,omitempty"`
	EndpointURL    string `json:"endpoint_url,omitempty"`
	S3Region       string `json:"s3_region,omitempty"`
	S3Profile      string `json:"s3_profile,omitempty"`
	S3PathStyle    *bool  `json:"s3_path_style,omitempty"`
	S3FIPS         *bool  `json:"s3_fips,omitempty"`
	S3DualStack    *bool  `json:"s3_dualstack,omitempty"`
	AzureRefuseHNS bool   `json:"azure_refuse_hns,omitempty"`
}

// FilesystemListing lists the whole local tree at root. The listing stays
// on root's filesystem: it keeps a mount point's row and does not walk into
// another device, as a refresh of the Filesystem does.
func FilesystemListing(root string) Listing {
	return Listing{Source: root, FilesystemRoot: true, OneFileSystem: true}
}

// BucketListing lists the whole bucket as swathsource opens it live: an S3
// Bucket's stored region, endpoint and addressing, with FIPS and dual-stack
// routing off whatever the environment says, and for GCS the emulator
// gcsEmulatorHost (STORAGE_EMULATOR_HOST's value) names, reached without
// credentials. anonymous lists without credentials. profile, the S3
// Bucket's AWS profile ("" for none), is read unless the listing is
// anonymous.
func BucketListing(bucket storage.BucketRefreshBinding, gcsEmulatorHost string, anonymous bool, profile string) (Listing, error) {
	var listing Listing
	switch bucket.Provider {
	case storage.BucketProviderS3:
		if bucket.Region == nil || bucket.UsePathStyle == nil {
			return Listing{}, errors.New("S3 Bucket without region or path style")
		}

		off := false
		pathStyle := *bucket.UsePathStyle
		listing = Listing{Source: "s3://" + bucket.Name, S3Region: *bucket.Region, S3PathStyle: &pathStyle, S3FIPS: &off, S3DualStack: &off}
		if bucket.EndpointURL != nil {
			listing.EndpointURL = *bucket.EndpointURL
		}
		if !anonymous {
			listing.S3Profile = profile
		}
	case storage.BucketProviderGCS:
		listing = Listing{Source: "gs://" + bucket.Name}
		if endpoint := swathsource.GCSEmulatorEndpoint(gcsEmulatorHost); endpoint != "" {
			listing.EndpointURL = endpoint
			anonymous = true
		}
	default:
		return Listing{}, fmt.Errorf("unsupported Bucket provider %q", bucket.Provider)
	}

	listing.Anonymous = anonymous
	return listing, nil
}

// AzureListing lists the whole Azure container name of storageAccount.
// swath reads it with the credentials of the server's environment
// (AZURE_STORAGE_SAS_TOKEN, else AZURE_STORAGE_KEY, else Entra ID), or with
// none when anonymous; varve passes none of its own. swath refuses the
// container when its storage account has a hierarchical namespace, or
// one it cannot tell, before it lists anything.
func AzureListing(storageAccount, name string, anonymous bool) Listing {
	return Listing{Source: "az://" + storageAccount + "/" + name, Anonymous: anonymous, AzureRefuseHNS: true}
}

// ResumeListing carries on the run in the inventory's folder. anonymous is
// given again, as the run's journal also records it, so that the resume
// lists in the inventory's recorded mode.
func ResumeListing(anonymous bool) Listing {
	return Listing{Resume: true, Anonymous: anonymous}
}

// ReadListing reads the one Listing document of input, refusing a member
// it does not know, anything after the document, and a document that names
// no output or report, or a source and a resume together or neither.
func ReadListing(input io.Reader) (Listing, error) {
	content, err := io.ReadAll(input)
	if err != nil {
		return Listing{}, fmt.Errorf("read the listing document: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var listing Listing
	if err := decoder.Decode(&listing); err != nil {
		return Listing{}, fmt.Errorf("read the listing document: %w", err)
	}
	if decoder.More() {
		return Listing{}, errors.New("read the listing document: more than one document")
	}

	switch {
	case listing.Output == "" || listing.Report == "":
		return Listing{}, errors.New("the listing document names no output or no report")
	case listing.Resume == (listing.Source != ""):
		return Listing{}, errors.New("the listing document names a source or a resume, not both or neither")
	}
	return listing, nil
}

// options is the listing as swath's ListOptions, writing swath's output and
// log to log and handing its progress to progress.
func (listing Listing) options(log io.Writer, progress func(swath.ListProgress)) swath.ListOptions {
	return swath.ListOptions{
		Source:        listing.Source,
		Connection:    listing.connection(),
		Stdout:        log,
		Stderr:        log,
		Progress:      progress,
		Output:        listing.Output,
		Report:        listing.Report,
		OneFileSystem: listing.OneFileSystem,
	}
}

// connection is how the listing reaches the object store its Source names, or
// nil for a source that is not an s3://, gs:// or az:// address. An unset
// S3PathStyle, S3FIPS or S3DualStack is off.
func (listing Listing) connection() *source.Options {
	options := source.Options{Endpoint: listing.EndpointURL, Anonymous: listing.Anonymous}
	switch scheme, _, _ := strings.Cut(listing.Source, "://"); scheme {
	case "s3":
		options.S3 = source.S3Options{
			Region:    listing.S3Region,
			Profile:   listing.S3Profile,
			PathStyle: isSet(listing.S3PathStyle),
			FIPS:      isSet(listing.S3FIPS),
			DualStack: isSet(listing.S3DualStack),
		}
	case "gs":
	case "az":
		options.Azure.RefuseHNS = listing.AzureRefuseHNS
	default:
		return nil
	}
	return &options
}

func isSet(flag *bool) bool {
	return flag != nil && *flag
}
