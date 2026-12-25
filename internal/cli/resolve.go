// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

func (a *app) readTarget(word string) (typedTarget, error) {
	return a.readTargetOperand(word, false)
}

func (a *app) readWriteTarget(word string) (typedTarget, error) {
	return a.readTargetOperand(word, true)
}

// readTargetOperand reads a TARGET as typed, before anything is sent: its form,
// and for a path on this machine the path map. What the map makes of a
// path is read as if it had been typed. A word that can be no target, a
// path map that cannot be read, and a target whose path is not UTF-8 are
// mistakes of the command line: a request carries a path as JSON text,
// which reads a byte that is not UTF-8 as U+FFFD, and so as another path.
// The word, the working directory a relative path is read against, and
// what the map makes of a path are each checked as they are, before
// cleaning or the map can drop a byte.
func (a *app) readTargetOperand(word string, writing bool) (typedTarget, error) {
	g := a.grammar()
	notUTF8 := mistakef("%q is not a TARGET: its path is not UTF-8", displayWord(word))
	if !utf8.ValidString(word) {
		if err := g.refuseSignature(word); err != nil {
			return typedTarget{}, err
		}
		return typedTarget{}, notUTF8
	}

	typed, err := g.readOperand(word, writing)
	if err != nil {
		return typedTarget{}, err
	}
	if typed.form == formLocal && !g.isAbsolute(word) {
		if dir, err := g.workingDir(); err == nil && !utf8.ValidString(dir) {
			return typedTarget{}, notUTF8
		}
	}

	typed, err = a.mapPath(g, typed)
	if err != nil {
		return typedTarget{}, err
	}
	for _, part := range []string{typed.rest, typed.local, typed.head, typed.tail} {
		if !utf8.ValidString(part) {
			return typedTarget{}, notUTF8
		}
	}

	return typed, nil
}

// readHere reads the working directory as a TARGET as readTarget does,
// but whatever bytes its path holds: no request sends it.
func (a *app) readHere() (typedTarget, error) {
	g := a.grammar()
	typed, err := g.read(".")
	if err != nil {
		return typedTarget{}, err
	}

	return a.mapPath(g, typed)
}

// mapPath reads a path on this machine by the path map.
func (a *app) mapPath(g grammar, typed typedTarget) (typedTarget, error) {
	if typed.form != formLocal {
		return typed, nil
	}
	typed.unmapped = typed.local

	entries, err := parsePathMap(g, a.env("VARVE_PATH_MAP"))
	if err != nil {
		return typedTarget{}, err
	}
	mapped, ok := entries.apply(typed.local)
	if !ok {
		return typed, nil
	}

	again, err := g.read(mapped)
	if err != nil {
		return typedTarget{}, mistakef("VARVE_PATH_MAP: %s maps to %q, which is not a TARGET", typed.local, mapped)
	}
	again.word = typed.word
	again.unmapped = typed.local

	return again, nil
}

// resolved is a target placed in one storage: the Filesystem or Bucket and
// the path inside it, and for a Filesystem that has no slug what prints
// its paths (session.addressed).
type resolved struct {
	public  *publicReadTarget
	storage apiv1.Storage
	path    string

	// machine is the machine of a Filesystem that has no slug, nil where
	// it was not read, and filesystems are the record's Filesystems, which
	// a machine's path printed for it must place back in it.
	machine     *apiv1.Machine
	filesystems []apiv1.Storage
}

// label names the target's storage in a sentence and as a STORAGE: its
// slug, or for a Filesystem that has none the address of its root, or
// failing that its ID.
func (r resolved) label() string {
	if r.public != nil {
		return r.storage.URI
	}
	if r.storage.Slug != nil {
		return *r.storage.Slug
	}
	if root, ok := r.machineSpelling(""); ok {
		return root
	}

	return r.storage.ID
}

// address is the target as it is printed
// (api/v1/spec/cli/targets-display.md#print-a-path-in-text).
func (r resolved) address() string {
	return r.at(r.path)
}

// at is another path of the same storage as it is printed: slug:path, or
// for a Filesystem that has no slug its machine's path (machineSpelling),
// or failing that its ID and the path.
func (r resolved) at(path string) string {
	if r.public != nil {
		if path == "" {
			return r.storage.URI
		}
		return r.storage.URI + "/" + path
	}
	id := string(r.storage.ID)
	if r.storage.Slug != nil {
		return storageAddress(id, *r.storage.Slug, path)
	}
	if spelled, ok := r.machineSpelling(path); ok {
		return spelled
	}

	return address(id, path)
}

