// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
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
	notUTF8 := mistakef("%q is not a TARGET: its path is not UTF-8", displayOperand(word))
	if !utf8.ValidString(word) {
		if err := g.refuseTargetAddress(word); err != nil {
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
		return typedTarget{}, mistakef("VARVE_PATH_MAP: %s maps to %q, which is not a TARGET", displayPath(typed.local), displayOperand(mapped))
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

// shownAddress is address without what may be a credential in the address of a
// public read, which is as it was typed, and without a store's token.
func (r resolved) shownAddress() string {
	if r.public != nil {
		return displayWord(r.address())
	}

	return redactStoreToken(r.address())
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
		s.traceTarget(typed.word, target.shownAddress())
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
