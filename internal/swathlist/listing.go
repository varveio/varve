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

// HDFSNameNodesVariable is the fallback environment variable on the reading
// host that supplies comma-separated WebHDFS NameNode HTTP(S) origins when no
// nameservice-specific variable (HDFSNameNodesEnvKey) is set.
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

// HDFSNameNodesEnvKey returns the nameservice-specific environment variable
// name (VARVE_HDFS_NAMENODES_<UPPER_ALNUM_NS>) read on the listing host.
func HDFSNameNodesEnvKey(nameservice string) string {
	var b strings.Builder
	b.Grow(len(HDFSNameNodesVariable) + 1 + len(nameservice))
	b.WriteString(HDFSNameNodesVariable)
	b.WriteByte('_')
	for i := 0; i < len(nameservice); i++ {
		c := nameservice[i]
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - 'a' + 'A')
		case (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// ResolveHDFSNameNodes reads reader-local WebHDFS NameNode URLs for
// nameservice from lookup, checking HDFSNameNodesEnvKey(nameservice) first
// and falling back to HDFSNameNodesVariable. It returns a helpful error when
// neither variable is set or when any comma-separated origin is empty.
func ResolveHDFSNameNodes(nameservice string, lookup func(string) (string, bool)) ([]string, error) {
	specific := HDFSNameNodesEnvKey(nameservice)
	var raw string
	var chosen string
	if value, ok := lookup(specific); ok && strings.TrimSpace(value) != "" {
		raw, chosen = value, specific
	} else if value, ok := lookup(HDFSNameNodesVariable); ok && strings.TrimSpace(value) != "" {
		raw, chosen = value, HDFSNameNodesVariable
	} else {
		return nil, fmt.Errorf("HDFS NameNode URLs are not configured for %q: set %s or %s on the reading host", nameservice, specific, HDFSNameNodesVariable)
	}

	parts := strings.Split(raw, ",")
	urls := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			return nil, fmt.Errorf("%s contains an empty NameNode URL", chosen)
		}
		urls = append(urls, trimmed)
	}
	return urls, nil
}

// HDFSListing builds a Listing for the HDFS nameservice at uri ("hdfs://<ns>")
// using reader-local NameNode HTTP(S) origins validated by Swath's hdfs
// protocol option decoder.
func HDFSListing(uri string, nameNodes []string) (Listing, error) {
	if len(nameNodes) == 0 {
		return Listing{}, errors.New("HDFS listing requires at least one NameNode URL")
	}
	options, err := source.DecodeOptionValues("hdfs", map[string][]string{"namenode": nameNodes})
	if err != nil {
		return Listing{}, fmt.Errorf("invalid HDFS NameNode configuration: %w", err)
	}
	return Listing{Source: uri, Connection: &options}, nil
}

// RemoteFilesystemListing builds a Listing for a listable remote Filesystem
// binding using reader-local configuration looked up through lookup.
func RemoteFilesystemListing(remote storage.RemoteFilesystemBinding, lookup func(string) (string, bool)) (Listing, error) {
	protocol, known := storage.RemoteFilesystemProtocolNamed(remote.Protocol)
	if !known || !protocol.Capabilities.List {
		return Listing{}, fmt.Errorf("remote filesystem protocol %q is not listable", remote.Protocol)
	}
	if remote.Protocol == "hdfs" {
		nameservice := strings.TrimPrefix(remote.URI, protocol.Scheme+"://")
		nameNodes, err := ResolveHDFSNameNodes(nameservice, lookup)
		if err != nil {
			return Listing{}, err
		}
		return HDFSListing(remote.URI, nameNodes)
	}
	options, err := source.DecodeOptionValues(protocol.Scheme, nil)
	if err != nil {
		return Listing{}, err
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
