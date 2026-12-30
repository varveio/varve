// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// maxExternalURIBytes bounds the length of an import-only external filesystem
// URI accepted by addStorage.
const maxExternalURIBytes = 2048

var externalSchemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// NewRemoteFilesystem is a remote or imported Filesystem that addStorage adds:
// either a Swath EntryTree protocol URI (such as "hdfs://analytics") or an
// import-only external filesystem (Protocol == "external").
type NewRemoteFilesystem struct {
	// Protocol is a Swath EntryTree protocol name (such as "hdfs") or
	// ExternalFilesystemProtocolName ("external"). When empty, URI's scheme
	// identifies a Swath EntryTree protocol.
	Protocol string
	// URI is the remote or external URI (e.g. "hdfs://analytics" or
	// "https://opendata.dwd.de/"), recorded as CanonicalRemoteURI has it.
	URI string
	// Options are non-local protocol options, as text by name.
	Options map[string]string
	// Reader is who reads a listable remote filesystem ("server" or "client");
	// nil takes the server's default. Refused for non-listable protocols.
	Reader *BucketReader

	Slug               *string
	Description        *string
	Tags               map[string]string
	Attributes         map[string]AttributeValue
	LiveListing        *bool
	InventoryRetention *InventoryRetention
}

// RemoteFilesystemAddition is one remote or imported Filesystem for the
// repository to add, or to find at Record.Remote.URI, with its root metadata,
// in one write transaction. A Filesystem that is found may have another
// protocol, which Repeat refuses.
type RemoteFilesystemAddition struct {
	Record      FilesystemRecord
	Description *string
	Tags        map[string]string

	Repeat func(Resource) error
	Admit  func() error
}

// RemoteFilesystemAddress is a parsed Swath EntryTree storage URI (such as
// "hdfs://analytics"), with its canonical URI and default slug candidate.
type RemoteFilesystemAddress struct {
	Protocol      TreeProtocol
	URI           string
	SlugCandidate string
}

