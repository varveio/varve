// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// Service owns validation and ordering for sparse storage metadata operations.
type Service struct {
	repository  Repository
	files       FilesystemInspector
	figures     FiguresCounter
	now         func() time.Time
	random      io.Reader
	hostname    func() (string, error)
	locateMount MountLocator
	markers     MarkerDisk
	mountTops   MountTops
	bootDisk    BootDisk

	// listingFiles removes what Varve's lister wrote for a removed
	// storage's inventories.
	listingFiles ListingFilesRemover

	locations BucketLocationReader

	// pathAnchorKey seals the anchors of the server's path cursors
	// (PathAnchorKey).
	pathAnchorKey [32]byte

	// cursorSecretID identifies the cursor secret (CursorSecretID).
	cursorSecretID [32]byte

	// placement is what SetPlacement set, nil for the default.
	placement atomic.Pointer[Placement]

	// scanFileLimit is the maximum number of files at or under a Bucket path
	// that a summary reads on request, a registration reads of a holder path,
	// or putting an inventory in use measures directly.
	scanFileLimit int64
}

// DefaultBucketReader is the reader of a Bucket added without one, where the
// server is told no other (Placement.DefaultBucketReader).
const DefaultBucketReader = ReaderServer

// Placement is where a server stands to the commands it answers.
type Placement struct {
	// DefaultBucketReader is the reader of a Bucket added without one.
	DefaultBucketReader BucketReader

	// ClientsRead reports that the server's commands run in other processes and
	// read a Bucket of ReaderClient themselves (varve serve). The server then
	// refuses to read one (CheckServerRead), and otherwise reads it as any other.
	ClientsRead bool

	// OwnClient states that the server answers only the person who runs it, as
	// with no endpoint or in varve ui. It then reads a listing at any address,
	// also inside a Bucket of ReaderClient. It counts for nothing beside
	// ClientsRead.
	OwnClient bool

	// ImportFrom is a key prefix in an object store, as an s3://, gs:// or az://
	// URI. The clients of a server not its OwnClient may name a listing to read
	// only at or under it. When it is no such URI, they may name none.
	ImportFrom string
}

func (placement Placement) itsOwnClient() bool {
	return placement.OwnClient && !placement.ClientsRead
}

func (placement Placement) readerOf(stated *BucketReader) BucketReader {
	if stated != nil {
		return *stated
	}
	return placement.DefaultBucketReader
}

// OnlyClientsRead reports whether the server's clients read bucket, and the
// server refuses to.
func (placement Placement) OnlyClientsRead(bucket BucketRecord) bool {
	return placement.ClientsRead && bucket.Reader == ReaderClient
}

// CheckServerRead refuses a read that the server would make of bucket when only
// its clients read it (api/v1/spec/api/schemas/Storage.md#reader).
// CheckClientRead is its counterpart, for a read that a client sends.
func (placement Placement) CheckServerRead(bucket BucketRecord) error {
	if !placement.OnlyClientsRead(bucket) {
		return nil
	}
	return apierr.New(apierr.CodeInvalidRequest, "the server reads only a Bucket read by the server; the client reads this one itself (reader client)", map[string]any{
		"field":      "storage",
		"reason":     ReasonClientReader,
		"storage_id": extid.ID{Type: extid.Bucket, Payload: bucket.ID}.String(),
	})
}

// ReasonClientReader is the reason, or the cause, of a refused read of a Bucket
// that only the server's clients read.
const ReasonClientReader = "client_reader"

// SetPlacement sets where the server stands to the commands it answers. A
// request served meanwhile reads the placement before or after the call, whole.
func (s *Service) SetPlacement(placement Placement) {
	if !placement.DefaultBucketReader.Valid() {
		placement.DefaultBucketReader = DefaultBucketReader
	}
	s.placement.Store(&placement)
}

// Placement is where the server stands to the commands it answers.
func (s *Service) Placement() Placement {
	if placement := s.placement.Load(); placement != nil {
		return *placement
	}
	return Placement{DefaultBucketReader: DefaultBucketReader}
}

// ScanFileLimit is the maximum number of files at or under a Bucket path
// that a summary reads on request, a registration reads of a holder path,
// or putting an inventory in use measures directly.
func (s *Service) ScanFileLimit() int64 {
	return s.scanFileLimit
}

