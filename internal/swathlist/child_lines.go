// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	swath "github.com/varveio/swath/command"
	swathlocal "github.com/varveio/swath/source/local"
)

// ErrListingLost is a listing child that ended without saying how its
// listing ended: its lines stopped before the end line, or one of them is
// not a listing message. Such a listing never reads as one that completed.
var ErrListingLost = errors.New("the listing child ended without saying how its listing ended")

// ListingEnd is how a listing child said its listing ended.
type ListingEnd struct {
	// VolumeID is the identity observed on the root of a completed local listing.
	VolumeID *swathlocal.VolumeID

	// Result is swath's result of the listing. Of a resume
	// (ByCommandLine) only ExitCode is known.
	Result swath.ListResult

	// Err is nil for a listing that completed. Otherwise its message is
	// the one swath gave, and it matches with errors.Is each of swath's
	// stable reasons (listingReasons) that the child's error matched.
	Err error

	// ByCommandLine is a resume, which the child runs through swath's
	// command line (resumeByCommandLine): its outcome is in its report.
	ByCommandLine bool
}

// listingReasons are swath's stable reasons a listing's error carries from
// the child to the parent, by the name its end line gives each.
var listingReasons = []struct {
	name   string
	reason error
}{
	{name: "output_in_use", reason: swath.ErrOutputInUse},
	{name: "source_not_found", reason: swath.ErrSourceNotFound},
	{name: "source_denied", reason: swath.ErrSourceDenied},
	{name: "usage", reason: swath.ErrUsage},
}

// maxLineBytes is the longest line, its newline included, that a parent
// reads of its child (readEnd). A progress line is under a KiB; an end
// line's message is at most maxEndMessage bytes, which JSON's escapes
// make at most six times longer.
const maxLineBytes = 1 << 20

// maxEndMessage is the most bytes of swath's error message that a child's
// end line gives (endLineOf).
const maxEndMessage = 64 << 10

// errLineTooLong is a child's line longer than maxLineBytes.
var errLineTooLong = fmt.Errorf("a line longer than %d bytes", maxLineBytes)

// childLine is one line a listing child writes on its standard output: its
// listing's progress, or, last, how its listing ended.
type childLine struct {
	Progress *swath.ListProgress `json:"progress,omitempty"`
	End      *endLine            `json:"end,omitempty"`
}

// endLine is ListingEnd as a child's last line gives it.
type endLine struct {
	VolumeID      *swathlocal.VolumeID `json:"volume_id,omitempty"`
	Status        swath.ListStatus     `json:"status"`
	Class         string               `json:"class"`
	Cause         string               `json:"cause,omitempty"`
	ExitCode      int                  `json:"exit_code"`
	Resumable     bool                 `json:"resumable"`
	Complete      bool                 `json:"complete"`
	Reasons       []string             `json:"reasons,omitempty"`
	Message       string               `json:"message,omitempty"`
	ByCommandLine bool                 `json:"by_command_line,omitempty"`
}

// importEndLineOf is the end line of a report conversion swath.Import ended
// with result and err. Report conversions are never resumable.
func importEndLineOf(result swath.ImportResult, err error) *endLine {
	return endLineOf(swath.ListResult{
		Status:    result.Status,
		Class:     result.Class,
		Cause:     result.Cause,
		ExitCode:  result.ExitCode,
		Resumable: false,
		Complete:  result.Complete,
	}, err)
}

// endLineOf is the end line of a listing swath.List ended with result and
// err, its message cut to maxEndMessage bytes (capMessage).
func endLineOf(result swath.ListResult, err error) *endLine {
	line := &endLine{
		Status:    result.Status,
		Class:     result.Class,
		Cause:     result.Cause,
		ExitCode:  result.ExitCode,
		Resumable: result.Resumable,
		Complete:  result.Complete,
	}
	if err == nil {
		return line
	}

	line.Message = capMessage(err.Error())
	for _, known := range listingReasons {
		if errors.Is(err, known.reason) {
			line.Reasons = append(line.Reasons, known.name)
		}
	}
	return line
}

// capMessage is message cut to at most maxEndMessage bytes, at the start
// of a character, with an ellipsis after a cut.
func capMessage(message string) string {
	if len(message) <= maxEndMessage {
		return message
	}
	cut := maxEndMessage - len("…")
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut] + "…"
}

// listingEnd is the ListingEnd the line gives.
func (line *endLine) listingEnd() ListingEnd {
	end := ListingEnd{
		Result: swath.ListResult{
			Status:    line.Status,
			Class:     line.Class,
			Cause:     line.Cause,
			ExitCode:  line.ExitCode,
			Resumable: line.Resumable,
			Complete:  line.Complete,
		},
		ByCommandLine: line.ByCommandLine,
		VolumeID:      line.VolumeID,
	}
	if line.Status == swath.ListCompleted || line.ByCommandLine {
		return end
	}

	failure := &listingError{message: line.Message}
	for _, known := range listingReasons {
		for _, name := range line.Reasons {
			if name == known.name {
				failure.reasons = append(failure.reasons, known.reason)
			}
		}
	}
	end.Err = failure
	return end
}

// listingError is the error of a listing that did not complete, as its
// child's end line gave it.
type listingError struct {
	message string
	reasons []error
}

func (failure *listingError) Error() string {
	return failure.message
}

