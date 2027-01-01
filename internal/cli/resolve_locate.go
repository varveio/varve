// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// locate reads what a target names in the record, without placing a
// machine's path in a Filesystem.
func (s *session) locate(ctx context.Context, typed typedTarget) (location, error) {
	switch typed.form {
	case formLocal:
		if s.endpoint != "" {
			return s.pathHere(ctx, typed)
		}
		return s.machinePath(ctx, typed)
	case formURI:
		if typed.scheme == "file" {
			return s.machinePath(ctx, typed)
		}
		if _, remote := storage.TreeProtocolForScheme(typed.scheme); remote {
			return s.remoteFilesystemByURI(ctx, typed)
		}
		return s.bucketByURI(ctx, typed)
	default:
		return s.headRest(ctx, typed)
	}
}

// pathHere is a path of this computer typed through a server. It is on the
// machine VARVE_MACHINE names, else placed by the marker of its disk alone,
// which a file:// URI never is.
func (s *session) pathHere(ctx context.Context, typed typedTarget) (location, error) {
	named, err := s.namedMachine(ctx)
	if err != nil {
		return location{}, err
	}
	if named == nil {
		return s.pathByMarker(ctx, typed.local)
	}
	return s.machinePath(ctx, typed)
}

// pathByMarker uses a marker on the caller's disk to place a native path
// through a server. The path within the mount is relative to its visible top.
func (s *session) pathByMarker(ctx context.Context, path string) (location, error) {
	at, _, err := s.markedPath(ctx, path)
	return at, err
}

// markedPath is pathByMarker with the top of the mount whose marker placed the
// path.
func (s *session) markedPath(ctx context.Context, path string) (location, storage.TopMarker, error) {
	disk := s.app.markerDisk()
	place, err := localfs.LocatePath(ctx, path, disk.Locate)
	if ctx.Err() != nil {
		return location{}, storage.TopMarker{}, ctx.Err()
	}
	if err != nil || !place.Located {
		return location{}, storage.TopMarker{}, unmappedPath(path)
	}
	relative, ok := placeUnder(place.Point, path)
	if !ok {
		return location{}, storage.TopMarker{}, unmappedPath(path)
	}

	top, err := disk.ReadTop(ctx, place.Point)
	if ctx.Err() != nil {
		return location{}, storage.TopMarker{}, ctx.Err()
	}
	if err != nil || top.State != storage.MarkerNamed || top.Location.Mount != place.Mount {
		return location{}, storage.TopMarker{}, unmappedPath(path)
	}

	named, err := s.getStorage(ctx, top.ID)
	if isCode(err, apierr.CodeStorageNotFound) {
		return location{}, storage.TopMarker{}, unmappedPath(path)
	}
	if err != nil {
		return location{}, storage.TopMarker{}, err
	}
	if named.Kind != apiv1.StorageKindFilesystem || named.Filesystem == nil {
		return location{}, storage.TopMarker{}, unmappedPath(path)
	}

	return location{storage: named, path: relative, diskRoot: place.Point}, top, nil
}

// diskSpelling is the path at names inside its Filesystem, in the spelling
// this machine's disk holds for each component that exists
// (api/v1/spec/cli/targets-local.md#follow-the-disks-spelling). Only a
// Filesystem whose disk this machine reads is looked at, while its top is
// that disk. A look is bounded in time; one that ends keeps the path as typed.
// A server's disk is never looked at from
// here, and a Bucket, the root and a path on another machine keep their
// spelling. A registration of the path as typed wins over the disk's
// spelling, so a command never acts on another registration than the one
// typed; where that cannot be read, the path keeps its spelling.
// A failure to read the machine VARVE_MACHINE names is returned.
func (s *session) diskSpelling(ctx context.Context, at location) (string, error) {
	if at.storage.Kind != apiv1.StorageKindFilesystem || at.path == "" {
		return at.path, nil
	}

	id := string(at.storage.ID)
	settings := at.storage.Filesystem
	spelled := at.path
	switch {
	case at.diskRoot != "":
		spelled = s.app.spellPathWith(ctx, at.diskRoot, id, at.path)
	case settings == nil || !filepath.IsAbs(settings.Path):
	case s.endpoint == "":
		if own, ok := s.recordMachine(ctx); ok && settings.MachineID == own {
			if !settings.MarkerRequired {
				id = ""
			}
			spelled = s.app.spellPathWith(ctx, settings.Path, id, at.path)
		}
	default:
		named, err := s.namedMachine(ctx)
		if err != nil {
			return "", err
		}
		if named.holds(settings.MachineID) {
			// Only a disk that a read would take spells the path.
			spelled = s.app.spellTopWith(ctx, settings.Path, func(top storage.TopMarker) bool {
				disk, _ := s.app.checkTop(*at.storage, &top, true)
				return disk != nil
			}, at.path)
		}
	}
	if spelled == at.path {
		return at.path, nil
	}
	_, err := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: at.path})
	if !isCode(err, apierr.CodePathNotRegistered) {
		return at.path, nil
	}

	return spelled, nil
}