// Machine is what a service reads of the machine it runs on. A nil member
// leaves what it serves unavailable, each with its own answer, except
// Hostname, which New requires.
type Machine struct {
	Files     FilesystemInspector
	Locate    MountLocator
	Markers   MarkerDisk
	MountTops MountTops
	BootDisk  BootDisk

	// Hostname names the machine the service runs on, from which the slug
	// of the record's own machine is offered: os.Hostname for a service
	// on the machine it records, NoHostname for one that runs on no
	// machine of the record.
	Hostname func() (string, error)
}

// NoHostname is the Hostname of a service that runs on no machine of the
// record it serves: it offers no slug from a host name.
func NoHostname() (string, error) {
	return "", errors.New("the service runs on no machine of the record")
}

// Readers are what a service reads and removes of Buckets and inventories.
// A nil member leaves what it serves unavailable, each with its own answer,
// except Locations, which New requires.
type Readers struct {
	Figures      FiguresCounter
	ListingFiles ListingFilesRemover

	// Locations looks up where a Bucket being added is kept, for
	// lookup_location: ProviderLocations asks the Bucket's provider from
	// this process, NoLocationLookup refuses every lookup.
	Locations BucketLocationReader
}

// BucketLocationReader reads where a Bucket being added is kept. A
// *BucketUnreachableError it returns answers the addition
// STORAGE_UNREACHABLE; an *apierr.Error is its answer as it is.
type BucketLocationReader func(context.Context, BucketRecord) (BucketLocation, error)

// ProviderLocations is the BucketLocationReader that asks the Bucket's
// provider, from this process, with the Bucket's access mode, endpoint and
// profile: S3's region, or GCS's location.
func ProviderLocations(ctx context.Context, record BucketRecord) (BucketLocation, error) {
	return readBucketLocation(ctx, record)
}

// NoLocationLookup is the BucketLocationReader of a server that looks up
// no Bucket's location: an addition must state it.
func NoLocationLookup(context.Context, BucketRecord) (BucketLocation, error) {
	return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest,
		`"lookup_location" is not available on this server: give the Bucket's location in its settings`,
		map[string]any{"field": "lookup_location"})
}

// Limits bounds operational reads made by a storage service. A nil field
// keeps the default constant.
type Limits struct {
	// ScanFileLimit, when non-nil, sets the maximum number of files at or
	// under a Bucket path that a summary reads on request, a registration
	// reads of a holder path, or putting an inventory in use measures
	// directly. Nil uses ScanFileLimit.
	ScanFileLimit *int64
}

// MinCursorSecret is the least length of a service's cursor secret.
const MinCursorSecret = 32

// New constructs a storage service over repository, reading machine and
// readers. The server's path-anchor key (PathAnchorKey) is derived from
// cursorSecret, at least MinCursorSecret random bytes, and it is used for
// nothing else: services that must take each other's cursors are given
// one secret. A nil now reads the system clock and a nil random reads
// crypto/rand.
//
// What the service would otherwise take from the process that runs it has
// no default: New refuses a machine without Hostname, readers without
// Locations and a short cursor secret, so that a composition states each.
func New(repository Repository, machine Machine, readers Readers, cursorSecret []byte, now func() time.Time, random io.Reader) (*Service, error) {
	return NewWithLimits(repository, machine, readers, Limits{}, cursorSecret, now, random)
}