func storageAddress(id, slug, path string) string {
	target := address(slug, path)
	if strings.HasPrefix(path, "//") && schemePrefix.MatchString(target) {
		return address(id, path)
	}
	return target
}

// location is what a target names before a machine's path is placed: a
// path in a storage, or an absolute path on a machine (empty for the
// machine itself).
type location struct {
	storage *apiv1.Storage
	path    string

	machine     *apiv1.Machine
	machinePath string
	windowsPath bool
	ownMachine  bool

	// posix is whether machinePath was read by the POSIX grammar of this
	// machine, as a plain path or a file:// URI. Placement keeps that
	// grammar whatever a mount's shape: a \ is then part of a name.
	posix bool

	// diskRoot is the folder on this machine that is the top of storage,
	// where a marker on this machine's disk placed the path through a
	// server; empty otherwise.
	diskRoot string

	// here is whether machinePath is a path of this computer on the machine
	// VARVE_MACHINE names. Its disk's marker can then place it (placeHere).
	here bool
}

// resolve places a target in one storage (api/v1/spec/cli/targets.md).
// It is remembered on the session, so a failure can name its storage. A
// target that is not placed is the one refused: the words of the targets
// placed before it get no step (colonSteps).
func (s *session) resolve(ctx context.Context, typed typedTarget) (resolved, error) {
	at, err := s.locate(ctx, typed)
	if err != nil {
		s.typedWords = nil
		return resolved{}, s.otherSpelling(ctx, typed, err)
	}

	if at.storage == nil {
		if at.machinePath == "" {
			s.typedWords = nil
			return resolved{}, machineAlone(at.machine)
		}
		at, err = s.place(ctx, at)
		if err != nil {
			s.typedWords = nil
			return resolved{}, s.otherSpelling(ctx, typed, err)
		}
	}

	spelled, err := s.diskSpelling(ctx, at)
	if err != nil {
		s.typedWords = nil
		return resolved{}, err
	}
	target := s.addressed(ctx, *at.storage, spelled)
	s.target = &target
	if _, ok := target.folder(); ok {
		if s.keyWords == nil {
			s.keyWords = map[[2]string]string{}
		}
		s.keyWords[[2]string{string(target.storage.ID), target.path}] = typed.word
	}
	if at.storage.Kind == apiv1.StorageKindFilesystem && !slices.Contains(s.typedWords, typed.word) {
		s.typedWords = append(s.typedWords, typed.word)
	}
	s.typedLocal = typed.unmapped
	if target.storage.ID == "" && target.storage.Kind == apiv1.StorageKindBucket {
		target.public = &publicReadTarget{uri: typed.word}
		s.traceTarget(typed.word, target.address())
	} else {
		s.traceTarget(typed.word, target.address()+" ("+string(target.storage.ID)+")")
	}

	return target, nil
}

// otherSpelling is err, the refusal of a target that names no storage of
// the record, with one step more where the word typed could have meant
// something else (api/v1/spec/cli/targets-forms.md#suggest-the-other-spelling-after-a-refusal).
// A bare word that is the slug or the ID of a storage, and names nothing on this machine, gets the
// command with the colon after the word. HEAD:REST whose HEAD names
// nothing in the record, where an entry here has the whole word as its
// name, gets the command with ./ before the word. The sentence, the steps
// before it and the exit code stay; any other failure is err as it is.
func (s *session) otherSpelling(ctx context.Context, typed typedTarget, err error) error {
	var made *madeFailure
	if !errors.As(err, &made) || made.err.Code() != apierr.CodeStorageNotFound {
		return err
	}

	var label, spelled string
	switch {
	case s.bareStorage(ctx, typed.word):
		label, spelled = "to read the storage "+typed.word, typed.word+":"
	case typed.form == formHeadRest && typed.unmapped == "" && made.err.Details()["storage"] == typed.head && entryHere(typed.word):
		label, spelled = "to name the file here", "./"+typed.word
	default:
		return err
	}

	command, ok := retyped(s.app.host, s.command, typed.word, spelled)
	if !ok {
		return err
	}
	text := made.text
	text.steps = append(slices.Clone(text.steps), step{label, command})

	return explained(made.err, text)
}