// recordMachine is the ID of the record's own machine: the one status
// learned (learnOwnMachine), or the record's; ok is false for a record
// that has no machine or cannot be read.
func (s *session) recordMachine(ctx context.Context) (apiv1.MachineID, bool) {
	if s.ownMachine != nil {
		return *s.ownMachine, true
	}
	record, err := s.getRecord(ctx)
	if err != nil || record.OwnMachine == nil {
		return "", false
	}

	return record.OwnMachine.ID, true
}

// learnOwnMachine learns the record's own machine from listMachineMounts,
// for status, whose one getRecord is the status view itself. A record that
// has no machine, or a report that cannot be read, teaches nothing.
func (s *session) learnOwnMachine(ctx context.Context) {
	if s.ownMachine != nil || s.endpoint != "" {
		return
	}
	response, err := s.client.ListMachineMountsWithResponse(ctx, "-", nil)
	if err == nil && response.JSON200 != nil && response.JSON200.MachineID != nil {
		own := *response.JSON200.MachineID
		s.ownMachine = &own
	}
}

func unmappedPath(path string) error {
	shown, mapping := displayPath(path), "VARVE_PATH_MAP="+path+"=SLUG:path"
	if shown != path {
		mapping = withheld
	}

	return newFailure(apierr.CodeStorageNotFound, map[string]any{"storage": shown},
		shown+" is a path on this machine, and nothing here says which Filesystem of the record it is in",
		step{"to name it in the record", "SLUG:path"},
		step{"to map it", mapping},
		nameThisMachineStep)
}

func (s *session) headRest(ctx context.Context, typed typedTarget) (location, error) {
	storage, machine, err := s.lookupHead(ctx, typed.head)
	if err != nil {
		return location{}, err
	}

	switch {
	case storage != nil && storage.Kind == apiv1.StorageKindFilesystem:
		if strings.HasPrefix(typed.tail, "/") {
			return location{}, s.filesystemPathRefusal(ctx, typed, *storage, "")
		}
		if filesystem := storage.Filesystem; filesystem != nil {
			volume, _ := fileuri.WindowsVolume(filesystem.Path)
			if volume != "" && (strings.HasPrefix(typed.tail, "\\") || fileuri.HasWindowsVolume(typed.tail)) {
				return location{}, s.filesystemPathRefusal(ctx, typed, *storage, volume)
			}
		}
		return location{storage: storage, path: filesystemPath(typed.tail)}, nil
	case storage != nil:
		return location{storage: storage, path: typed.tail}, nil
	}

	if typed.tail == "" {
		return location{machine: machine}, nil
	}
	path, windows := readMachinePath(typed.tail)
	absolute := machinePathShape(typed.tail)
	if absolute && windows {
		// A scope spells D:\data as /D:/data, which is a folder where the
		// machine's paths are not Windows paths.
		filesystems, err := s.filesystemsOf(ctx, machine.ID)
		if err != nil {
			return location{}, err
		}
		absolute = storagepath.TakesWindowsPaths(filesystems, func(filesystem apiv1.Storage) bool {
			return fileuri.HasWindowsVolume(filesystem.Filesystem.Path)
		})
	}
	if !absolute {
		sentence := fmt.Sprintf("%s is not a path on %s: after a machine's slug the path is absolute", typed.word, machine.Slug)
		return location{}, newFailure(apierr.CodeInvalidPath, map[string]any{"path": typed.tail}, sentence,
			step{"a path on " + string(machine.Slug) + " looks like", string(machine.Slug) + ":/…"})
	}

	named, err := s.namedMachine(ctx)
	if err != nil {
		return location{}, err
	}
	own := false
	if named != nil {
		own = named.holds(machine.ID)
	} else if record, err := s.getRecord(ctx); err == nil && record.OwnMachine != nil {
		own = record.OwnMachine.ID == machine.ID
	}

	return location{machine: machine, machinePath: path, windowsPath: windows, ownMachine: own}, nil
}

