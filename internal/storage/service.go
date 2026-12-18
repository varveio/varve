// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storagepath"
)

// Service owns validation and ordering for sparse storage metadata operations.
type Service struct {
	publicCursorKey [32]byte
	// entryCursorKey authenticates the cursors of every other listing of
	// entries (EntriesRequest.cursorKey).
	entryCursorKey [32]byte

	usages       StorageUsageSource
	repository   Repository
	files        FilesystemInspector
	children     FilesystemChildrenSource
	bucketSource BucketChildrenSource
	now          func() time.Time
	random       io.Reader
	hostname     func() (string, error)
	locateMount  MountLocator
	markers      MarkerDisk
	mountTops    MountTops
	bootDisk     BootDisk

	inventoryFolder struct {
		mu   sync.Mutex
		last *cachedInventoryLevel
	}

	// listingFiles removes what Varve's lister wrote for a removed
	// storage's inventories.
	listingFiles ListingFilesRemover
}

// Machine is what a service reads of the machine it runs on. A nil member
// leaves what it serves unavailable, each with its own answer; a nil
// Hostname reads the host name from the operating system.
type Machine struct {
	Files     FilesystemInspector
	Children  FilesystemChildrenSource
	Locate    MountLocator
	Markers   MarkerDisk
	MountTops MountTops
	BootDisk  BootDisk
	Hostname  func() (string, error)
}

// Readers are what a service reads and removes of Buckets and inventories.
// A nil member leaves what it serves unavailable, each with its own answer.
type Readers struct {
	Buckets      BucketChildrenSource
	Usages       StorageUsageSource
	ListingFiles ListingFilesRemover
}

// New constructs a storage service over repository, reading machine and
// readers. A nil now reads the system clock and a nil random reads
// crypto/rand.
func New(repository Repository, machine Machine, readers Readers, now func() time.Time, random io.Reader) *Service {
	if now == nil {
		now = time.Now
	}
	if random == nil {
		random = rand.Reader
	}
	hostname := machine.Hostname
	if hostname == nil {
		hostname = os.Hostname
	}

	var publicCursorKey, entryCursorKey [32]byte
	rand.Read(publicCursorKey[:])
	rand.Read(entryCursorKey[:])
	return &Service{
		publicCursorKey: publicCursorKey,
		entryCursorKey:  entryCursorKey,

		usages:       readers.Usages,
		repository:   repository,
		files:        machine.Files,
		children:     machine.Children,
		bucketSource: readers.Buckets,
		now:          now,
		random:       random,
		hostname:     hostname,
		locateMount:  machine.Locate,
		markers:      machine.Markers,
		mountTops:    machine.MountTops,
		bootDisk:     machine.BootDisk,
		listingFiles: readers.ListingFiles,
	}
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

func validatePath(id extid.StorageID, path string) error {
	if err := requireStorageKind(id); err != nil {
		return err
	}
	if !storagepath.Valid(id, path) {
		return apierr.New(apierr.CodeInvalidPath, "invalid canonical path", nil)
	}

	return nil
}

func mapStorageNotFound(id extid.StorageID, err error) error {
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
		"machine":    other.Machine,
	})
}

// requireLocalFilesystem fails when record's locator is valid on another
// machine.
func requireLocalFilesystem(record FilesystemRecord) error {
	if record.OnRecordMachine {
		return nil
	}

	return MapOtherMachine(&OtherMachineError{FilesystemID: record.ID, Machine: record.Machine.Name})
}

// ownerKindName is the word for the kind of a slug's owner in a message.
func ownerKindName(owner extid.ID) string {
	switch owner.Type {
	case extid.Bucket:
		return "bucket"
	case extid.Machine:
		return "machine"
	default:
		return "filesystem"
	}
}

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,220}[a-z0-9])?$`)
	nonName     = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// ReservedSlug reports whether a v1 slug is a reserved scheme or drive letter.
func ReservedSlug(slug string) bool {
	switch slug {
	case "file", "s3", "gs", "az", "varve", "http", "https", "ftp", "sftp", "ssh", "nfs", "smb", "hdfs", "abfs", "abfss":
		return true
	}
	return len(slug) == 1 && slug[0] >= 'a' && slug[0] <= 'z'
}

// ValidSlug reports whether value follows the slug rule for a Filesystem or
// a Bucket: lowercase letters, digits, dots, underscores and hyphens,
// beginning and ending with a letter or digit, 1 to 222 characters, and not
// shaped like a typed ID. A new slug must also not be reserved.
func ValidSlug(value string) bool {
	return slugPattern.MatchString(value) && !extid.HasTypedShape(value)
}