// ParseRemoteFilesystemURI parses a Swath EntryTree protocol URI such as
// "hdfs://analytics" (allowing one trailing "/"), validating each address part
// against Swath's AddressPart.Pattern. The URI it returns is canonical
// (CanonicalRemoteURI).
func ParseRemoteFilesystemURI(raw string) (RemoteFilesystemAddress, error) {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || scheme == "" {
		return RemoteFilesystemAddress{}, invalidStorageMember("uri", "is not a supported storage URI")
	}
	protocol, ok := TreeProtocolForScheme(scheme)
	if !ok {
		return RemoteFilesystemAddress{}, invalidStorageMember("uri", "has an unsupported scheme")
	}
	if strings.ContainsAny(rest, "@?#") {
		return RemoteFilesystemAddress{}, invalidStorageMember("uri", "must be "+protocol.AddressForm())
	}
	trimmed := strings.TrimSuffix(rest, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != len(protocol.Address) {
		return RemoteFilesystemAddress{}, invalidStorageMember("uri", "must be "+protocol.AddressForm())
	}
	for i, part := range protocol.Address {
		if parts[i] == "" || !utf8.ValidString(parts[i]) || hasControlOrSpace(parts[i]) {
			return RemoteFilesystemAddress{}, invalidStorageMember("uri", "must be "+protocol.AddressForm())
		}
		if part.Pattern != "" && !regexp.MustCompile(part.Pattern).MatchString(parts[i]) {
			return RemoteFilesystemAddress{}, invalidStorageMember("uri", fmt.Sprintf("must be %s, and %q is not a valid %s", protocol.AddressForm(), parts[i], strings.ToLower(part.Label)))
		}
	}

	uri := CanonicalRemoteURI(protocol.Scheme + "://" + strings.Join(parts, "/"))
	return RemoteFilesystemAddress{
		Protocol:      protocol,
		URI:           uri,
		SlugCandidate: uri[strings.LastIndexByte(uri, '/')+1:],
	}, nil
}

// ParseExternalURI checks an import-only external filesystem URI without
// contacting any network host. It requires valid UTF-8, bounded length, no NUL,
// control characters or whitespace, no embedded credentials, query strings, or
// fragments, and a valid RFC 3986 scheme followed by "://" and a non-empty
// authority/path. A file address is a folder of a machine, never an external
// filesystem. It returns the canonical URI (CanonicalRemoteURI) and a best-effort default slug
// candidate (which may be empty or invalid, causing SLUG_REQUIRED when no
// explicit slug was supplied).
func ParseExternalURI(raw string) (string, string, error) {
	const field = "filesystem.external_uri"
	if raw == "" {
		return "", "", invalidStorageMember(field, "must not be empty")
	}
	if len(raw) > maxExternalURIBytes {
		return "", "", invalidStorageMember(field, fmt.Sprintf("must be at most %d bytes", maxExternalURIBytes))
	}
	if !utf8.ValidString(raw) {
		return "", "", invalidStorageMember(field, "must be valid UTF-8")
	}
	if hasControlOrSpace(raw) {
		return "", "", invalidStorageMember(field, "must not contain control characters or whitespace")
	}
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || !externalSchemePattern.MatchString(scheme) || rest == "" {
		return "", "", invalidStorageMember(field, "must be a URI with a scheme, such as https://example.org/data/")
	}
	if strings.EqualFold(scheme, "file") {
		return "", "", invalidStorageMember(field, "is a folder of a machine: record its Filesystem with filesystem.path, or give the address of the source it was copied from")
	}
	if strings.Contains(rest, "?") {
		return "", "", invalidStorageMember(field, "must not contain a query string")
	}
	if strings.Contains(rest, "#") {
		return "", "", invalidStorageMember(field, "must not contain a fragment")
	}
	authority := rest
	if end := strings.IndexByte(rest, '/'); end >= 0 {
		authority = rest[:end]
	}
	if strings.Contains(authority, "@") {
		return "", "", invalidStorageMember(field, "must not contain embedded user credentials")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || (parsed.Host == "" && parsed.Path == "") {
		return "", "", invalidStorageMember(field, "is not a valid URI")
	}
	if parsed.User != nil {
		return "", "", invalidStorageMember(field, "must not contain embedded user credentials")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return "", "", invalidStorageMember(field, "must not contain a query string")
	}
	if parsed.Fragment != "" {
		return "", "", invalidStorageMember(field, "must not contain a fragment")
	}
	candidate := strings.ToLower(parsed.Hostname())
	if candidate == "" {
		candidate = strings.Trim(parsed.Path, "/")
		if slash := strings.LastIndexByte(candidate, '/'); slash >= 0 {
			candidate = candidate[slash+1:]
		}
	}
	return CanonicalRemoteURI(raw), candidate, nil
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// AddRemoteFilesystem adds a remote or imported Filesystem, with its root
// description and tags, in one transaction. Repeating the add with the same
// uri returns the existing Filesystem (created=false) if all
// stated members match and it has the same protocol, or STORAGE_CONFLICT
// otherwise.
func (s *Service) AddRemoteFilesystem(ctx context.Context, request NewRemoteFilesystem) (Resource, bool, error) {
	var (
		protocol  TreeProtocol
		canonical string
		candidate string
		err       error
	)

	if request.Protocol == ExternalFilesystemProtocolName {
		protocol, _ = TreeProtocolNamed(ExternalFilesystemProtocolName)
		canonical, candidate, err = ParseExternalURI(request.URI)
		if err != nil {
			return Resource{}, false, err
		}
		if len(request.Options) > 0 {
			first := slices.Sorted(maps.Keys(request.Options))[0]
			return Resource{}, false, invalidOption(first, "is not taken by an external Filesystem")
		}
		if request.Reader != nil {
			return Resource{}, false, invalidStorageMember("reader", "is not taken by an external Filesystem, which is import-only")
		}
	} else {
		parsed, parseErr := ParseRemoteFilesystemURI(request.URI)
		if parseErr != nil {
			return Resource{}, false, parseErr
		}
		protocol, canonical, candidate = parsed.Protocol, parsed.URI, parsed.SlugCandidate
		if request.Protocol != "" && request.Protocol != protocol.Name {
			return Resource{}, false, invalidStorageMember("uri", "does not match protocol "+request.Protocol)
		}
		if err := protocol.checkOptions(request.Options); err != nil {
			return Resource{}, false, err
		}
		if request.Reader != nil && !request.Reader.Valid() {
			return Resource{}, false, invalidStorageMember("reader", "is client or server")
		}
	}

	if err := checkRetention(request.InventoryRetention); err != nil {
		return Resource{}, false, err
	}
	description, tags, err := storageRoot(request.Description, request.Tags)
	if err != nil {
		return Resource{}, false, err
	}
	attributes, err := storageAttributes(request.Attributes)
	if err != nil {
		return Resource{}, false, err
	}

	slug, explicit := candidate, request.Slug != nil
	if explicit {
		slug = *request.Slug
		if reason := slugRefusal(slug); reason != "" {
			return Resource{}, false, invalidStorageMember("slug", slugProblem(slug, reason))
		}
	}

	reader := ReaderServer
	if protocol.Capabilities.List {
		reader = s.Placement().readerOf(request.Reader)
	}
	liveListing := protocol.Capabilities.Live
	if request.LiveListing != nil {
		liveListing = *request.LiveListing
	}

	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return Resource{}, false, fmt.Errorf("generate filesystem ID: %w", err)
	}

	record := FilesystemRecord{
		ID:                 id,
		Slug:               &slug,
		LiveListing:        liveListing,
		InventoryRetention: RetentionOrDefault(request.InventoryRetention),
		Attributes:         attributes,
		CreatedAt:          now,
		UpdatedAt:          now,
		Remote: &RemoteFilesystemBinding{
			Protocol: protocol.Name,
			URI:      canonical,
			Options:  maps.Clone(request.Options),
			Reader:   reader,
		},
	}

	resource, created, err := s.repository.AddRemoteFilesystem(ctx, RemoteFilesystemAddition{
		Record:      record,
		Description: description,
		Tags:        tags,
		Repeat: func(recorded Resource) error {
			return request.repeatConflict(record, description, tags, attributes, recorded)
		},
		Admit: func() error {
			if explicit {
				return nil
			}
			if reason := slugRefusal(slug); reason != "" {
				return remoteFilesystemSlugRequired(slug, reason)
			}
			return nil
		},
	})
	if err != nil {
		return Resource{}, false, addRemoteFilesystemError(err, slug, explicit)
	}
	return resource, created, nil
}

func (protocol TreeProtocol) checkOptions(given map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, ok := protocol.Option(name); !ok {
			return invalidOption(name, "is not an option of "+protocol.Label)
		}
	}
	if len(given) == 0 {
		return nil
	}
	if _, err := source.DecodeOptions(protocol.Scheme, given); err != nil {
		var refused *source.OptionError
		if errors.As(err, &refused) {
			return invalidOption(refused.Option, "is refused: "+refused.Err.Error())
		}
		return err
	}
	return nil
}

func (request NewRemoteFilesystem) repeatConflict(given FilesystemRecord, description *string, tags map[string]string, attributes map[string]AttributeValue, recorded Resource) error {
	stored := *recorded.Filesystem
	if stored.Remote != nil && given.Remote != nil && stored.Remote.Protocol != given.Remote.Protocol {
		return otherRemoteProtocol(stored, *given.Remote)
	}
	storedReader := ReaderServer
	if stored.Remote != nil {
		storedReader = stored.Remote.Reader.OrServer()
	}
	givenReader := ReaderServer
	if given.Remote != nil {
		givenReader = given.Remote.Reader.OrServer()
	}
	members := []storageMember{
		{"slug", request.Slug != nil, sameValue(given.Slug, stored.Slug)},
		{"description", description != nil, sameValue(description, recorded.Description)},
		{"live_listing", request.LiveListing != nil, given.LiveListing == stored.LiveListing},
		{"inventory_retention", request.InventoryRetention != nil, given.InventoryRetention == stored.InventoryRetention},
		{"reader", request.Reader != nil, givenReader == storedReader},
	}
	for _, name := range slices.Sorted(maps.Keys(request.Options)) {
		var storedVal string
		if stored.Remote != nil {
			storedVal = stored.Remote.Options[name]
		}
		members = append(members, storageMember{"options." + name, true, request.Options[name] == storedVal})
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, storageMember{"tags." + key, true, ok && value == tags[key]})
	}
	recordedAttrs := recorded.Attributes
	if recordedAttrs == nil {
		recordedAttrs = stored.Attributes
	}
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		value, ok := recordedAttrs[key]
		members = append(members, storageMember{"attributes." + key, true, ok && attributeValuesEqual(value, attributes[key])})
	}

	for _, member := range members {
		if member.stated && !member.equal {
			return apierr.New(apierr.CodeStorageConflict, fmt.Sprintf("the Filesystem %s is recorded with another %s; a change is made with the patch", filesystemName(stored), member.name), map[string]any{
				"storage_id": filesystemStorageID(stored.ID).String(),
				"slug":       optionalSlug(stored.Slug),
				"field":      member.name,
			})
		}
	}
	return nil
}

