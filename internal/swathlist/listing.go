// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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

// SettingError is a listing that cannot be started because an environment
// variable of the listing host is unset or cannot be read.
type SettingError struct {
	Variable string
	Err      error
}

func (e *SettingError) Error() string { return e.Err.Error() }

func (e *SettingError) Unwrap() error { return e.Err }

// ReportConversion describes a server-side provider report conversion run by
// the listing child via swath.Import.
type ReportConversion struct {
	Format  string            `json:"format"`
	Source  string            `json:"source"`
	Options map[string]string `json:"options,omitempty"`
}

// Listing is the one document a listing child reads on its standard input:
// the fields of swath's command.ListOptions that varve uses, a Resume of the
// run in Output, or a Conversion run through swath.Import. Output and Report
// are names in the folder the child is anchored to; Workspace.StartInventory
// sets both.
type Listing struct {
	Source         string `json:"source,omitempty"`
	Output         string `json:"output"`
	Report         string `json:"report"`
	Resume         bool   `json:"resume,omitempty"`
	FilesystemRoot bool   `json:"filesystem_root,omitempty"`
	OneFileSystem  bool   `json:"one_file_system,omitempty"`

	// Connection is how a Bucket's or remote Filesystem's listing reaches its
	// store, as source.Open takes it. It is nil for a local Filesystem, a
	// resume, and a report conversion.
	Connection *source.Options `json:"connection,omitempty"`

	// Conversion, when non-nil, converts a remote provider report into Output
	// via swath.Import under fail-closed policy instead of running swath.List.
	Conversion *ReportConversion `json:"conversion,omitempty"`

	// ResumeAnonymous resumes the run without credentials.
	ResumeAnonymous bool `json:"resume_anonymous,omitempty"`
}

// ReportConversionListing builds a Listing document that converts a remote
// provider report into the inventory's output folder.
func ReportConversionListing(format, sourceURI string, options map[string]string) Listing {
	return Listing{
		Conversion: &ReportConversion{
			Format:  format,
			Source:  sourceURI,
			Options: maps.Clone(options),
		},
	}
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
// begins with '{', it is parsed as a JSON object mapping nameservice names,
// in any letter case, to a single URL string or an array of URL strings; otherwise it is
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
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid JSON object: %w", HDFSNameNodesVariable, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("%s is not a valid JSON object", HDFSNameNodesVariable)
	}

	byCluster := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%s is not a valid JSON object: %w", HDFSNameNodesVariable, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%s is not a valid JSON object", HDFSNameNodesVariable)
		}
		// The record holds a nameservice in lowercase (storage.CanonicalRemoteURI).
		name := strings.ToLower(key)
		if _, dup := byCluster[name]; dup {
			return nil, fmt.Errorf("%s contains duplicate key %q", HDFSNameNodesVariable, key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("%s is not a valid JSON object: %w", HDFSNameNodesVariable, err)
		}
		byCluster[name] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid JSON object: %w", HDFSNameNodesVariable, err)
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, fmt.Errorf("%s is not a valid JSON object", HDFSNameNodesVariable)
	}
	if trailing, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s has unexpected trailing content %v", HDFSNameNodesVariable, trailing)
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
// binding, validating that its URI matches its declared protocol and that
// persisted options stay within request-settable protocol options (never
// ClassLocal options) before injecting reader-local configuration from lookup.
// NameNodes that lookup does not give, or that Swath refuses, are a SettingError.
func RemoteFilesystemListing(remote storage.RemoteFilesystemBinding, lookup func(string) (string, bool)) (Listing, error) {
	protocol, known := storage.TreeProtocolNamed(remote.Protocol)
	if !known || !protocol.Capabilities.List {
		return Listing{}, fmt.Errorf("remote filesystem protocol %q is not listable", remote.Protocol)
	}

	parsed, err := storage.ParseRemoteFilesystemURI(remote.URI)
	if err != nil || parsed.Protocol.Name != protocol.Name || parsed.URI != remote.URI {
		return Listing{}, fmt.Errorf("remote filesystem URI %q does not match protocol %s", remote.URI, protocol.Name)
	}

	values := make(map[string][]string, len(remote.Options)+1)
	for key, value := range remote.Options {
		if _, allowed := protocol.Option(key); !allowed {
			return Listing{}, fmt.Errorf("remote filesystem option %q is not allowed for %s", key, protocol.Name)
		}
		values[key] = []string{value}
	}
	if remote.Protocol == "hdfs" {
		nameservice := strings.TrimPrefix(parsed.URI, protocol.Scheme+"://")
		nameNodes, err := resolveHDFSNameNodes(nameservice, lookup)
		if err != nil {
			return Listing{}, &SettingError{Variable: HDFSNameNodesVariable, Err: err}
		}
		values["namenode"] = nameNodes
	}

	options, err := source.DecodeOptionValues(protocol.Scheme, values)
	if err != nil {
		err = fmt.Errorf("invalid %s configuration: %w", protocol.Label, err)
		if remote.Protocol == "hdfs" {
			err = &SettingError{Variable: HDFSNameNodesVariable, Err: err}
		}
		return Listing{}, err
	}
	return Listing{Source: parsed.URI, Connection: &options}, nil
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

	modes := 0
	if listing.Resume {
		modes++
	}
	if listing.Source != "" {
		modes++
	}
	if listing.Conversion != nil {
		modes++
	}
	switch {
	case listing.Output == "" || listing.Report == "":
		return Listing{}, errors.New("the listing document names no output or no report")
	case modes != 1:
		return Listing{}, errors.New("the listing document names a source, a resume, or a conversion, not more than one or none")
	case listing.Conversion != nil && (listing.Conversion.Format == "" || listing.Conversion.Source == ""):
		return Listing{}, errors.New("the listing document conversion names no format or no source")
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
