// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
)

// The forms a TARGET is read in (api/v1/spec/cli/targets-forms.md#choose-the-target-form),
// in this order: the first form that fits decides, and nothing in the record
// changes which form a word has.
type targetForm int

const (
	// formURI begins s3://, gs://, az:// or file://.
	formURI targetForm = iota + 1
	// formLocal is a path on this machine.
	formLocal
	// formHeadRest is HEAD:REST, HEAD naming a Filesystem, a Bucket or a
	// machine.
	formHeadRest
)

// typedTarget is a TARGET as it was typed, read by its form alone.
type typedTarget struct {
	word string
	form targetForm

	// scheme and rest are a URI's scheme and what follows its "//".
	scheme string
	rest   string

	// local is a path on this machine, absolute and clean. windows is
	// whether it was read and cleaned by the Windows grammar.
	local   string
	windows bool

	// unmapped is the path on this machine the word was read as, before
	// the path map made another target of it; empty in any other form.
	unmapped string

	// head and tail are the two halves of HEAD:REST.
	head string
	tail string
}

var (
	idShape      = regexp.MustCompile(`^(fs|bk|mch)_[0-9a-v]{19}[0g]$`)
	otherIDShape = regexp.MustCompile(`^(ca|inv)_[0-9a-v]{19}[0g]$`)
	slugShape    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)
	schemePrefix = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://`)
	uriShape     = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)
)

// grammar is what reading a target depends on besides the word: the
// platform, and the working directory, which is read only for a relative
// path on this machine.
type grammar struct {
	windows    bool
	workingDir func() (string, error)
}

// read reads word by its form. A word that can be no target is a mistake
// of the command line.
func (g grammar) read(word string) (typedTarget, error) {
	return g.readOperand(word, false)
}

func (g grammar) readOperand(word string, writing bool) (typedTarget, error) {
	if err := g.refuseTargetAddress(word); err != nil {
		return typedTarget{}, err
	}

	notATarget := mistakef("%q is not a TARGET", displayOperand(word))
	if word == "" {
		return typedTarget{}, notATarget
	}

	scheme, err := g.scheme(word)
	if err != nil {
		return typedTarget{}, err
	}
	if scheme != "" {
		rest := word[len(scheme)+len("://"):]
		typed := typedTarget{word: word, form: formURI, scheme: scheme, rest: rest}
		if scheme == "file" {
			local, err := g.fileURIPath(word, rest)
			if err != nil {
				return typedTarget{}, err
			}
			typed.local = local
			typed.windows = g.windows
		}
		return typed, nil
	}

	colon := strings.IndexByte(word, ':')
	separator := strings.IndexByte(word, '/')
	if g.windows {
		if backslash := strings.IndexByte(word, '\\'); backslash >= 0 && (separator < 0 || backslash < separator) {
			separator = backslash
		}
	}
	isLocal := colon < 0 || (separator >= 0 && separator < colon) || (g.windows && fileuri.HasWindowsDrive(word))
	if isLocal {
		local, err := g.nativePath(word, writing)
		if err != nil {
			return typedTarget{}, err
		}
		return typedTarget{word: word, form: formLocal, local: local, windows: g.windows}, nil
	}

	head, tail := word[:colon], word[colon+1:]
	switch {
	case tail == "" && len(head) == 1 && fileuri.IsDriveLetter(head[0]):
		return typedTarget{}, mistakef("no storage can be called %q: single letters are reserved for Windows drives", head)
	case storage.ReservedTargetHead(head), otherIDShape.MatchString(head):
		return typedTarget{}, notATarget
	case !idShape.MatchString(head) && !slugShape.MatchString(head):
		return typedTarget{}, notATarget
	}

	return typedTarget{word: word, form: formHeadRest, head: head, tail: tail}, nil
}

var (
	// explicitPath is the start of a word that says it is a path: ./, ../ or one
	// slash.
	explicitPath = regexp.MustCompile(`^(?:\.{1,2}/|/[^/])`)

	// A NAME:SECRET@ at the start of a text, and one after two slashes. SECRET may
	// have a / or an @ of its own.
	credentialFirst       = regexp.MustCompile(`(?s)^[^/:]+:.+@`)
	credentialAfterDouble = regexp.MustCompile(`(?s)//[^/:]+:.+@`)
)