// otherRemoteProtocol is STORAGE_CONFLICT for an add of the place where
// stored is recorded, read over another protocol or only imported.
func otherRemoteProtocol(stored FilesystemRecord, given RemoteFilesystemBinding) error {
	recorded, asked := "over "+stored.Remote.Protocol, "over "+given.Protocol
	if stored.Remote.Protocol == ExternalFilesystemProtocolName {
		recorded = "import-only"
	}
	if given.Protocol == ExternalFilesystemProtocolName {
		asked = "import-only"
	}
	return apierr.New(apierr.CodeStorageConflict, fmt.Sprintf("%s is recorded already as the Filesystem %s, %s, and cannot be recorded %s too", given.URI, filesystemName(stored), recorded, asked), map[string]any{
		"storage_id": filesystemStorageID(stored.ID).String(),
		"slug":       optionalSlug(stored.Slug),
		"field":      "protocol",
	})
}

func addRemoteFilesystemError(err error, slug string, explicit bool) error {
	var conflict *SlugConflictError
	switch {
	case errors.As(err, &conflict) && explicit:
		owner := OwnerKind(conflict.Owner.Type)
		return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf("the slug %q is the %s %s", conflict.Slug, owner, conflict.Owner), map[string]any{
			"slug":     conflict.Slug,
			"resource": owner,
			"id":       conflict.Owner.String(),
		})
	case errors.As(err, &conflict):
		return remoteFilesystemSlugRequired(slug, "in_use")
	}
	return err
}