// NewWithLimits is New with operational read limits.
func NewWithLimits(repository Repository, machine Machine, readers Readers, limits Limits, cursorSecret []byte, now func() time.Time, random io.Reader) (*Service, error) {
	var missing []error
	if machine.Hostname == nil {
		missing = append(missing, errors.New("storage: Machine.Hostname is required: os.Hostname, or NoHostname for a service on no machine of the record"))
	}
	if readers.Locations == nil {
		missing = append(missing, errors.New("storage: Readers.Locations is required: ProviderLocations, or NoLocationLookup"))
	}
	if len(cursorSecret) < MinCursorSecret {
		missing = append(missing, fmt.Errorf("storage: the cursor secret has %d bytes, fewer than %d", len(cursorSecret), MinCursorSecret))
	}
	scanFileLimit := ScanFileLimit
	if limits.ScanFileLimit != nil {
		if *limits.ScanFileLimit < 0 {
			missing = append(missing, fmt.Errorf("storage: ScanFileLimit %d must be non-negative", *limits.ScanFileLimit))
		}
		scanFileLimit = *limits.ScanFileLimit
	}
	if len(missing) > 0 {
		return nil, errors.Join(missing...)
	}

	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = rand.Reader
	}
	return &Service{
		repository:     repository,
		files:          machine.Files,
		figures:        readers.Figures,
		now:            now,
		random:         random,
		hostname:       machine.Hostname,
		locateMount:    machine.Locate,
		markers:        machine.Markers,
		mountTops:      machine.MountTops,
		bootDisk:       machine.BootDisk,
		listingFiles:   readers.ListingFiles,
		locations:      readers.Locations,
		pathAnchorKey:  cursorKey(cursorSecret, pathAnchorKeyLabel),
		cursorSecretID: CursorSecretID(cursorSecret),
		scanFileLimit:  scanFileLimit,
	}, nil
}

// pathAnchorKeyLabel is the HKDF label under which a service's path-anchor
// key is derived from its cursor secret.
const pathAnchorKeyLabel = "varve path cursor anchor v1"

// PathAnchorKey is the key, derived from the service's cursor secret, that
// seals the anchor of a path cursor, a registration's key in place of a
// long path: services given one secret give one key.
func (s *Service) PathAnchorKey() [32]byte {
	return s.pathAnchorKey
}

// CursorSecretID identifies the service's cursor secret, as the function
// CursorSecretID does: an explore.Service given the same secret answers the
// same identifier.
func (s *Service) CursorSecretID() [32]byte {
	return s.cursorSecretID
}

// cursorSecretIDLabel is the HKDF label under which CursorSecretID is derived
// from a cursor secret, distinct from the label of every key.
const cursorSecretIDLabel = "varve cursor secret identifier v1"

// CursorSecretID identifies a cursor secret, so that a composer can check
// that two services were given one (storage.New, explore.New): equal
// secrets give equal identifiers. It is derived like their keys, with
// HKDF-SHA256, under a label of its own, so it neither derives nor
// verifies any cursor.
func CursorSecretID(secret []byte) [32]byte {
	return cursorKey(secret, cursorSecretIDLabel)
}

// cursorKey is the key for label derived from secret with HKDF-SHA256.
func cursorKey(secret []byte, label string) [32]byte {
	derived, err := hkdf.Key(sha256.New, secret, nil, label, 32)
	if err != nil {
		panic(err) // only for a key longer than HKDF-SHA256 can derive
	}
	return [32]byte(derived)
}

// LiveListingOff refuses a live read of a resource whose live listing is
// off. Such a resource is read only from an attached inventory; varve never
// falls back to listing it live.
func LiveListingOff(id extid.StorageID) error {
	return InventoryRequired(id.Owner(), ReasonLiveListingOff, "a live read needs live_listing on")
}

func cleanDescription(description string) (string, error) {
	if !utf8.ValidString(description) {
		return "", apierr.New(apierr.CodeInvalidRequest, "description must be valid UTF-8", nil)
	}
	if strings.ContainsRune(description, '\x00') {
		return "", apierr.New(apierr.CodeInvalidRequest, "description must not contain NUL", nil)
	}

	description = strings.TrimSpace(description)
	if description == "" {
		return "", apierr.New(apierr.CodeInvalidRequest, "description must be non-empty", nil)
	}

	return description, nil
}

// slugFree reports whether no machine, Filesystem or Bucket holds name.
func (s *Service) slugFree(ctx context.Context, name string) (bool, error) {
	machines, err := s.repository.ListMachines(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.Name == name {
			return false, nil
		}
	}

	_, err = s.repository.GetFilesystemBySlug(ctx, name)
	if !errors.Is(err, ErrFilesystemNotFound) {
		return false, err
	}
	_, err = s.repository.GetBucketBySlug(ctx, name)
	if !errors.Is(err, ErrBucketNotFound) {
		return false, err
	}

	return true, nil
}