// machinePathShape reports whether REST after a machine is absolute: it
// begins with /, or on a Windows machine with a drive and a separator or
// with \\.
func machinePathShape(rest string) bool {
	return strings.HasPrefix(rest, "/") || fileuri.IsWindowsAbsolute(rest)
}

// cleanMachinePath cleans an absolute path for placement.
func cleanMachinePath(rest string) string {
	path, _ := readMachinePath(rest)
	return path
}

// readMachinePath cleans an absolute machine path and reports whether it
// selected Windows grammar. Double-slash paths stay verbatim so placement
// can decide whether server/share is a volume that ".." cannot leave.
func readMachinePath(rest string) (path string, windows bool) {
	switch {
	case strings.HasPrefix(rest, "//"):
		return rest, false
	case strings.HasPrefix(rest, "/"):
		return cleanSlashPath(rest), false
	case fileuri.HasWindowsVolume(rest):
		return fileuri.CleanWindowsPath(rest), true
	default:
		return rest, false
	}
}

// filesystemPathRefusal refuses a rooted or drive-qualified Filesystem operand.
func (s *session) filesystemPathRefusal(ctx context.Context, typed typedTarget, storage apiv1.Storage, volume string) error {
	reason, hint := "has no leading /", typed.tail
	if volume != "" {
		reason = "is relative"
		switch {
		case fileuri.IsWindowsAbsolute(hint):
		case strings.HasPrefix(hint, "\\") && (len(hint) == 1 || !fileuri.IsWindowsSeparator(rune(hint[1]))):
			hint = volume + hint
		default:
			hint = ""
		}
	}
	sentence := fmt.Sprintf("%s is not a path in %s: after a Filesystem's slug the path %s", typed.word, s.rooted(ctx, storage).label(), reason)
	var steps []step
	if filesystem := storage.Filesystem; hint != "" && filesystem != nil {
		if machine, err := s.getMachine(ctx, string(filesystem.MachineID)); err == nil {
			steps = append(steps, step{"if you meant the machine's path", string(machine.Slug) + ":" + hint})
		}
	}

	return newFailure(apierr.CodeInvalidPath, map[string]any{"path": typed.tail}, sentence, steps...)
}

// machineAlone is the refusal of a machine named where a path is needed.
func machineAlone(machine *apiv1.Machine) error {
	slug := string(machine.Slug)
	return newFailure(apierr.CodeInvalidPath, map[string]any{"path": ""}, slug+": is a machine, not a path",
		step{"a path on " + slug + " looks like", slug + ":/…"})
}

// lookupHead finds what HEAD names: by ID when it has the shape of one,
// otherwise a slug among Filesystems and Buckets and then among machines.
func (s *session) lookupHead(ctx context.Context, head string) (*apiv1.Storage, *apiv1.Machine, error) {
	if strings.HasPrefix(head, "mch_") && idShape.MatchString(head) {
		machine, err := s.getMachine(ctx, head)
		if isCode(err, apierr.CodeMachineNotFound) {
			return nil, nil, noSuchHead(head)
		}
		return nil, machine, err
	}

	storage, err := s.getStorage(ctx, head)
	if err == nil {
		return storage, nil, nil
	}
	if !isCode(err, apierr.CodeStorageNotFound) {
		return nil, nil, err
	}
	if idShape.MatchString(head) {
		return nil, nil, noSuchHead(head)
	}

	machine, err := s.getMachine(ctx, head)
	if isCode(err, apierr.CodeMachineNotFound) {
		return nil, nil, noSuchHead(head)
	}

	return nil, machine, err
}

func noSuchHead(head string) error {
	return newFailure(apierr.CodeStorageNotFound, map[string]any{"storage": head},
		fmt.Sprintf("no machine, Filesystem or Bucket is called %q", head),
		step{"to see what is recorded", programName + " storage list"})
}