// mistypedAddress is word without what may be a secret, when word is an address
// that lost the colon of its scheme, or has a credential where a path has none
// (api/v1/spec/cli/targets-uris.md#refuse-an-address-without-its-colon), and empty
// for any other. scheme, in lower case, is the one to suggest, and is empty where
// word may have had another. Only a word that reads as a local path is one: no
// HEAD:REST is, nor a word that begins as a path does.
func mistypedAddress(word string) (shown, scheme string) {
	head, _, slash := strings.Cut(word, "/")
	if !slash || strings.Contains(head, ":") || explicitPath.MatchString(word) {
		return "", ""
	}

	// No address begins varve://.
	if first := strings.ToLower(head); len(first) > 1 && first != "varve" && storage.ReservedSlug(first) {
		rest := strings.TrimLeft(word[len(head):], "/")
		before := strings.TrimSuffix(word, rest)
		if len(before) >= len(head+"//") {
			return before + "[redacted]", first
		}
		if credentialFirst.MatchString(rest) {
			return before + "[redacted]", ""
		}
	}
	if found := credentialAfterDouble.FindStringIndex(word); found != nil {
		return word[:found[0]] + "//[redacted]", ""
	}

	return "", ""
}

// refuseAddress refuses, before it is interpreted, a mistypedAddress, and an
// address with a signed URL's query. An address begins with a scheme, or with a
// reserved word and a colon: s3:/BUCKET/KEY has lost a slash and names nothing
// else. path reports whether the operand may be a local path.
func (g grammar) refuseAddress(word string, path bool) error {
	if shown, scheme := mistypedAddress(word); shown != "" {
		mistyped := &usageError{sentence: fmt.Sprintf("%q may hold a credential, so it is not read as a path", shown)}
		if scheme != "" {
			mistyped.sentence = fmt.Sprintf("%q has no colon after its scheme: an address begins %s://[redacted]", shown, scheme)
		}
		if path {
			mistyped.steps = []step{{"to name a local folder", "type it with ./ before it, or its full path"}}
		}
		return mistyped
	}

	scheme, _, colon := strings.Cut(word, ":")
	if g.windows && len(scheme) == 1 {
		return nil
	}
	if !uriShape.MatchString(word) && !(colon && len(scheme) > 1 && storage.ReservedTargetHead(strings.ToLower(scheme))) {
		return nil
	}
	if storage.SignedAddress(word) {
		return mistake("Remove the signature query from the address and try again.")
	}

	return nil
}

// refuseTargetAddress is refuseAddress for a TARGET, which can name a key that
// has such text of its own by its storage.
func (g grammar) refuseTargetAddress(word string) error {
	err := g.refuseAddress(word, true)
	if usage, ok := errors.AsType[*usageError](err); ok && usage.steps == nil {
		usage.steps = []step{{"to name a key that holds this text", "type STORAGE:KEY, as in archive:report?token=x"}}
	}
	return err
}

// scheme reads the leading URI scheme, leaving a Windows drive for path parsing.
func (g grammar) scheme(word string) (string, error) {
	prefix := schemePrefix.FindString(word)
	scheme := strings.TrimSuffix(prefix, "://")
	if g.windows && len(scheme) == 1 {
		return "", nil
	}

	if _, _, bucket := storage.ProtocolOrAlias(scheme); bucket || scheme == "" || scheme == "file" {
		return scheme, nil
	}
	if _, remote := storage.TreeProtocolForScheme(scheme); remote {
		return scheme, nil
	}

	return "", mistakef("%s has a scheme Varve does not read", displayWord(word))
}

// displayWord is an operand as a message, a detail or a step prints it: with
// what may be a credential in an address masked (redacted), and any other word as
// it was typed.
func displayWord(word string) string {
	shown, _ := redacted(word)
	return shown
}

// redacted is storage.RedactAddress, which also masks the token of a Vercel Blob
// store wherever in word it is: how word prints, and how much of it precedes a mask.
func redacted(word string) (shown string, kept int) {
	shown, kept = storage.RedactAddress(word)
	if token := storeToken.FindStringIndex(shown); token != nil {
		return redactStoreToken(shown), min(kept, token[0])
	}

	return shown, kept
}

