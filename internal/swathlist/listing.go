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
)

// HDFSNameNodesVariable is the environment variable on the listing host that
// supplies WebHDFS NameNode HTTP(S) origins for hdfs:// Filesystems: either
// comma-separated URLs or a JSON object mapping exact nameservice names to
// one URL string or an array of URL strings.
const HDFSNameNodesVariable = "VARVE_HDFS_NAMENODES"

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

	// Connection is how a Bucket's or remote Filesystem's listing reaches its
	// store, as source.Open takes it. It is nil for a local Filesystem and a
	// resume.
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

// BucketListing lists the whole bucket as storage.BucketRecord.Source opens
// it, with gcsEmulatorHost as the emulator. anonymous alone says whether to
// list without credentials: an inventory is listed in the mode it records, and
// the Bucket's can have changed since.
func BucketListing(bucket storage.BucketRefreshBinding, gcsEmulatorHost string, anonymous bool) (Listing, error) {
	record := bucket.Record()
	record.Anonymous = false
	address, options, err := record.Source(anonymous, gcsEmulatorHost)
	if err != nil {
		return Listing{}, err
	}
	return Listing{Source: address, Connection: &options}, nil
}

// resolveHDFSNameNodes reads reader-local WebHDFS NameNode URLs for
// nameservice from HDFSNameNodesVariable via lookup. When the trimmed value
// begins with '{', it is parsed as a JSON object mapping exact nameservice
// names to a single URL string or an array of URL strings; otherwise it is
// parsed as comma-separated HTTP(S) origins.
func resolveHDFSNameNodes(nameservice string, lookup func(string) (string, bool)) ([]string, error) {
	raw, ok := lookup(HDFSNameNodesVariable)
	trimmed := strings.TrimSpace(raw)
	if !ok || trimmed == "" {
		return nil, fmt.Errorf("HDFS NameNode URLs are not configured for %q: set %s on the reading host", nameservice, HDFSNameNodesVariable)
	}

	if strings.HasPrefix(trimmed, "{") {
		return parseHDFSNameNodeMap(nameservice, trimmed)
	}

	parts := strings.Split(trimmed, ",")
	urls := make([]string, 0, len(parts))
	for _, part := range parts {
		origin := strings.TrimSpace(part)
		if origin == "" {
			return nil, fmt.Errorf("%s contains an empty NameNode URL", HDFSNameNodesVariable)
		}
		urls = append(urls, origin)
	}
	return urls, nil
}

func parseHDFSNameNodeMap(nameservice, raw string) ([]string, error) {
	var byCluster map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &byCluster); err != nil {
		return nil, fmt.Errorf("%s is not a valid JSON object: %w", HDFSNameNodesVariable, err)
	}
	entry, ok := byCluster[nameservice]
	if !ok {
		return nil, fmt.Errorf("%s has no entry for HDFS nameservice %q", HDFSNameNodesVariable, nameservice)
	}

	var single string
	if err := json.Unmarshal(entry, &single); err == nil {
		origin := strings.TrimSpace(single)
		if origin == "" {
			return nil, fmt.Errorf("%s[%q] contains an empty NameNode URL", HDFSNameNodesVariable, nameservice)
		}
		return []string{origin}, nil
	}

	var many []string
	if err := json.Unmarshal(entry, &many); err != nil {
		return nil, fmt.Errorf("%s[%q] must be a URL string or an array of URL strings", HDFSNameNodesVariable, nameservice)
	}
	if len(many) == 0 {
		return nil, fmt.Errorf("%s[%q] must contain at least one NameNode URL", HDFSNameNodesVariable, nameservice)
	}
	urls := make([]string, 0, len(many))
	for _, item := range many {
		origin := strings.TrimSpace(item)
		if origin == "" {
			return nil, fmt.Errorf("%s[%q] contains an empty NameNode URL", HDFSNameNodesVariable, nameservice)
		}
		urls = append(urls, origin)
	}
	return urls, nil
}

// RemoteFilesystemListing builds a Listing for a listable remote Filesystem
// binding, preserving its persisted protocol options and injecting any
// reader-local configuration looked up through lookup.
func RemoteFilesystemListing(remote storage.RemoteFilesystemBinding, lookup func(string) (string, bool)) (Listing, error) {
	protocol, known := storage.TreeProtocolNamed(remote.Protocol)
	if !known || !protocol.Capabilities.List {
		return Listing{}, fmt.Errorf("remote filesystem protocol %q is not listable", remote.Protocol)
	}

	values := make(map[string][]string, len(remote.Options)+1)
	for key, value := range remote.Options {
		values[key] = []string{value}
	}
	if remote.Protocol == "hdfs" {
		nameservice := strings.TrimPrefix(remote.URI, protocol.Scheme+"://")
		nameNodes, err := resolveHDFSNameNodes(nameservice, lookup)
		if err != nil {
			return Listing{}, err
		}
		values["namenode"] = nameNodes
	}

	options, err := source.DecodeOptionValues(protocol.Scheme, values)
	if err != nil {
		return Listing{}, fmt.Errorf("invalid %s configuration: %w", protocol.Label, err)
	}
	return Listing{Source: remote.URI, Connection: &options}, nil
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
