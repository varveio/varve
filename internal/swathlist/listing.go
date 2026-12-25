// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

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
	FilesystemRoot bool   `json:"filesystem_root,omitempty"`
	OneFileSystem  bool   `json:"one_file_system,omitempty"`

	// Connection is how a Bucket's listing reaches its store, as
	// source.Open takes it. It is nil for a Filesystem and a resume.
	Connection *source.Options `json:"connection,omitempty"`

	// ResumeAnonymous resumes the run without credentials.
	ResumeAnonymous bool `json:"resume_anonymous,omitempty"`
}

// FilesystemListing lists the whole local tree at root. The listing stays
// on root's filesystem: it keeps a mount point's row and does not walk into
// another device, as a refresh of the Filesystem does.
func FilesystemListing(root string) Listing {
	return Listing{Source: root, FilesystemRoot: true, OneFileSystem: true}
}

// BucketListing lists the whole bucket through the address and options
// swathsource opens it live by (swathsource.BucketSource), a GCS Bucket at the
// emulator gcsEmulatorHost (STORAGE_EMULATOR_HOST's value) names, which
// takes no credentials. anonymous alone says whether to list without
// credentials: an inventory is listed in the mode it records, and the Bucket's
// can have changed since.
func BucketListing(bucket storage.BucketRefreshBinding, gcsEmulatorHost string, anonymous bool) (Listing, error) {
	record := bucket.Record()
	record.Anonymous = false
	address, options, err := swathsource.BucketSource(record, anonymous, gcsEmulatorHost)
	if err != nil {
		return Listing{}, err
	}
	return Listing{Source: address, Connection: &options}, nil
}

// ResumeListing carries on the run in the inventory's folder. anonymous is
// given again, as the run's journal also records it, so that the resume
// lists in the inventory's recorded mode.
func ResumeListing(anonymous bool) Listing {
	return Listing{Resume: true, ResumeAnonymous: anonymous}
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
		Connection:    listing.Connection,
		Stdout:        log,
		Stderr:        log,
		Progress:      progress,
		Output:        listing.Output,
		Report:        listing.Report,
		OneFileSystem: listing.OneFileSystem,
	}
}