func remoteFilesystemSlugRequired(candidate, reason string) error {
	return apierr.New(apierr.CodeSlugRequired, fmt.Sprintf("the filesystem URI gives no slug from %q (%s); state one", candidate, reason), map[string]any{
		"resource":  "filesystem",
		"candidate": candidate,
		"reason":    reason,
	})
}

// SameRemoteFilesystemBinding reports whether two remote filesystem bindings
// have the same protocol, URI, options, and reader.
func SameRemoteFilesystemBinding(left, right *RemoteFilesystemBinding) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Protocol == right.Protocol &&
		left.URI == right.URI &&
		left.Reader.OrServer() == right.Reader.OrServer() &&
		maps.Equal(left.Options, right.Options)
}

// CheckServerReadRemote refuses a server-initiated listing of a remote
// filesystem configured with reader = client when Placement.ClientsRead is set.
func (placement Placement) CheckServerReadRemote(id extid.StorageID, remote RemoteFilesystemBinding) error {
	if !placement.ClientsRead || remote.Reader != ReaderClient {
		return nil
	}
	return apierr.New(apierr.CodeInvalidRequest, "the server reads only a Filesystem read by the server; the client reads this one itself (reader client)", map[string]any{
		"field":      "storage",
		"reason":     ReasonClientReader,
		"storage_id": id.String(),
	})
}