// storeToken is the token of a Vercel Blob store, which begins as no other text
// does.
var storeToken = regexp.MustCompile(`vercel_blob_rw_[0-9A-Za-z_%-]*`)

// redactStoreToken is text with each token of a Vercel Blob store in it masked.
func redactStoreToken(text string) string {
	return storeToken.ReplaceAllString(text, "[redacted]")
}

// displayOperand is displayWord of a word typed where a name or a path belongs: an
// operand, a path of register -f, VARVE_MACHINE or a part of VARVE_PATH_MAP. It
// also masks the NAME:SECRET@ such a word begins with where NAME can be no slug or
// ID, as an access key or an email address cannot. A single letter may be a drive of
// Windows, and a scheme before a slash begins an address, or a path after file. A
// mistypedAddress is masked too.
func displayOperand(word string) string {
	if shown, _ := mistypedAddress(word); shown != "" {
		return shown
	}
	name, rest, _ := strings.Cut(word, ":")
	at := strings.LastIndexByte(rest, '@')
	named := slugShape.MatchString(name) || storage.ReservedSlug(strings.ToLower(name))
	if strings.EqualFold(name, "file") {
		named = strings.HasPrefix(rest, "/")
	}
	if at <= 0 || named || strings.Contains(name, "/") || strings.HasPrefix(rest, " ") {
		return displayWord(word)
	}

	return displayWord("[redacted]" + rest[at:])
}

// displayPart is part, which a separator cut from whole, as a message prints it:
// whole as displayOperand prints it where the separator may have cut a secret.
func displayPart(whole, part string) string {
	if shown := displayOperand(whole); shown != whole && strings.Contains(part, ":") {
		return shown
	}

	return displayOperand(part)
}

// displayValue is the value of a flag as displayOperand prints it, and of a KEY=VALUE
// each side.
func displayValue(value string) string {
	key, after, found := strings.Cut(value, "=")
	if !found || strings.ContainsAny(key, ":/") {
		return displayOperand(value)
	}

	return displayOperand(key) + "=" + displayOperand(after)
}

// displayPath is a path on this machine without the NAME:SECRET@ that
// displayOperand hides at the start of one of its names.
func displayPath(path string) string {
	for i := range len(path) {
		if path[i] != '/' && path[i] != '\\' {
			continue
		}
		if name := path[i+1:]; displayOperand(name) != name {
			return path[:i+1] + displayOperand(name)
		}
	}

	return path
}

// hiddenPart is what displayOperand leaves out of word, empty where it prints
// all of it.
func hiddenPart(word string) string {
	shown := displayOperand(word)
	if shown == word {
		return ""
	}
	before, after, _ := strings.Cut(shown, "[redacted]")

	return strings.TrimSuffix(strings.TrimPrefix(word, before), after)
}

func (s *session) traceTarget(word, names string) {
	if s.app.verbose() {
		writeTrace(s.command.ErrOrStderr(), "target "+displayOperand(word)+" is "+names)
	}
}

// writeTrace writes a --verbose line.
func writeTrace(stderr io.Writer, line string) {
	fmt.Fprintf(stderr, "verbose: %s\n", printable(redactStoreToken(line)))
}

// requestShown limits the trace to the API operation path and its query,
// without the handle of a drop-off and what may be a credential in a typed word.
func (a *app) requestShown(u *url.URL, directory string) string {
	operation, ok := strings.CutPrefix(u.EscapedPath(), directory)
	if !ok || !strings.HasSuffix(directory, "/api/v1/") {
		return "[redacted]"
	}

	path := "/api/v1/" + handleInPath.ReplaceAllString(operation, "${1}[redacted]")
	path = tagKeyInPath.ReplaceAllStringFunc(path, func(segment string) string {
		key := strings.TrimPrefix(segment, "/tag-keys/")
		return "/tag-keys/" + escapedShown(key, url.PathUnescape, url.PathEscape, displayOperand)
	})
	if u.ForceQuery || u.RawQuery != "" {
		path += "?" + queryShown(u.RawQuery)
	}

	return path
}