// bucketByURI finds the Bucket a Bucket URI names, and the key in it: the
// Bucket whose own URI the word is, or begins before a "/". Alias URIs require
// a verified canonical endpoint before matching any recorded Bucket and never
// wildcard-match an unrelated endpoint; literal key suffixes are preserved
// byte-for-byte.
func (s *session) bucketByURI(ctx context.Context, typed typedTarget) (location, error) {
	anonymous := false
	isPublicRead := false
	if s.command != nil {
		anonymous, _ = s.command.Flags().GetBool("anonymous")
		isPublicRead = anonymous && publicReadCommand(s.command.Name())
	}

	matchWord := typed.word
	matchEndpoint := ""
	requireEndpoint := false
	var publicFallback *location
	var publicBucketURI string
	var publicKey string

	if aliasProto, alias, known := storage.ProtocolOrAlias(typed.scheme); known && alias != nil {
		if isPublicRead {
			var opts map[string]string
			if s.command != nil {
				if region, _ := s.command.Flags().GetString("s3-region"); region != "" {
					opts = map[string]string{storage.OptionRegion: region}
				}
			}
			bucket, path, _, err := storage.SplitPublicBucketURI(typed.word, opts)
			if err != nil {
				return location{}, err
			}
			canonicalEndpoint, err := storage.CanonicalEndpoint(bucket.Options[storage.OptionEndpointURL])
			if err != nil {
				return location{}, err
			}
			root := alias.Scheme + "://" + bucket.Name
			if bucket.Namespace != "" {
				root = alias.Scheme + "://" + bucket.Namespace + "/" + bucket.Name
			}
			publicFallback = &location{
				storage: &apiv1.Storage{URI: root, Kind: apiv1.StorageKindBucket, Anonymous: true, LiveListing: true},
				path:    path,
			}
			publicBucketURI = bucket.URI()
			publicKey = path
			matchEndpoint = canonicalEndpoint
			requireEndpoint = true
		} else {
			exp, err := source.ExpandAlias(typed.word, nil)
			if err != nil {
				return location{}, aliasMistake(err, aliasProto, typed.word)
			}
			if exp.Pending != nil {
				resolvedAddress, resolvedOpts, err := resolvePendingAlias(ctx, aliasProto, exp.Pending, false)
				if err != nil {
					return location{}, err
				}
				matchWord = resolvedAddress
				if endpoint, ok := resolvedOpts[storage.OptionEndpointURL].(string); ok {
					matchEndpoint = endpoint
				}
			} else {
				matchWord = exp.Address
				matchEndpoint = exp.Options[storage.OptionEndpointURL]
			}
			if matchEndpoint == "" {
				return location{}, s.noSuchBucket(typed)
			}
			canonicalEndpoint, err := storage.CanonicalEndpoint(matchEndpoint)
			if err != nil {
				return location{}, err
			}
			matchEndpoint = canonicalEndpoint
			requireEndpoint = true
		}
	}

	buckets, err := s.listStorage(ctx, apiv1.StorageKindBucket)
	if err != nil {
		return location{}, err
	}

	var found []apiv1.Storage
	var key string
	for _, bucket := range buckets {
		var rest string
		var named bool
		if publicFallback != nil {
			named = bucket.URI == publicBucketURI
			rest = publicKey
		} else {
			rest, named = strings.CutPrefix(matchWord, bucket.URI)
			if named && rest != "" {
				rest, named = strings.CutPrefix(rest, "/")
			}
		}
		if bucket.URI == "" || !named {
			continue
		}
		if requireEndpoint && optionOf(bucket, storage.OptionEndpointURL) != matchEndpoint {
			continue
		}
		found, key = append(found, bucket), rest
	}

	switch len(found) {
	case 0:
		if publicFallback != nil {
			return *publicFallback, nil
		}
		if isPublicRead {
			return s.publicBucketLocation(typed)
		}
		return location{}, s.noSuchBucket(typed)
	case 1:
		at := location{storage: &found[0], path: key}
		return at, nil
	default:
		slugs := make([]string, len(found))
		for i, bucket := range found {
			slugs[i] = slugText(bucket)
		}
		slices.Sort(slugs)
		return location{}, newFailure(apierr.CodeInvalidRequest, nil,
			fmt.Sprintf("%s names %d Buckets (%s); name one by its slug", displayWord(typed.word), len(found), strings.Join(slugs, ", ")))
	}
}