// colonSteps are the step of otherSpelling for a bare word, under a
// refusal that came after the word was placed in a Filesystem of the
// record, by where the working directory is or by the path map: the
// target resolved, and what was refused is the path. There is one for
// each target that was typed as a bare word, is a storage's slug or ID
// and names nothing on this machine, and that retyped has a command for.
func (s *session) colonSteps(ctx context.Context) []step {
	var steps []step
	for _, word := range s.typedWords {
		if !s.bareStorage(ctx, word) {
			continue
		}
		command, ok := retyped(s.app.host, s.command, word, word+":")
		if !ok {
			continue
		}
		steps = append(steps, step{"to read the storage " + word, command})
	}

	return steps
}

// bareStorage reports whether word, typed as a target, is a bare word,
// with no colon and no slash, that names no entry of the working
// directory and is the slug or the ID of a Filesystem or a Bucket of the
// record. A bare word is always read as a path from the working
// directory, whatever the path map then makes of it.
func (s *session) bareStorage(ctx context.Context, word string) bool {
	if !slugShape.MatchString(word) && !idShape.MatchString(word) {
		return false
	}
	if _, err := os.Lstat("./" + word); !errors.Is(err, fs.ErrNotExist) {
		return false
	}

	_, err := s.getStorage(ctx, word)

	return err == nil
}

// entryHere reports whether an entry of the working directory has word,
// a HEAD:REST, as its name or its path from there.
func entryHere(word string) bool {
	_, err := os.Lstat("./" + word)

	return err == nil
}

// retyped is the command as it was typed, with spelled in place of word,
// the first of its operands so spelled: the command's name, each flag
// that was typed by its long name with its value as typed, in the order
// of the names, and the operands, after -- when that was typed. The flags
// that chose the connection are left out, since connected puts them after
// varve in every step that is a command. ok is false when word is none of
// the operands, when the replacement would name the root as either relink
// operand, or when a word is redacted to avoid repeating a potential secret.
func retyped(h host, command *cobra.Command, word, spelled string) (line string, ok bool) {
	operands := slices.Clone(command.Flags().Args())
	at := slices.Index(operands, word)
	if at < 0 {
		return "", false
	}
	name := commandName(command)
	if name == "relink" && spelled == word+":" {
		return "", false
	}
	operands[at] = spelled

	var words []string
	command.Flags().Visit(func(flag *pflag.Flag) {
		switch {
		case slices.Contains(connectionFlags, flag.Name):
		case flag.Value.Type() != "bool":
			for _, value := range flagValues(flag) {
				words = append(words, "--"+flag.Name, value)
			}
		case flag.Value.String() == "true":
			words = append(words, "--"+flag.Name)
		default:
			words = append(words, "--"+flag.Name+"=false")
		}
	})
	if command.Flags().ArgsLenAtDash() >= 0 {
		words = append(words, "--")
	}
	words = append(words, operands...)

	for _, typed := range words {
		if _, kept := redacted(typed); kept != len(typed) {
			return "", false
		}
	}

	return h.commandLine(programName+" "+name, words...), true
}