// Unwrap returns swath's reasons the listing's error matched.
func (failure *listingError) Unwrap() []error {
	return failure.reasons
}

// lineWriter writes a child's lines. Once a write fails, as it does when
// the parent has gone, it writes nothing more and the listing goes on.
type lineWriter struct {
	output io.Writer
	failed bool
}

func (writer *lineWriter) write(line childLine) {
	if writer.failed {
		return
	}
	content, err := json.Marshal(line)
	if err == nil {
		_, err = writer.output.Write(append(content, '\n'))
	}
	writer.failed = err != nil
}

// readEnd reads the lines of a child asked for a resume (resume) or a
// fresh listing until its end line and returns how its listing ended.
// Lines that stop before the end line, a last line cut off before its
// newline included, or a line that is not a listing message of the
// listing asked for, are an error matching ErrListingLost. A line longer
// than maxLineBytes is one that is not a listing message, refused as soon
// as that many bytes of it without a newline have been read.
func readEnd(lines io.Reader, resume bool) (ListingEnd, error) {
	reader := &lineReader{source: lines}
	for {
		content, err := reader.readLine()
		if errors.Is(err, errLineTooLong) {
			return ListingEnd{}, fmt.Errorf("%w: %w: %w", ErrListingLost, errNotAMessage, err)
		}
		if errors.Is(err, io.EOF) {
			if len(content) > 0 {
				return ListingEnd{}, fmt.Errorf("%w: its last line was cut off", ErrListingLost)
			}
			return ListingEnd{}, fmt.Errorf("%w: its lines stopped before the end line", ErrListingLost)
		}
		if err != nil {
			return ListingEnd{}, fmt.Errorf("%w: %w", ErrListingLost, err)
		}

		line, err := decodeLine(content, resume)
		if err != nil {
			return ListingEnd{}, fmt.Errorf("%w: %w: %w", ErrListingLost, errNotAMessage, err)
		}
		if line.End != nil {
			return line.End.listingEnd(), nil
		}
	}
}

// lineReader reads a child's lines of at most maxLineBytes each. Unlike
// bufio.Reader.ReadSlice, which waits for a newline or a full buffer, it
// returns from each read that leaves a line without a newline at the bound,
// so a child that stops writing just past it is refused at once.
type lineReader struct {
	source io.Reader

	// buffer holds pending, the bytes read and not yet returned, at its
	// start once readLine has begun; it grows to at most maxLineBytes.
	buffer  []byte
	pending []byte
	err     error
}

// readLine returns the next line, its newline included, valid until the
// next call. A line without its newline comes with the error that ended
// the reads, and one of maxLineBytes bytes without a newline is
// errLineTooLong.
func (reader *lineReader) readLine() ([]byte, error) {
	if reader.buffer == nil {
		reader.buffer = make([]byte, 0, 4<<10)
	}
	reader.pending = append(reader.buffer[:0], reader.pending...)
	scanned := 0
	for {
		if i := bytes.IndexByte(reader.pending[scanned:], '\n'); i >= 0 {
			end := scanned + i + 1
			line := reader.pending[:end]
			reader.pending = reader.pending[end:]
			return line, nil
		}
		if len(reader.pending) >= maxLineBytes {
			return nil, errLineTooLong
		}
		if reader.err != nil {
			line := reader.pending
			reader.pending = nil
			return line, reader.err
		}

		scanned = len(reader.pending)
		if scanned == cap(reader.pending) {
			reader.buffer = append(make([]byte, 0, min(2*cap(reader.pending), maxLineBytes)), reader.pending...)
			reader.pending = reader.buffer
		}
		n, err := reader.source.Read(reader.pending[scanned:cap(reader.pending)])
		reader.pending = reader.pending[:scanned+n]
		reader.err = err
	}
}

// errNotAMessage is a child's line that is not a listing message; with it
// readEnd's error is a child that cannot be read, not one whose lines
// stopped.
var errNotAMessage = errors.New("a line that is not a listing message")

// decodeLine decodes one line of a child asked for a resume (resume) or a
// fresh listing: exactly one JSON value, refusing a member it does not
// know, that is either progress or an end, never both. An end is
// ByCommandLine exactly when the child was asked for a resume, never as
// the child says otherwise: a fresh listing's end has one of swath's
// statuses; a resume's has none, as its outcome is in its report.
func decodeLine(content []byte, resume bool) (childLine, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var line childLine
	if err := decoder.Decode(&line); err != nil {
		return childLine{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return childLine{}, errors.New("more than one value")
	}

	switch {
	case line.Progress == nil && line.End == nil:
		return childLine{}, errors.New("neither progress nor an end")
	case line.Progress != nil && line.End != nil:
		return childLine{}, errors.New("both progress and an end")
	case line.End != nil && line.End.ByCommandLine != resume:
		return childLine{}, fmt.Errorf("an end that says by_command_line is %t of a listing whose resume is %t", line.End.ByCommandLine, resume)
	case line.End != nil && !resume && !knownStatus(line.End.Status):
		return childLine{}, fmt.Errorf("an end of unknown status %d", line.End.Status)
	}
	return line, nil
}

// knownStatus reports whether status is one swath.List ends with.
func knownStatus(status swath.ListStatus) bool {
	switch status {
	case swath.ListCompleted, swath.ListCanceled, swath.ListFailed:
		return true
	}
	return false
}