// queryShown is an escaped query without what may be a credential in the words that
// were typed for its parameters. A path is as the target line above it says.
func queryShown(query string) string {
	members := strings.Split(query, "&")
	for i, member := range members {
		name, escaped, _ := strings.Cut(member, "=")
		shown := displayValue
		switch name {
		case "path", "under_path", "prefix", "location":
			continue
		case "uri":
			shown = displayWord
		case "query":
			shown = termsShown
		}
		members[i] = name + "=" + escapedShown(escaped, url.QueryUnescape, url.QueryEscape, shown)
	}

	return strings.Join(members, "&")
}

// escapedShown is an escaped word of a request as shown prints it, and as it was
// sent where shown changes nothing.
func escapedShown(escaped string, unescape func(string) (string, error), escape, shown func(string) string) string {
	word, err := unescape(escaped)
	if err == nil && shown(word) == word {
		return escaped
	}

	return strings.ReplaceAll(escape(shown(word)), escape("[redacted]"), "[redacted]")
}

// termsShown is the text of a query with each of its words, in quotes or not, as
// displayOperand prints it, and so the value after a field and a colon.
func termsShown(query string) string {
	return queryTerm.ReplaceAllStringFunc(query, func(term string) string {
		if quoted, found := strings.CutPrefix(term, `"`); found {
			return `"` + displayOperand(quoted)
		}
		if field, value, found := strings.Cut(term, ":"); found && displayOperand(term) == term {
			return field + ":" + displayOperand(value)
		}
		return displayOperand(term)
	})
}

// handleInPath is a drop-off's handle in the escaped path of an operation.
var handleInPath = regexp.MustCompile(`(/drop-offs/)[^/]+`)

// tagKeyInPath is a tag key in the escaped path of an operation.
var tagKeyInPath = regexp.MustCompile(`/tag-keys/[^/]+`)

// queryTerm is a word of a query's text: from a quote to the one that ends it, or
// between spaces, parentheses and quotes.
var queryTerm = regexp.MustCompile(`"(?:[^"\\]|\\.)*"?|[^\s()"]+`)

// absolute makes a path on this machine absolute against the working
// directory as the system resolves it, then removes ".", "..", empty
// components and a separator at the end as text. No link in what was
// typed is followed.
func (g grammar) absolute(path string) (string, error) {
	return g.nativePath(path, false)
}

