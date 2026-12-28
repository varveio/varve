// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"fmt"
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
	if err := g.refuseSignature(word); err != nil {
		return typedTarget{}, err
	}

	notATarget := mistakef("%q is not a TARGET", displayWord(word))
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
	case reservedHead(head), otherIDShape.MatchString(head):
		return typedTarget{}, notATarget
	case !idShape.MatchString(head) && !slugShape.MatchString(head):
		return typedTarget{}, notATarget
	}

	return typedTarget{word: word, form: formHeadRest, head: head, tail: tail}, nil
}

// reservedHead reports whether head belongs to the fixed v1 HEAD reservation
// list (api/v1/spec/cli/targets-forms.md#look-up-the-head). Newly reserved
// slugs (such as URI alias schemes added in a later minor release) are refused
// only when assigning a new slug, never as a TARGET HEAD, so existing storages
// with those slugs remain addressable as HEAD:REST (api/v1/spec/cli/stability.md).
func reservedHead(head string) bool {
	if _, scheme := storage.ProtocolOfScheme(head); scheme {
		return true
	}
	switch head {
	case "file", "varve", "http", "https", "ftp", "sftp", "ssh", "nfs", "smb", "hdfs", "abfs", "abfss":
		return true
	}
	return len(head) == 1 && head[0] >= 'a' && head[0] <= 'z'
}

// refuseSignature checks the literal query before the address is interpreted.
func (g grammar) refuseSignature(word string) error {
	prefix := uriShape.FindString(word)
	if prefix == "" || (g.windows && len(prefix) == len("c://")) {
		return nil
	}

	address, _, _ := strings.Cut(word, "#")
	_, query, _ := strings.Cut(address, "?")
	for member := range strings.SplitSeq(query, "&") {
		name, _, _ := strings.Cut(member, "=")
		switch strings.ToLower(name) {
		case "sig", "x-amz-signature", "x-goog-signature":
			return mistake("Remove the signature query from the address and try again.")
		}
	}

	return nil
}

// scheme reads the leading URI scheme, leaving a Windows drive for path parsing.
func (g grammar) scheme(word string) (string, error) {
	prefix := schemePrefix.FindString(word)
	scheme := strings.TrimSuffix(prefix, "://")
	if g.windows && len(scheme) == 1 {
		return "", nil
	}

	if _, bucket := storage.ProtocolOfScheme(scheme); bucket || scheme == "" || scheme == "file" {
		return scheme, nil
	}
	if _, _, alias := storage.ProtocolOfAlias(scheme); alias {
		return scheme, nil
	}

	return "", mistakef("%s has a scheme Varve does not read", displayWord(word))
}

// displayWord is an operand as a message, a detail or a step prints it:
// user information masked in a word that begins with a scheme of any case and ://,
// and any other word as it was typed.
func displayWord(word string) string {
	shown, _ := redacted(word)
	return shown
}

// redacted masks only user information in the authority of a scheme word.
func redacted(word string) (shown string, kept int) {
	if !uriShape.MatchString(word) {
		return word, len(word)
	}

	scheme, rest, _ := strings.Cut(word, "://")
	start := len(scheme) + len("://")
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		return word[:start] + "[redacted]" + rest[at:], start
	}

	return word, len(word)
}

func (s *session) traceTarget(word, names string) {
	if s.app.verbose() {
		fmt.Fprintf(s.command.ErrOrStderr(), "verbose: target %s is %s\n", printable(displayWord(word)), printable(names))
	}
}

// requestShown limits the trace to the API operation path and its query,
// without the handle of a drop-off.
func (a *app) requestShown(u *url.URL, directory string) string {
	operation, ok := strings.CutPrefix(u.EscapedPath(), directory)
	if !ok || !strings.HasSuffix(directory, "/api/v1/") {
		return "[redacted]"
	}

	path := "/api/v1/" + operation
	if u.ForceQuery || u.RawQuery != "" {
		return path + "?" + handleInQuery.ReplaceAllString(u.RawQuery, "${1}[redacted]")
	}

	return path
}

// handleInQuery is a drop-off's handle in an escaped query.
var handleInQuery = regexp.MustCompile(`((?:^|&)handle=)[^&]*`)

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

		return newFailure(apierr.CodeInvalidPath, map[string]any{"path": word, "reason": "dotdot_across_link"}, sentence,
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