// noSuchBucket refuses a URI that names no recorded Bucket. The URI is
// printed, and kept in the details, as displayWord prints it; the step that
// adds the Bucket is left out when its word holds a byte of the URI that
// is not printed as typed, since a step never holds what may be a secret, and
// for a URI that names no bucket, as s3:///KEY.
func (s *session) noSuchBucket(typed typedTarget) error {
	shown, kept := redacted(typed.word)
	failure := apierr.New(apierr.CodeStorageNotFound, printable(shown)+" names no Bucket of this record", map[string]any{"storage": shown})
	text := failureText{sentence: printablePath(shown) + " names no Bucket of this record"}
	if storeToken.MatchString(typed.word) {
		text.steps = []step{storeTokenStep}
	}

	protocol, alias, _ := storage.ProtocolOrAlias(typed.scheme)
	parts := len(protocol.Address)
	address := strings.SplitN(typed.rest, "/", parts+1)
	bare := typed.scheme + "://" + strings.Join(address[:min(parts, len(address))], "/")
	if address[0] != "" && len(bare) <= kept {
		add := s.app.commandLine(programName+" storage add", bare)
		if typed.scheme == "s3" && add != untypable {
			add += " --s3-region REGION"
		}
		directoryBucket := typed.scheme == "s3" && storage.IsDirectoryBucket(storage.BucketProviderS3, address[0])
		canAnonymous := protocol.Anonymous
		if alias != nil {
			canAnonymous = alias.SupportsAnonymous
		}
		if canAnonymous && publicReadCommand(s.command.Name()) && kept == len(typed.word) && !directoryBucket {
			anon := s.app.commandLine(programName+" "+s.command.Name()+" --anonymous", typed.word)
			if alias != nil && alias.Resolution == source.AliasReaderLookup && anon != untypable {
				anon += " --s3-region REGION"
			}
			text.steps = append(text.steps, step{"to read a public Bucket once", anon})
		}
		text.steps = append(text.steps, step{"to add it", add})
		text.steps = append(text.steps, s.afterAddSteps(directoryBucket)...)
	}

	return explained(failure, text)
}

// splitRemoteFilesystemURI parses a Swath EntryTree protocol URI target such
// as "hdfs://analytics/warehouse" into its canonical storage address and
// normalized relative path inside it.
func splitRemoteFilesystemURI(word string) (storage.RemoteFilesystemAddress, string, bool) {
	scheme, rest, isURI := strings.Cut(word, "://")
	if !isURI {
		return storage.RemoteFilesystemAddress{}, "", false
	}
	protocol, known := storage.TreeProtocolForScheme(scheme)
	if !known {
		return storage.RemoteFilesystemAddress{}, "", false
	}
	parts := len(protocol.Address)
	segments := strings.SplitN(rest, "/", parts+1)
	if len(segments) < parts {
		return storage.RemoteFilesystemAddress{}, "", false
	}
	bare := scheme + "://" + strings.Join(segments[:parts], "/")
	parsed, err := storage.ParseRemoteFilesystemURI(bare)
	if err != nil {
		return storage.RemoteFilesystemAddress{}, "", false
	}
	var rel string
	if len(segments) > parts {
		rel = filesystemPath(segments[parts])
	}
	return parsed, rel, true
}

// remoteFilesystemByURI finds the recorded remote Filesystem a Swath
// EntryTree protocol URI (such as hdfs://analytics[/path]) names, and the
// relative path inside it, matching canonical (protocol, uri) identity directly.
func (s *session) remoteFilesystemByURI(ctx context.Context, typed typedTarget) (location, error) {
	parsed, rel, ok := splitRemoteFilesystemURI(typed.word)
	if !ok {
		return location{}, s.noSuchRemoteFilesystem(typed)
	}
	filesystems, err := s.listStorage(ctx, apiv1.StorageKindFilesystem)
	if err != nil {
		return location{}, err
	}
	for i := range filesystems {
		fs := filesystems[i]
		if fs.IsRemoteFilesystem() && *fs.Protocol == parsed.Protocol.Name && fs.URI == parsed.URI {
			return location{storage: &fs, path: rel}, nil
		}
	}
	return location{}, s.noSuchRemoteFilesystem(typed)
}

func (s *session) noSuchRemoteFilesystem(typed typedTarget) error {
	shown, kept := redacted(typed.word)
	failure := apierr.New(apierr.CodeStorageNotFound, printable(shown)+" names no Filesystem of this record", map[string]any{"storage": shown})
	text := failureText{sentence: printablePath(shown) + " names no Filesystem of this record"}

	if parsed, _, ok := splitRemoteFilesystemURI(typed.word); ok && len(parsed.URI) <= kept {
		add := s.app.commandLine(programName+" storage add", parsed.URI)
		text.steps = []step{{"to add it", add}}
	}
	return explained(failure, text)
}