func ancestorPathList(id extid.StorageOrMachineID, path string) []string {
	result := []string{}
	ancestors := AncestorsFor(id.Type, path)
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		result = append(result, ancestor)
	}

	return result
}

// AncestorsFor returns a nearest-first iterator using the resource kind's parent path rules.
func AncestorsFor(kind extid.Type, path string) AncestorIterator {
	if kind == extid.Bucket {
		return bucketAncestors(path)
	}

	return Ancestors(path)
}

// ReservedKeyPrefix is Varve's namespace in tag and attribute keys. A
// request never sets or removes a key in it.
const ReservedKeyPrefix = "varve."

// reservedKeyPrefix is ReservedKeyPrefix under the name the machine checks
// use.
const reservedKeyPrefix = ReservedKeyPrefix

// requireStorageKind refuses an ID that is not a Filesystem's or a Bucket's,
// a machine's wrapped as a storage ID included, so no storage-only operation
// reaches a machine.
func requireStorageKind(id extid.StorageID) error {
	if id.Type != extid.Filesystem && id.Type != extid.Bucket {
		return apierr.New(apierr.CodeInvalidID, "expected a Filesystem or Bucket ID", map[string]any{"storage_id": id.String()})
	}
	return nil
}

// ValidatePath refuses an ID that is not a Filesystem's or a Bucket's, or
// a path that is not canonical for that storage kind.
func ValidatePath(id extid.StorageID, path string) error {
	if err := requireStorageKind(id); err != nil {
		return err
	}
	if !storagepath.Valid(id, path) {
		return apierr.New(apierr.CodeInvalidPath, "invalid canonical path", nil)
	}

	return nil
}

// MapStorageNotFound maps ErrStorageNotFound to the contract's
// BUCKET_NOT_FOUND or FILESYSTEM_NOT_FOUND error for id; any other error
// passes unchanged.
func MapStorageNotFound(id extid.StorageID, err error) error {
	if !errors.Is(err, ErrStorageNotFound) {
		return err
	}

	if id.Type == extid.Bucket {
		return apierr.New(apierr.CodeBucketNotFound, "bucket not found", map[string]any{"storage_id": id.String()})
	}
	return apierr.New(apierr.CodeFilesystemNotFound, "filesystem not found", map[string]any{"storage_id": id.String()})
}

// MapOtherMachine returns the portable error of an operation that needs
// this machine's view of a Filesystem whose locator is valid on another
// machine; any other error passes unchanged.
func MapOtherMachine(err error) error {
	var other *OtherMachineError
	if !errors.As(err, &other) {
		return err
	}

	return apierr.New(apierr.CodeFilesystemOnOtherMachine, "filesystem is on another machine", map[string]any{
		"storage_id": extid.ID{Type: extid.Filesystem, Payload: other.FilesystemID}.String(),
		"machine_id": extid.NewMachineID(other.MachineID).String(),
	})
}

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,220}[a-z0-9])?$`)
	nonName     = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// ReservedTargetHead reports whether name is a fixed v1 reserved word that
// cannot be used as a TARGET HEAD in the CLI: a canonical protocol scheme,
// a standard non-Bucket URI scheme, or a single ASCII letter (Windows drive).
func ReservedTargetHead(name string) bool {
	if _, scheme := ProtocolOfScheme(name); scheme {
		return true
	}
	switch name {
	case "file", "varve", "http", "https", "ftp", "sftp", "ssh", "nfs", "smb", "hdfs", "abfs", "abfss":
		return true
	}
	return len(name) == 1 && name[0] >= 'a' && name[0] <= 'z'
}

// ReservedSlug reports whether a v1 slug is reserved when assigning a new
// slug: every ReservedTargetHead plus any registered protocol alias scheme.
func ReservedSlug(slug string) bool {
	if ReservedTargetHead(slug) {
		return true
	}
	_, alias, ok := ProtocolOrAlias(slug)
	return ok && alias != nil
}

// ValidSlug reports whether value follows the slug rule for a Filesystem or
// a Bucket: lowercase letters, digits, dots, underscores and hyphens,
// beginning and ending with a letter or digit, 1 to 222 characters, and not
// shaped like a typed ID. A new slug must also not be reserved.
func ValidSlug(value string) bool {
	return slugPattern.MatchString(value) && !extid.HasTypedShape(value)
}
