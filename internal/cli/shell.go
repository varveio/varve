// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/loopback"
)

// untypable is the text of a step whose command cannot be printed, since a
// word of it holds a character no command line here can carry
// (api/v1/spec/cli/errors.md).
const untypable = "no command can be printed, since it holds a character that cannot be typed here; -o json has it exactly"

// withheld is the text of a step that would repeat what a message masks. The step
// is left out whole (writeMessageText).
const withheld = ""

// carried reports whether command, the text of a step, is a command.
func carried(command string) bool {
	return command != untypable && command != withheld
}

// commandLine writes a step that is a command (api/v1/spec/cli/errors.md):
// fixed is the command's own words, printed as they are, and each word
// after it comes from the error or from what was typed, so it is printed
// as a shell reads one word. When a word cannot be so printed, the step is
// untypable in place of the command.
func (h host) commandLine(fixed string, words ...string) string {
	windows := h.windows
	var line strings.Builder
	line.WriteString(fixed)
	for i, word := range words {
		value := word
		flag, after, found := strings.Cut(word, "=")
		if found && strings.HasPrefix(word, "--") {
			value = after
		}
		query := found && flag == "--query" || i > 0 && words[i-1] == "--query"
		if !query && displayValue(value) != value {
			return withheld
		}
		quoted, ok := typedWord(word, windows)
		if !ok {
			return untypable
		}
		line.WriteByte(' ')
		line.WriteString(quoted)
	}

	return line.String()
}

// targetLine is commandLine of a command that names target, an operand
// as the user typed it, and then flags. Where target begins with "-", the
// flags come first and "--" before target, so that a shell's words are
// read as the same flags and operand.
func (h host) targetLine(fixed, target string, flags ...string) string {
	if strings.HasPrefix(target, "-") {
		return h.commandLine(fixed, slices.Concat(flags, []string{"--", target})...)
	}

	return h.commandLine(fixed, slices.Concat([]string{target}, flags)...)
}

// shellWord is typedWord of a word that holds no character printable
// replaces, such as a slug.
func shellWord(word string, windows bool) string {
	quoted, _ := typedWord(word, windows)
	return quoted
}

// typedWord prints word so that a shell reads it as that word exactly: as
// it is when it holds only ASCII letters, digits and _ @ % + = : , . / -,
// and otherwise inside single quotes, a single quote in it closing the
// quotes, escaped, and opening them again. On Windows a backslash is one
// of those characters. PowerShell words that need quoting or begin with @
// use double quotes. The stop-parsing token --% and words whose closing
// quote would follow a backslash are refused. Inside double quotes
// PowerShell still reads a $, a backquote or a double quotation mark
// (" “ ” „), so no word on Windows carries one and ok is false. A word
// with a character that printable replaces, or with bytes that are not
// UTF-8, is one $'…' word outside Windows; on Windows, and for a word that
// holds U+0000, no word can carry it, and ok is false.
func typedWord(word string, windows bool) (quoted string, ok bool) {
	switch {
	case strings.ContainsRune(word, 0), windows && strings.ContainsAny(word, powerShellActive):
		return "", false
	case strings.ContainsFunc(word, hostile), !utf8.ValidString(word):
		if windows {
			return "", false
		}
		return dollarWord(word), true
	case windows && word == "--%":
		return "", false
	case word != "" && !(windows && strings.HasPrefix(word, "@")) &&
		!strings.ContainsFunc(word, func(r rune) bool { return !plainShellRune(r, windows) }):
		return word, true
	case windows:
		if strings.HasSuffix(word, `\`) {
			return "", false
		}
		return `"` + word + `"`, true
	default:
		return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'", true
	}
}

// powerShellActive is what PowerShell reads inside double quotes as an
// expansion, an escape or their end.
const powerShellActive = "$`\"\u201c\u201d\u201e"

func plainShellRune(r rune, windows bool) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case strings.ContainsRune("_@%+=:,./-", r):
		return true
	case windows && r == '\\':
		return true
	default:
		return false
	}
}

// connected is steps with the flags that chose this run's connection, as
// typed (--endpoint, --token-file, --allow-http-host), put after the word
// varve of each step that is a command, so that the step reads or changes
// the same record (api/v1/spec/cli/errors.md). A setting from the
// environment is not repeated, since the shell that ran the command still
// has it. A flag that this connection does not use is not repeated either.
// Where a flag it uses may hold a secret, each step that is a command is
// withheld.
func (a *app) connected(command *cobra.Command, steps []step) []step {
	endpoint := a.endpointValue(command)
	scheme, _, _ := strings.Cut(endpoint, "://")
	sendsToken := strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")

	var flags []string
	secret := false
	if command.Flags().Changed("endpoint") {
		flags = append(flags, "--endpoint", endpoint)
		secret = redactedEndpoint(endpoint) != endpoint
	}
	if command.Flags().Changed("token-file") && sendsToken {
		flags = append(flags, "--token-file", a.flags.tokenFile)
		secret = secret || !a.namesTokenFile()
	}
	if host := plainHTTPHost(endpoint); host != "" && command.Flags().Changed("allow-http-host") && slices.Contains(a.flags.allowHTTPHosts, host) {
		flags = append(flags, "--allow-http-host", host)
	}
	if len(flags) == 0 {
		return steps
	}

	connection := a.commandLine(programName, flags...)
	if secret {
		connection = withheld
	}
	out := make([]step, len(steps))
	for i, s := range steps {
		if rest, isCommand := strings.CutPrefix(s.text, programName+" "); isCommand {
			s.text = connection + " " + rest
			if !carried(connection) {
				s.text = connection
			}
		}
		out[i] = s
	}

	return out
}

// namesTokenFile reports whether --token-file is the name of a token's file and
// not the token itself: a file by that name was read, or can be.
func (a *app) namesTokenFile() bool {
	if displayOperand(a.flags.tokenFile) != a.flags.tokenFile {
		return false
	}
	if !a.readTokenFile {
		_, err := loopback.ReadBearerTokenFile(a.flags.tokenFile)
		a.readTokenFile = err == nil
	}

	return a.readTokenFile
}

// plainHTTPHost is the host name an http endpoint is admitted by, as
// connectEndpoint matches it against --allow-http-host, or "" for any
// other endpoint.
func plainHTTPHost(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" {
		return ""
	}

	return parsed.Hostname()
}