// connectionFlags are the flags connected repeats in a step.
var connectionFlags = []string{"endpoint", "token-file", "allow-http-host"}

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
	locate := localfs.OpenedMountLocator()
	place, err := localfs.LocatePath(ctx, path, locate)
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

	top, err := (localfs.MarkerDisk{Locate: locate}).ReadTop(ctx, place.Point)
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
	if named.Kind != apiv1.StorageKindFilesystem {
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
	settings := readStorageSettings(*at.storage).filesystem
	spelled := at.path
	switch {
	case at.diskRoot != "":
		spelled = s.app.spellPath(ctx, at.diskRoot, id, at.path)
	case settings == nil || !filepath.IsAbs(settings.Path):
	case s.endpoint == "":
		if own, ok := s.recordMachine(ctx); ok && settings.MachineID == own {
			if !settings.MarkerRequired {
				id = ""
			}
			spelled = s.app.spellPath(ctx, settings.Path, id, at.path)
		}
	default:
		named, err := s.namedMachine(ctx)
		if err != nil {
			return "", err
		}
		if named.holds(settings.MachineID) {
			// Only a disk that a read would take spells the path.
			spelled = s.app.spellTop(ctx, settings.Path, func(top storage.TopMarker) bool {
				disk, _ := checkTop(*at.storage, &top, true)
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
	return newFailure(apierr.CodeStorageNotFound, map[string]any{"storage": path},
		path+" is a path on this machine, and nothing here says which Filesystem of the record it is in",
		step{"to name it in the record", "SLUG:path"},
		step{"to map it", "VARVE_PATH_MAP=" + path + "=SLUG:path"},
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
		if filesystem := readStorageSettings(*storage).filesystem; filesystem != nil {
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
			return fileuri.HasWindowsVolume(readStorageSettings(filesystem).filesystem.Path)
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
	if filesystem := readStorageSettings(storage).filesystem; hint != "" && filesystem != nil {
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

// notInFilesystem is the failure of a path on a machine that no recorded
// Filesystem holds. Only on the record's own machine, or the one
// VARVE_MACHINE names through a server, does it have a step.
// It adds the path's disk where storage add takes the path
// as it is printed (or says why it cannot, addDiskStep), and otherwise
// shows the disks.
func (s *session) notInFilesystem(ctx context.Context, path string, own bool) error {
	var steps []step
	named := s.namedHere(ctx)
	switch {
	case !own:
	case named != nil && !named.addable():
		// storage add cannot add a disk of a machine it cannot create, nor one of
		// this machine from Windows.
		steps = findMachineSteps
	case (s.endpoint == "" || named != nil) && addableFolder(path):
		add := addDiskStep(ctx, s.app.host, path)
		steps = append(steps, add)
		if add.label == "to add its disk" {
			steps = append(steps, s.afterAddDiskSteps(ctx)...)
		}
	default:
		steps = append(steps, step{"to see this machine's disks", programName + " machine mounts"})
	}

	failure := apierr.New(apierr.CodeStorageNotFound, path+" is not in a Filesystem of this record", map[string]any{"storage": path})

	return explained(failure, failureText{sentence: printablePath(path) + " is not in a Filesystem of this record", steps: steps})
}

// afterAddDiskSteps explains how to retry a listing after adding the disk of a
// folder of this computer. A disk of the machine VARVE_MACHINE names is listed
// first, since no server reads it live.
func (s *session) afterAddDiskSteps(ctx context.Context) []step {
	if s.endpoint == "" || s.namedHere(ctx) == nil {
		return s.afterAddSteps(false)
	}
	switch commandName(s.command) {
	case "du", "summary", "ls":
		return []step{
			{"then, to list it on this machine", programName + " inventory create SLUG"},
			{"then, to read it from that inventory", "retry your command without --live or --refresh"},
		}
	default:
		return nil
	}
}

// afterAddSteps explains how to retry a listing after adding its storage.
func (s *session) afterAddSteps(directoryBucket bool) []step {
	switch commandName(s.command) {
	case "du", "summary", "ls":
		if directoryBucket {
			return []step{{"to use a listing made elsewhere", programName + " inventory import --help"}}
		}
		retry := "retry your command"
		if refresh, _ := s.command.Flags().GetBool("refresh"); refresh {
			retry += " with --live in place of --refresh"
		}
		return []step{
			{"to read it live", retry},
			{"optional, for faster repeat or offline reads", programName + " inventory create SLUG"},
		}
	default:
		return nil
	}
}

// addDiskStep is the step that adds the disk of folder: storage add. Where
// the mount cannot be looked up, storage add cannot add the disk, and the
// step says so instead of naming it.
func addDiskStep(ctx context.Context, h host, folder string) step {
	place, err := localfs.LocatePath(ctx, folder, localfs.OpenedMountLocator())
	if err != nil || !place.Located {
		return step{"storage add cannot add its disk", "the mount it is on cannot be looked up on this machine"}
	}

	return step{"to add its disk", h.commandLine(programName+" storage add", folder)}
}

// addableFolder reports whether path is what storage add takes: an existing
// folder of this machine that no symbolic link leads to. A path that cannot
// be looked up is not one.
func addableFolder(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false
	}

	info, err := os.Lstat(path)

	return err == nil && info.IsDir()
}

// place places a machine's path among that machine's Filesystems by
// *Placing a machine's path* in api/v1/spec/api/schemas/FilesystemSettings.md:
// the Filesystem that holds it deepest, by its path or a firmlink's machine path.
func (s *session) place(ctx context.Context, at location) (location, error) {
	found, err := s.placements(ctx, at)
	if err != nil {
		return location{}, err
	}

	best := bestPlacement(found)
	if at.here {
		return s.placeHere(ctx, at, best)
	}
	if best == nil {
		printed := at.machinePath
		if !at.ownMachine {
			printed = string(at.machine.Slug) + ":" + at.machinePath
		}
		return location{}, s.notInFilesystem(ctx, printed, at.ownMachine)
	}

	return best.located(), nil
}

// placeHere places at, a path on the machine VARVE_MACHINE names, in best, the
// deepest of its Filesystems that holds it. With no best, the marker of its
// disk places it. A marker that names a Filesystem of another machine is
// refused.
func (s *session) placeHere(ctx context.Context, at location, best *placement) (location, error) {
	byMarker, err := s.markerHere(ctx, at)
	if err != nil {
		return location{}, err
	}
	switch {
	case best != nil:
		return best.located(), nil
	case byMarker != nil:
		return *byMarker, nil
	default:
		return location{}, s.notInFilesystem(ctx, at.machinePath, true)
	}
}

// scopeHere returns the scope of at. A path on the machine VARVE_MACHINE names
// stays unplaced, for the server to place, unless only the marker of its disk
// places it. A marker that names a Filesystem of another machine is refused.
func (s *session) scopeHere(ctx context.Context, at location) (location, error) {
	if !at.here {
		return at, nil
	}
	byMarker, err := s.markerHere(ctx, at)
	if err != nil || byMarker == nil {
		return at, err
	}
	found, err := s.placements(ctx, at)
	if err != nil {
		return location{}, err
	}
	if bestPlacement(found) != nil {
		return at, nil
	}
	return *byMarker, nil
}

// targetScope is what a TARGET scopes a query to: a path in a storage, spelled
// as its disk spells it, or a machine and an unplaced path on it.
type targetScope struct {
	at location
	// path is the path in at.storage, or on the machine. "" is the whole
	// machine.
	path string
}

// resolveScope returns the scope typed names. beforeSpelling, when not nil,
// runs before a storage's path is spelled: status learns the record's own
// machine there without reading the record.
func (s *session) resolveScope(ctx context.Context, typed typedTarget, beforeSpelling func(context.Context)) (targetScope, error) {
	at, err := s.locate(ctx, typed)
	if err == nil {
		at, err = s.scopeHere(ctx, at)
	}
	if err != nil {
		return targetScope{}, err
	}
	if at.storage == nil {
		return targetScope{at: at, path: at.machineScopePath()}, nil
	}
	if beforeSpelling != nil {
		beforeSpelling(ctx)
	}
	path, err := s.diskSpelling(ctx, at)
	return targetScope{at: at, path: path}, err
}

// markerHere is where the marker of the disk that holds at places it, nil when
// none does. A marker that names a Filesystem of another machine is
// MARKER_CONFLICT, with the details addStorage gives.
func (s *session) markerHere(ctx context.Context, at location) (*location, error) {
	byMarker, top, err := s.markedPath(ctx, at.machinePath)
	switch {
	case isCode(err, apierr.CodeStorageNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	settings := readStorageSettings(*byMarker.storage).filesystem
	if settings.MachineID == at.machine.ID {
		return &byMarker, nil
	}
	label := printable(s.rooted(ctx, *byMarker.storage).label())
	return nil, otherDiskConflict("other_machine", top, byMarker.storage,
		fmt.Sprintf("%s is on the disk whose marker %s names the Filesystem %s of the machine %s, not of this machine, %s",
			printablePath(at.machinePath), printablePath(markerFile(top)), label, printable(s.machineSlug(ctx, settings.MachineID)), printable(string(at.machine.Slug))),
		step{"to read it as recorded", s.app.commandLine(programName+" storage show", label)})
}

// bestPlacement is the placement that holds a machine's path deepest, a
// Filesystem's own path before a firmlink as deep; nil when none does.
func bestPlacement(found []placement) *placement {
	var best *placement
	for i := range found {
		p := &found[i]
		if best == nil || p.depth > best.depth || (p.depth == best.depth && p.top && !best.top) {
			best = p
		}
	}

	return best
}

// placement is a Filesystem that holds a machine's path: by its own path
// (top) or by a firmlink's machine path, which is depth components deep.
// rest is what follows that path, and path the machine's path in the
// Filesystem.
type placement struct {
	storage *apiv1.Storage
	depth   int
	path    string
	rest    string
	top     bool
}

// placements are the Filesystems of at's machine that hold its path, by
// their own path and by each firmlink, matched and counted by at's
// grammar.
func (s *session) placements(ctx context.Context, at location) ([]placement, error) {
	filesystems, err := s.recordFilesystems(ctx)
	if err != nil {
		return nil, err
	}

	return placementsAmong(filesystems, at), nil
}

// placementsAmong is placements among the given Filesystems.
func placementsAmong(filesystems []apiv1.Storage, at location) []placement {
	underMount, depth := placeUnder, components
	if at.posix {
		underMount, depth = placeUnderPOSIX, posixComponents
	}

	var found []placement
	for i := range filesystems {
		storage := &filesystems[i]
		settings := readStorageSettings(*storage).filesystem
		if settings == nil || settings.MachineID != at.machine.ID {
			continue
		}

		if rest, ok := underMount(settings.Path, at.machinePath); ok {
			found = append(found, placement{storage: storage, depth: depth(settings.Path), path: rest, rest: rest, top: true})
		}
		if settings.BootVolumeGroup == nil {
			continue
		}
		for _, link := range settings.BootVolumeGroup.Firmlinks {
			if rest, ok := underMount(link.MachinePath, at.machinePath); ok {
				found = append(found, placement{storage: storage, depth: depth(link.MachinePath), path: joinPath(link.FilesystemPath, rest), rest: rest})
			}
		}
	}

	return found
}

// located is the path p places.
func (p placement) located() location {
	return location{storage: p.storage, path: p.path}
}

// placeUnder reports whether a machine's path is at or under mount, a
// Filesystem's path or a firmlink's machine path, and what follows it.
// Both are spelled as mount's machine spells paths: by the rules of
// Windows when mount has a drive or a share, otherwise as placeUnderPOSIX
// spells them.
func placeUnder(mount, path string) (string, bool) {
	if fileuri.HasWindowsVolume(mount) {
		return storagepath.WindowsRelative(fileuri.CleanWindowsPath(mount), fileuri.CleanWindowsPath(path))
	}

	return placeUnderPOSIX(mount, path)
}

// placeUnderPOSIX is placeUnder with both spelled as POSIX paths, as
// written with empty components dropped, whatever mount's shape.
func placeUnderPOSIX(mount, path string) (string, bool) {
	if !strings.HasPrefix(path, "/") {
		return "", false
	}

	mount, path = cleanSlashPath(mount), cleanSlashPath(path)
	if path == mount {
		return "", true
	}

	return strings.CutPrefix(path, strings.TrimSuffix(mount, "/")+"/")
}

// posixComponents is the depth of a POSIX path: its components between
// "/", a \ being part of a name.
func posixComponents(path string) int {
	return len(strings.FieldsFunc(path, func(r rune) bool { return r == '/' }))
}

func joinPath(base, rest string) string {
	return filesystemPath(base + "/" + rest)
}

// bucketByURI finds the Bucket a Bucket URI names, and the key in it: the
// Bucket whose own URI the word is, or begins before a "/".
func (s *session) bucketByURI(ctx context.Context, typed typedTarget) (location, error) {
	buckets, err := s.listStorage(ctx, apiv1.StorageKindBucket)
	if err != nil {
		return location{}, err
	}

	var found []apiv1.Storage
	var key string
	for _, bucket := range buckets {
		rest, named := strings.CutPrefix(typed.word, bucket.URI)
		if named && rest != "" {
			rest, named = strings.CutPrefix(rest, "/")
		}
		if bucket.URI == "" || !named {
			continue
		}
		found, key = append(found, bucket), rest
	}

	switch len(found) {
	case 0:
		if anonymous, _ := s.command.Flags().GetBool("anonymous"); anonymous && publicReadCommand(s.command.Name()) {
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
// is not printed as typed, since a step never holds what may be a secret.
func (s *session) noSuchBucket(typed typedTarget) error {
	shown, kept := redacted(typed.word)
	failure := apierr.New(apierr.CodeStorageNotFound, printable(shown)+" names no Bucket of this record", map[string]any{"storage": shown})
	text := failureText{sentence: printablePath(shown) + " names no Bucket of this record"}

	parts := 1
	if protocol, _ := storage.ProtocolOfScheme(typed.scheme); protocol.NamespaceInAddress {
		parts = 2
	}
	address := strings.SplitN(typed.rest, "/", parts+1)
	bare := typed.scheme + "://" + strings.Join(address[:min(parts, len(address))], "/")
	if len(bare) <= kept {
		add := s.app.commandLine(programName+" storage add", bare)
		if typed.scheme == "s3" && add != untypable {
			add += " --s3-region REGION"
		}
		text.steps = []step{{"to add it", add}}
		directoryBucket := typed.scheme == "s3" && storage.IsDirectoryBucket(storage.BucketProviderS3, address[0])
		text.steps = append(text.steps, s.afterAddSteps(directoryBucket)...)
		if publicReadCommand(s.command.Name()) && kept == len(typed.word) && !directoryBucket {
			text.steps = append(text.steps, step{"to read a public Bucket once", s.app.commandLine(programName+" "+s.command.Name()+" --anonymous", typed.word)})
		}
	}

	return explained(failure, text)
}

// getRecord reads the record once a session.
func (s *session) getRecord(ctx context.Context) (*apiv1.Record, error) {
	if s.record != nil {
		return s.record, nil
	}

	response, err := s.client.GetRecordWithResponse(ctx, nil)
	if err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, unexpected(response.Status())
	}
	s.record, s.recordBody = response.JSON200, response.Body
	if machine := s.record.OwnMachine; machine != nil {
		s.machines[string(machine.ID)] = *machine
	}

	return s.record, nil
}

// getStorage reads a storage by slug or ID, and keeps it by ID.
func (s *session) getStorage(ctx context.Context, name string) (*apiv1.Storage, error) {
	if storage, ok := s.storages[name]; ok {
		return &storage, nil
	}

	response, err := s.client.GetStorageWithResponse(ctx, name)
	if err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, unexpected(response.Status())
	}
	s.storages[string(response.JSON200.ID)] = *response.JSON200

	return response.JSON200, nil
}

// getMachine returns the machine name, a slug or ID. It reads it unless this
// command has it by that ID.
func (s *session) getMachine(ctx context.Context, name string) (*apiv1.Machine, error) {
	if machine, ok := s.machines[name]; ok {
		return &machine, nil
	}
	_, machine, err := s.machineAnswer(ctx, name)
	return machine, err
}

// machineAnswer is getMachine's answer and its body. A slug is read again each
// time, as another client may give it to another machine meanwhile.
func (s *session) machineAnswer(ctx context.Context, name string) ([]byte, *apiv1.Machine, error) {
	if body, ok := s.machineBodies[name]; ok {
		machine := s.machines[name]
		return body, &machine, nil
	}
	response, err := s.client.GetMachineWithResponse(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	machine, err := answered(response.JSON200, response.Status())
	if err != nil {
		return nil, nil, err
	}
	s.machines[string(machine.ID)] = *machine
	if s.machineBodies == nil {
		s.machineBodies = map[string][]byte{}
	}
	s.machineBodies[string(machine.ID)] = response.Body
	return response.Body, machine, nil
}

// listStorage reads every storage of a kind, page by page.
func (s *session) listStorage(ctx context.Context, kind apiv1.StorageKind) ([]apiv1.Storage, error) {
	var (
		all    []apiv1.Storage
		cursor *string
	)
	for {
		params := &apiv1.ListStorageParams{Kind: &kind}
		if cursor != nil {
			params.Cursor = cursor
		}
		response, err := s.client.ListStorageWithResponse(ctx, params)
		if err != nil {
			return nil, err
		}
		if response.JSON200 == nil {
			return nil, unexpected(response.Status())
		}
		for _, storage := range response.JSON200.Items {
			s.storages[string(storage.ID)] = storage
		}
		all = append(all, response.JSON200.Items...)
		if response.JSON200.NextCursor == nil {
			return all, nil
		}
		cursor = response.JSON200.NextCursor
	}
}

// machineSlug is storageLabel for a machine: its slug.
func (s *session) machineSlug(ctx context.Context, id string) string {
	if machine, err := s.getMachine(ctx, id); err == nil {
		return string(machine.Slug)
	}

	return id
}

func isCode(err error, code apierr.Code) bool {
	var failure *apierr.Error
	return errors.As(err, &failure) && failure.Code() == code
}