func (g grammar) nativePath(word string, writing bool) (string, error) {
	base, tail, err := g.pathStart(word)
	if err != nil {
		return "", err
	}

	clean := cleanSlashPath(base + "/" + tail)
	if g.windows {
		clean = fileuri.CleanWindowsPath(base + `\` + tail)
	}
	if writing && strings.Contains(tail, "..") {
		parts := strings.Split(tail, "/")
		if g.windows {
			parts = fileuri.WindowsComponents(tail)
		}
		if err := rejectDotDotAfterLink(word, base, clean, parts, os.Lstat); err != nil {
			return "", err
		}
	}

	return clean, nil
}

// pathStart separates the physical starting directory from the still-typed
// components. A relative word starts at the physical working directory.
func (g grammar) pathStart(word string) (base, tail string, err error) {
	if g.windows {
		return g.windowsPathStart(word)
	}
	if g.isAbsolute(word) {
		return "/", word, nil
	}

	dir, err := g.workingDir()
	if err != nil {
		return "", "", fmt.Errorf("read the working directory: %w", err)
	}
	return dir, word, nil
}

// windowsPathStart preserves the distinction between a full volume path, a
// path rooted on the current volume, and a path relative to its current
// folder. Only the current drive's working folder is known here.
func (g grammar) windowsPathStart(path string) (base, tail string, err error) {
	volume, rest := fileuri.WindowsVolume(path)
	if !fileuri.ValidWindowsPath(path, volume, rest) {
		return "", "", mistakef("ambiguous Windows path")
	}
	if fileuri.IsWindowsAbsolute(path) {
		return volume + `\`, rest, nil
	}
	if len(path) > 1 && fileuri.IsWindowsSeparator(rune(path[0])) && fileuri.IsWindowsSeparator(rune(path[1])) {
		return "", "", mistakef("%q is not a TARGET: a network path names a server and a share, \\\\server\\share\\…", path)
	}

	dir, err := g.workingDir()
	if err != nil {
		return "", "", fmt.Errorf("read the working directory: %w", err)
	}
	dirVolume, _ := fileuri.WindowsVolume(dir)

	switch {
	case volume != "" && fileuri.FoldVolume(volume) != fileuri.FoldVolume(dirVolume):
		return "", "", mistakef("%s is relative to the current folder of drive %s, which is not known here; give the whole path, %s\\…", path, volume, volume)
	case rest != "" && fileuri.IsWindowsSeparator(rune(rest[0])):
		return dirVolume + `\`, rest, nil
	default:
		return dir, rest, nil
	}
}

// rejectDotDotAfterLink only needs to look as far as the last "..".
// Each lookup stops at the component itself, and the walk stops at the
// first link or when a component cannot be inspected.
func rejectDotDotAfterLink(word, base, clean string, parts []string, lstat func(string) (os.FileInfo, error)) error {
	lastParent := len(parts) - 1
	for lastParent >= 0 && parts[lastParent] != ".." {
		lastParent--
	}
	for _, part := range parts[:max(0, lastParent)] {
		switch part {
		case "", ".":
			continue
		case "..":
			base = filepath.Dir(base)
			continue
		}

		base = filepath.Join(base, part)
		info, err := lstat(base)
		var sentence string
		switch {
		case err != nil:
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return nil
			}
			reason := err
			var lookup *fs.PathError
			if errors.As(err, &lookup) {
				reason = lookup.Err
			}
			sentence = fmt.Sprintf("%s has a .. after %s, which could not be checked for a link: %s; as text it is %s", word, base, reason, clean)
		case info.Mode()&os.ModeSymlink != 0 || pathJunction(base, info.Mode()):
			sentence = fmt.Sprintf("%s has a .. after the symbolic link %s; without following the link it is %s", word, base, clean)
		default:
			continue
		}
		// The folders it names repeat the word.
		shown := displayOperand(word)
		if shown == word {
			shown = displayPath(word)
		}
		if shown != word {
			sentence = shown + " has a .. after a symbolic link, or after a name that could not be checked for one"
		}

		return newFailure(apierr.CodeInvalidPath, map[string]any{"path": shown, "reason": "dotdot_across_link"}, sentence,
			step{"to name the folder you mean", "type its path without .."})
	}

	return nil
}

func (g grammar) isAbsolute(path string) bool {
	if g.windows {
		return fileuri.IsWindowsAbsolute(path)
	}

	return strings.HasPrefix(path, "/")
}

// fileURIPath is the absolute path a file:// URI names, clean: file:///abs
// is /abs, and on Windows file:///C:/abs is C:\abs. A URI whose path is
// not absolute is a mistake of the command line, never read against the
// working directory.
func (g grammar) fileURIPath(word, rest string) (string, error) {
	path := rest
	if g.windows && len(path) > 1 && path[0] == '/' && fileuri.HasWindowsDrive(path[1:]) {
		path = path[1:]
	}
	if !g.isAbsolute(path) {
		return "", mistakef("%q is not a TARGET: a file:// URI names an absolute path, file:///…", displayWord(word))
	}

	return g.absolute(path)
}

// cleanSlashPath cleans an absolute /-separated path as text.
func cleanSlashPath(path string) string {
	var kept []string
	for _, component := range strings.Split(path, "/") {
		switch component {
		case "", ".":
		case "..":
			if len(kept) > 0 {
				kept = kept[:len(kept)-1]
			}
		default:
			kept = append(kept, component)
		}
	}

	return "/" + strings.Join(kept, "/")
}

// physicalWorkingDir is the working directory as `pwd -P` prints it: the
// process's own, with every link in it resolved.
func physicalWorkingDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	return resolveWorkingDirectory(dir)
}

// address writes a path of a storage as a TARGET, slug:path, the root as
// slug:.
func address(slug, path string) string {
	return slug + ":" + path
}

// filesystemPath drops empty components and a / at the end, as a
// Filesystem's path inside it has none.
func filesystemPath(rest string) string {
	var kept []string
	for _, component := range strings.Split(rest, "/") {
		if component != "" {
			kept = append(kept, component)
		}
	}

	return strings.Join(kept, "/")
}
