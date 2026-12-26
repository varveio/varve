// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/storage"
)

// The readers a Bucket can have, as the command line spells them.
const (
	readerClient = string(storage.ReaderClient)
	readerServer = string(storage.ReaderServer)
)

// ServeOptions are the settings of one `varve serve`.
type ServeOptions struct {
	// Socket is the Unix socket path, or empty for the default.
	Socket string
	// Listen is the loopback HOST:PORT of the TCP listener, or empty for none.
	Listen string
	// Authorities are the extra HOST[:PORT] names the TCP listener answers for.
	Authorities []string
	// ReadOnly serves the record read-only (server.Backend.ReadOnly).
	ReadOnly bool
	// DefaultBucketReader is the reader of a Bucket added without one: client or
	// server.
	DefaultBucketReader string
	// AllowImportFrom is the prefix under which clients may name a listing by
	// its address, or empty for none.
	AllowImportFrom string
	// Stderr receives the listener's address and token file path.
	Stderr io.Writer
	// Logger receives bounded diagnostics under --verbose and is nil otherwise.
	Logger *slog.Logger
}

func (a *app) newServeCommand(run func(context.Context, ServeOptions) error) *cobra.Command {
	var serveOptions ServeOptions
	command := &cobra.Command{
		Use:   "serve",
		Short: "Serve this machine's record to other programs",
		Args:  operands(nil, 0, false),
		RunE: func(command *cobra.Command, _ []string) error {
			if reader := serveOptions.DefaultBucketReader; reader != readerClient && reader != readerServer {
				return mistakef("--default-bucket-reader needs client or server, got %q", displayWord(reader))
			}
			if command.Flags().Changed("allow-import-from") {
				if serveOptions.ReadOnly {
					return mistake("--allow-import-from cannot be used with --read-only")
				}
				if err := a.grammar().refuseSignature(serveOptions.AllowImportFrom); err != nil {
					return err
				}
				if _, err := storage.ListingLocation(serveOptions.AllowImportFrom); err != nil {
					return mistakef("--allow-import-from needs s3://BUCKET, gs://BUCKET or az://ACCOUNT/CONTAINER, with or without a key prefix, got %q", displayWord(serveOptions.AllowImportFrom))
				}
			}
			serveOptions.Stderr = command.ErrOrStderr()
			if a.flags.verbose {
				serveOptions.Logger = slog.New(slog.NewTextHandler(serveOptions.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
			}
			err := run(command.Context(), serveOptions)
			var usage *UsageError
			if err == nil || errors.As(err, &usage) {
				return err
			}
			stderr := command.ErrOrStderr()
			var refusal *StartRefusal
			if errors.As(err, &refusal) {
				a.writeDiagnostic(stderr, "error", false, "", refusal.text(a.host), nil, nil)
				return errReported
			}
			a.writeDiagnostic(stderr, "error", false, "", failureText{sentence: printableError(err), printableSentence: true}, nil, nil)
			return errReported
		},
	}
	command.Flags().StringVar(&serveOptions.Socket, "socket", "", "Unix socket path")
	command.Flags().StringVar(&serveOptions.Listen, "listen", "", "also listen on this loopback HOST:PORT, guarded by the token")
	command.Flags().StringArrayVar(&serveOptions.Authorities, "allowed-host", nil, "extra HOST[:PORT] the TCP listener answers for, such as host.docker.internal (repeatable)")
	command.Flags().BoolVar(&serveOptions.ReadOnly, "read-only", false, "serve the record read-only")
	command.Flags().StringVar(&serveOptions.DefaultBucketReader, "default-bucket-reader", string(storage.DefaultBucketReader), "who reads a Bucket added without --reader: client or server")
	command.Flags().StringVar(&serveOptions.AllowImportFrom, "allow-import-from", "", "let clients import a listing by its address under this prefix")

	return command
}

// UsageError reports an invalid serve option before the server starts.
type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }

func (e *UsageError) Unwrap() error { return e.Err }

// StartRefusal is a server start refused before it opened the record,
// printed as its sentence and the steps under it (api/v1/spec/cli/errors.md,
// *Print a text error*).
type StartRefusal struct {
	Sentence string
	Steps    []StartStep
}

// StartStep is a step under a StartRefusal: its label, then Command, a
// command line of its first element as it is and each other word quoted
// for the shell, or Text when Command is empty.
type StartStep struct {
	Label   string
	Command []string
	Text    string
}

func (r *StartRefusal) Error() string { return r.Sentence }

func (r *StartRefusal) text(h host) failureText {
	text := failureText{sentence: r.Sentence}
	for _, s := range r.Steps {
		line := s.Text
		if len(s.Command) > 0 {
			line = h.commandLine(s.Command[0], s.Command[1:]...)
		}
		text.steps = append(text.steps, step{s.Label, line})
	}

	return text
}

// PrintablePath is path made safe for a terminal as the command line writes
// every path (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*), for a server's
// start-up lines.
func PrintablePath(path string) string {
	return printablePath(path)
}

type multiUnwrap interface {
	Unwrap() []error
}

// printableError is the text of err made printable. Each error that
// errors.Join joined stays on a line of its own; any other line break is
// escaped with the rest of the text.
func printableError(err error) string {
	joined, ok := err.(multiUnwrap)
	if !ok {
		return printable(err.Error())
	}

	var texts, lines []string
	for _, part := range joined.Unwrap() {
		texts = append(texts, part.Error())
		lines = append(lines, printableError(part))
	}
	if strings.Join(texts, "\n") != err.Error() {
		return printable(err.Error())
	}

	return strings.Join(lines, "\n")
}
