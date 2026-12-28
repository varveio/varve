// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"encoding/json"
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

var (
	externalSchemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
)

// NewRemoteFilesystem is a remote or imported Filesystem that addStorage adds:
// either a Swath EntryTree protocol URI (such as "hdfs://analytics") or an
// import-only external filesystem (Protocol == "external", opaque canonical URI).
type NewRemoteFilesystem struct {
	// Protocol is a Swath EntryTree protocol name (such as "hdfs") or
	// ExternalFilesystemProtocolName ("external"). When empty, URI's scheme
	// identifies a Swath EntryTree protocol.
	Protocol string
	// URI is the remote or external URI (e.g. "hdfs://analytics" or
	// "https://opendata.dwd.de/").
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
// repository to add or find at (Record.Remote.Protocol, Record.Remote.URI),
// with its root metadata, in one write transaction.
type RemoteFilesystemAddition struct {
	Record      FilesystemRecord
	Description *string
	Tags        map[string]string
	Attributes  map[string]AttributeValue

	Repeat func(Resource) error
	Admit  func() error
}

// ParseRemoteFilesystemURI parses a Swath EntryTree protocol URI such as
// "hdfs://analytics" (allowing one trailing "/"), validates each address part
// against Swath's AddressPart.Pattern, and returns the protocol, canonical URI,
// and default slug candidate (the last address part).
func ParseRemoteFilesystemURI(raw string) (RemoteFilesystemProtocol, string, string, error) {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || scheme == "" {
		return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", "is not a supported storage URI")
	}
	protocol, ok := RemoteFilesystemProtocolOfScheme(scheme)
	if !ok {
		return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", "has an unsupported scheme")
	}
	if strings.ContainsAny(rest, "@?#") {
		return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", "must be "+protocol.AddressForm())
	}
	trimmed := strings.TrimSuffix(rest, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != len(protocol.Address) {
		return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", "must be "+protocol.AddressForm())
	}
	for i, part := range protocol.Address {
		if parts[i] == "" || !utf8.ValidString(parts[i]) || hasControlOrSpace(parts[i]) {
			return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", "must be "+protocol.AddressForm())
		}
		if part.Pattern != "" && !regexp.MustCompile(part.Pattern).MatchString(parts[i]) {
			return RemoteFilesystemProtocol{}, "", "", invalidBucketMember("uri", fmt.Sprintf("must be %s, and %q is not a valid %s", protocol.AddressForm(), parts[i], strings.ToLower(part.Label)))
		}
	}
	canonical := protocol.Scheme + "://" + strings.Join(parts, "/")
	candidate := parts[len(parts)-1]
	return protocol, canonical, candidate, nil
}

// ValidateExternalURI checks an import-only external filesystem URI without
// contacting any network host. It requires valid UTF-8, bounded length, no NUL,
// control characters or whitespace, and a valid RFC 3986 scheme followed by
// "://" and a non-empty authority/path. It returns the canonical URI and a
// best-effort default slug candidate (which may be empty or invalid, causing
// SLUG_REQUIRED when no explicit slug was supplied).
func ValidateExternalURI(raw string) (string, string, error) {
	const field = "filesystem.uri"
	if raw == "" {
		return "", "", invalidBucketMember(field, "must not be empty")
	}
	if len(raw) > maxExternalURIBytes {
		return "", "", invalidBucketMember(field, fmt.Sprintf("must be at most %d bytes", maxExternalURIBytes))
	}
	if !utf8.ValidString(raw) {
		return "", "", invalidBucketMember(field, "must be valid UTF-8")
	}
	if hasControlOrSpace(raw) {
		return "", "", invalidBucketMember(field, "must not contain control characters or whitespace")
	}
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || !externalSchemePattern.MatchString(scheme) || rest == "" {
		return "", "", invalidBucketMember(field, "must be a URI with a scheme, such as https://example.org/data/")
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	if strings.Contains(authority, "@") {
		return "", "", invalidBucketMember(field, "must not contain embedded user credentials")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || (parsed.Host == "" && parsed.Path == "") {
		return "", "", invalidBucketMember(field, "is not a valid URI")
	}
	if parsed.User != nil {
		return "", "", invalidBucketMember(field, "must not contain embedded user credentials")
	}
	candidate := parsed.Hostname()
	if candidate == "" {
		candidate = strings.Trim(parsed.Path, "/")
		if slash := strings.LastIndexByte(candidate, '/'); slash >= 0 {
			candidate = candidate[slash+1:]
		}
	}
	return raw, candidate, nil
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
// (protocol, uri) returns the existing Filesystem (created=false) if all
// stated members match, or STORAGE_CONFLICT otherwise.
func (s *Service) AddRemoteFilesystem(ctx context.Context, request NewRemoteFilesystem) (Resource, bool, error) {
	var (
		protocol  RemoteFilesystemProtocol
		canonical string
		candidate string
		err       error
	)

	if request.Protocol == ExternalFilesystemProtocolName {
		protocol, _ = RemoteFilesystemProtocolNamed(ExternalFilesystemProtocolName)
		canonical, candidate, err = ValidateExternalURI(request.URI)
		if err != nil {
			return Resource{}, false, err
		}
		if len(request.Options) > 0 {
			for _, name := range slices.Sorted(maps.Keys(request.Options)) {
				return Resource{}, false, invalidOption(name, "is not taken by an external Filesystem")
			}
		}
		if request.Reader != nil {
			return Resource{}, false, invalidBucketMember("reader", "is not taken by an external Filesystem, which is import-only")
		}
	} else {
		protocol, canonical, candidate, err = ParseRemoteFilesystemURI(request.URI)
		if err != nil {
			return Resource{}, false, err
		}
		if request.Protocol != "" && request.Protocol != protocol.Name {
			return Resource{}, false, invalidBucketMember("uri", "does not match protocol "+request.Protocol)
		}
		if err := protocol.checkOptions(request.Options); err != nil {
			return Resource{}, false, err
		}
		if request.Reader != nil && !request.Reader.Valid() {
			return Resource{}, false, invalidBucketMember("reader", "is client or server")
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
			return Resource{}, false, invalidBucketMember("slug", slugProblem(slug, reason))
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

	var opts map[string]string
	if len(request.Options) > 0 {
		opts = maps.Clone(request.Options)
	}
	slugCopy := slug
	record := FilesystemRecord{
		ID:                 id,
		Slug:               &slugCopy,
		LiveListing:        liveListing,
		InventoryRetention: RetentionOrDefault(request.InventoryRetention),
		Attributes:         attributes,
		CreatedAt:          now,
		UpdatedAt:          now,
		Remote: &RemoteFilesystemBinding{
			Protocol: protocol.Name,
			URI:      canonical,
			Options:  opts,
			Reader:   reader,
		},
	}

	resource, created, err := s.repository.AddRemoteFilesystem(ctx, RemoteFilesystemAddition{
		Record:      record,
		Description: description,
		Tags:        tags,
		Attributes:  attributes,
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

func (protocol RemoteFilesystemProtocol) checkOptions(given map[string]string) error {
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
	storedReader := ReaderServer
	if stored.Remote != nil {
		storedReader = stored.Remote.Reader.OrServer()
	}
	givenReader := ReaderServer
	if given.Remote != nil {
		givenReader = given.Remote.Reader.OrServer()
	}
	members := []bucketMember{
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
		members = append(members, bucketMember{"options." + name, true, request.Options[name] == storedVal})
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, bucketMember{"tags." + key, true, ok && value == tags[key]})
	}
	recordedAttrs := recorded.Attributes
	if recordedAttrs == nil {
		recordedAttrs = stored.Attributes
	}
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		value, ok := recordedAttrs[key]
		members = append(members, bucketMember{"attributes." + key, true, ok && attributeValuesEqual(value, attributes[key])})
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

// SameRemoteFilesystemSettings reports whether two remote filesystem bindings
// have the same options and reader.
func SameRemoteFilesystemSettings(left, right *RemoteFilesystemBinding) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Protocol == right.Protocol &&
		left.URI == right.URI &&
		left.Reader.OrServer() == right.Reader.OrServer() &&
		maps.Equal(left.Options, right.Options)
}

// EncodeRemoteFilesystemSettings serializes a remote filesystem's options as
// a JSON object for remote_filesystem_bindings.settings.
func EncodeRemoteFilesystemSettings(options map[string]string) (string, error) {
	if len(options) == 0 {
		return "{}", nil
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return "", fmt.Errorf("encode remote filesystem settings: %w", err)
	}
	return string(encoded), nil
}

// DecodeRemoteFilesystemSettings parses remote_filesystem_bindings.settings.
func DecodeRemoteFilesystemSettings(raw []byte) (map[string]string, error) {
	if len(raw) == 0 || string(raw) == "{}" {
		return nil, nil
	}
	var options map[string]string
	if err := json.Unmarshal(raw, &options); err != nil {
		return nil, fmt.Errorf("decode remote filesystem settings: %w", err)
	}
	if len(options) == 0 {
		return nil, nil
	}
	return options, nil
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
