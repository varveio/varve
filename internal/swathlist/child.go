// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/report"
	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/localfs"
)

// ChildArgument is the one argument that starts this executable as a
// listing child (IsChild, RunChild).
const ChildArgument = "inventory-listing-child"

// linesAllowance is how long the lines of a child that has exited are read
// on: a process the child started that holds its standard output open
// does not hold the child's end.
const linesAllowance = time.Second

// InventoryChild is one attempt's listing child. Done is closed once it
// has exited and its lines have been read; End then says how its listing
// ended.
type InventoryChild struct {
	command *exec.Cmd

	// carrier, when the child follows this process (FollowCarrier), is the
	// write end of its pipe, held open until the child has exited.
	carrier *os.File

	// owned, when not nil, is what ties the child's life to this process
	// (startOwnedChild), closed once the child has exited.
	owned io.Closer

	done   chan struct{}
	end    ListingEnd
	endErr error

	stop    sync.Once
	stopErr error

	// group is the process-group seam when the child has a process group of
	// its own, which Stop and Kill then signal (Command.OwnProcessGroup);
	// nil when the child shares the parent's group.
	group processGroup

	// signals orders, for a child with a group of its own, the signals to
	// its group with exited, set once the child has exited and before it
	// is reaped (observeExit).
	signals sync.Mutex
	exited  bool

	// ungrouped is a child with a group of its own whose exit could not
	// be observed: from then on only the child is signaled (signalGroup).
	// observeErr is why (ObservationErr).
	ungrouped  bool
	observeErr error
}

// processGroup is the OS seam for signaling and observing the exit of a
// child running in a process group of its own.
type processGroup interface {
	kill(group int, signal syscall.Signal) error
	awaitExit(pid int) error
}

// startChild starts command as a listing child (RunChild) that reads
// listing on its standard input, writes its lines to a pipe this
// process reads and its log to log. The owner lock stays held for the
// child until it has exited, even when this process dies first
// (passOwnerLock, startOwnedChild). It runs in the folder open as folder
// (anchorChild), and, when stopAllowance is not zero, follows this
// process, exiting once stopAllowance has passed after it ended
// (FollowCarrier). Only Stop, Kill or, when it follows this process, this
// process's death ends it.
func startChild(listing Listing, child Command, log io.Writer, owner *Lock, folder *os.File, stopAllowance time.Duration) (*InventoryChild, error) {
	return startChildWith(listing, child, log, owner, folder, stopAllowance, nil)
}

func startChildWith(listing Listing, child Command, log io.Writer, owner *Lock, folder *os.File, stopAllowance time.Duration, groupOverride processGroup) (*InventoryChild, error) {
	document, err := json.Marshal(listing)
	if err != nil {
		return nil, fmt.Errorf("write the listing document: %w", err)
	}
	command, err := childCommand(child, document, log)
	if err != nil {
		return nil, err
	}

	passOwnerLock(command, owner.file)
	var group processGroup
	if child.OwnProcessGroup {
		group = ownProcessGroup(command)
		if group != nil && groupOverride != nil {
			group = groupOverride
		}
	}
	releaseFolder, err := anchorChild(command, folder)
	if err != nil {
		return nil, fmt.Errorf("anchor the listing child: %w", err)
	}
	defer releaseFolder()

	var passed, carrier *os.File
	if stopAllowance > 0 {
		if passed, carrier, err = followCarrier(command, stopAllowance); err != nil {
			return nil, err
		}
	}
	lines, linesEnd, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("make the listing child's pipe: %w", err), closeIfOpen(passed), closeIfOpen(carrier))
	}
	command.Stdout = linesEnd

	owned, err := startOwnedChild(command, owner.file)
	// The child has its own descriptors of these once it runs.
	_ = linesEnd.Close()
	_ = closeIfOpen(passed)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start the listing child: %w", err), lines.Close(), closeIfOpen(carrier))
	}

	return watchChild(command, carrier, owned, lines, listing.Resume, group), nil
}

func closeIfOpen(file *os.File) error {
	if file == nil {
		return nil
	}
	return file.Close()
}

// Command is how a listing child is started: the program at Path, with
// Args after its name, a program that calls RunChild when started so (as
// the varve command does for ChildArgument), in the environment Env, of
// which childEnvironment keeps what the child may have. Env is the whole
// environment the child starts from: nothing of this process's is added.
type Command struct {
	Path string
	Args []string
	Env  []string

	// OwnProcessGroup starts the child, on Linux, in a process group of
	// its own, which Stop and Kill then signal, and which is killed once
	// the child has exited, however it exited: what the child started and
	// that is still in its group, such as a credential command, is asked
	// to stop with it and ends once it has exited. A process that left the
	// group (setsid, setpgid) is not ended. When this process dies before
	// the child, nothing signals the group: the child exits as
	// FollowCarrier says, and what it started runs on until it ends by
	// itself. The child is out of a terminal's foreground group: a
	// terminal's interrupt reaches the parent alone, which stops its
	// listings, and a command the child starts that reads the terminal,
	// such as a credential helper asking for a password, is stopped
	// (SIGTTIN) instead of asking. Off, the child shares the parent's
	// group and Stop and Kill signal the child alone. Other systems ignore
	// it: on Windows the child's job ends what it started; elsewhere the
	// child shares the parent's group, as when it is off. Set it before
	// the child is started.
	OwnProcessGroup bool
}

// childCommand returns the command that runs child as a listing child in
// childEnvironment's environment of child.Env, reading document on its
// standard input and writing its log to log: ignoreEndpointEnvironment
// makes an S3 Bucket's endpoint its record's, never AWS_ENDPOINT_URL's, as
// when varve lists it live.
func childCommand(child Command, document []byte, log io.Writer) (*exec.Cmd, error) {
	if child.Path == "" {
		return nil, errors.New("no program to run the listing child")
	}

	command := exec.Command(child.Path, child.Args...)
	command.Stdin = bytes.NewReader(document)
	command.Stderr = log
	command.Env = childEnvironment(child.Env)
	return command, nil
}

type inputWaiter interface {
	waitForInput() error
}

// watchChild reads the lines of the started child, asked for a resume
// (resume) or a fresh listing, and waits for it to exit; Done closes once
// both are over.
func watchChild(command *exec.Cmd, carrier *os.File, owned io.Closer, lines *os.File, resume bool, group processGroup) *InventoryChild {
	child := &InventoryChild{command: command, carrier: carrier, owned: owned, done: make(chan struct{}), group: group}
	read := make(chan struct{})
	go func() {
		child.end, child.endErr = readEnd(lines, resume)
		if errors.Is(child.endErr, errNotAMessage) {
			child.abandon(lines)
		}
		close(read)
	}()

	go func() {
		if group != nil {
			child.observeErr = child.observeExit()
		}
		waitErr := command.Wait()
		_ = lines.SetReadDeadline(time.Now().Add(linesAllowance))
		<-read
		_ = lines.Close()
		_ = closeIfOpen(carrier)
		if owned != nil {
			_ = owned.Close()
		}
		if child.endErr != nil {
			child.endErr = fmt.Errorf("%w (the child %s)", child.endErr, exitDescription(waitErr))
		}
		// Windows starts its stdin feeder outside os/exec. Closing the
		// job first releases any stdin handle a descendant still holds.
		if feeder, ok := owned.(inputWaiter); ok {
			if inputErr := feeder.waitForInput(); inputErr != nil {
				child.endErr = errors.Join(child.endErr, inputErr)
			}
		}
		close(child.done)
	}()
	return child
}

// abandon ends a child whose lines cannot be read: nothing it writes after
// a line that is not a listing message is read, so its lines' read end is
// closed and the child killed, never left to fill the pipe and hold its
// owner lock. Asking it to stop (Stop) is no use: it already does not
// speak the protocol. The waiter in watchChild reaps it.
func (child *InventoryChild) abandon(lines *os.File) {
	_ = lines.Close()
	_ = child.Kill()
}

// exitDescription says how a child ended, from its wait error.
func exitDescription(err error) string {
	if err == nil {
		return "exited with status 0"
	}
	return "ended: " + err.Error()
}

// Done is closed once the child has exited and its lines have been read.
func (child *InventoryChild) Done() <-chan struct{} {
	return child.done
}

// End is, once Done is closed, how the child said its listing ended. A
// child that ended without saying so is an error matching ErrListingLost
// that says how the child ended. On Windows it also returns any failure
// feeding the listing document to the child.
func (child *InventoryChild) End() (ListingEnd, error) {
	<-child.done
	return child.end, child.endErr
}

// ObservationErr is, once Done is closed, the failure to observe the exit
// of a child with a process group of its own before it was reaped
// (Command.OwnProcessGroup), after which only the child was signaled. It
// says nothing of the child's listing, which End gives as it would
// without it.
func (child *InventoryChild) ObservationErr() error {
	<-child.done
	return child.observeErr
}

// IsChild reports whether args, this process's arguments without the
// program name, start it as a listing child.
func IsChild(args []string) bool {
	return len(args) == 1 && args[0] == ChildArgument
}

// RunChild is this executable as a listing child: it prepares the process
// (PrepareChild), reads one Listing from stdin (ReadListing), runs it
// (RunListing) with its lines on stdout and its log on log, and returns
// the process's exit code.
func RunChild(stdin io.Reader, stdout, log io.Writer) int {
	ctx, stop, err := PrepareChild()
	if err != nil {
		fmt.Fprintln(log, err)
		return 1
	}
	defer stop()

	listing, err := ReadListing(stdin)
	if err != nil {
		fmt.Fprintln(log, err)
		return 1
	}
	return RunListing(ctx, listing, stdout, log)
}

// PrepareChild prepares a listing child before anything else runs: it
// follows its carrier (FollowCarrier), keeps an inherited owner lock from
// processes swath starts, such as a credential command, though it stays
// held until this process exits (keepOwnerLockFromHelpers); it enters the
// folder it was anchored to; it lets a write to a parent that has gone
// fail instead of ending the process; and it returns a context that
// SIGTERM or an interrupt ends. Where the carrier waits for it, the child
// reports how its preparation ended (reportChildPreparation); a report
// that cannot be made fails the preparation.
func PrepareChild() (context.Context, context.CancelFunc, error) {
	ctx, stop, err := prepareChild()
	if reportErr := reportChildPreparation(err); reportErr != nil {
		if stop != nil {
			stop()
		}
		return nil, nil, errors.Join(err, reportErr)
	}
	return ctx, stop, err
}

// prepareChild is PrepareChild before the result is reported to the
// carrier (reportChildPreparation).
func prepareChild() (context.Context, context.CancelFunc, error) {
	ctx, err := FollowCarrier(context.Background())
	if err != nil {
		return nil, nil, err
	}
	keepOwnerLockFromHelpers()
	if err := enterAnchoredFolder(); err != nil {
		return nil, nil, err
	}

	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	return ctx, stop, nil
}

// RunListing runs listing in this process, which PrepareChild prepared:
// it writes each of its progress, then how it ended, as typed lines on
// lines, and swath's output and log on log, and returns swath's exit
// code. Ending ctx stops the listing, which still ends with its end line.
func RunListing(ctx context.Context, listing Listing, lines, log io.Writer) int {
	var probe swathlocal.VolumeProbe
	return runListing(ctx, listing, lines, log, probe.ReadVolumeID)
}

// runListing measures the volume on the same root handle it gives Swath.
func runListing(ctx context.Context, listing Listing, lines, log io.Writer, readVolumeID func(context.Context, *os.File) (*swathlocal.VolumeID, error)) int {
	writer := &lineWriter{output: lines}
	if listing.Resume {
		result, err := swath.Resume(ctx, swath.ResumeOptions{
			Dir:       listing.Output,
			Anonymous: listing.ResumeAnonymous,
			Report:    listing.Report,
			Stdout:    log,
			Stderr:    log,
		})

		// The parent settles resumes from their reports unless Swath reports cancellation.
		end := endLineOf(result, err)
		end.ByCommandLine = true
		writer.write(childLine{End: end})
		return result.ExitCode
	}

	if listing.Conversion != nil {
		result, err := swath.Import(ctx, swath.ImportOptions{
			Format:  listing.Conversion.Format,
			Source:  listing.Conversion.Source,
			Output:  listing.Output,
			Report:  listing.Report,
			Options: listing.Conversion.Options,
			Policy:  report.ValidationPolicy{},
			Stdout:  log,
			Stderr:  log,
		})
		writer.write(childLine{End: importEndLineOf(result, err)})
		return result.ExitCode
	}

	// List hands progress from one goroutine at a time and waits for
	// every call before it returns, so the writer is never shared.
	progress := func(progress swath.ListProgress) {
		writer.write(childLine{Progress: &progress})
	}
	options := listing.options(log, progress)
	var volumeID *swathlocal.VolumeID
	if listing.FilesystemRoot {
		root, err := holdRoot(ctx, &options)
		if err != nil {
			result, err := listingRootFailure(ctx, err)
			fmt.Fprintln(log, err)
			writer.write(childLine{End: endLineOf(result, err)})
			return result.ExitCode
		}
		defer root.Close()

		// The volume ID is optional evidence from the same directory Swath reads.
		volumeID, _ = readVolumeID(ctx, root)
	}

	result, err := swath.List(ctx, options)
	end := endLineOf(result, err)
	// Swath exits 3 for incomplete output. Settlement checks whether its
	// dataset reached the end of the scope and can be used.
	if result.Status == swath.ListCompleted || result.Status == swath.ListFailed && result.ExitCode == 3 {
		end.VolumeID = volumeID
	}
	writer.write(childLine{End: end})
	return result.ExitCode
}

// holdRoot opens the Filesystem root options name as its source, one
// component at a time following no symbolic link, and has options list
// the folder it opened, as Varve lists a disk: with the links tier on
// Windows, which needs it for device and hard-link counts. The caller
// closes the folder once the listing has ended.
func holdRoot(ctx context.Context, options *swath.ListOptions) (*os.File, error) {
	root, err := localfs.OpenDirectory(ctx, options.Source)
	if err != nil {
		return nil, err
	}
	options.Root = &swath.HeldRoot{Dir: root, URI: options.Source}
	options.Source = ""
	if runtime.GOOS == "windows" {
		options.Metadata = "links"
	}
	return root, nil
}

// listingRootFailure classifies a failed open as Swath does for a listing
// source it cannot open.
func listingRootFailure(ctx context.Context, err error) (swath.ListResult, error) {
	result := swath.ListResult{Status: swath.ListFailed, ExitCode: 1}
	switch {
	case ctx.Err() != nil:
		result.Status = swath.ListCanceled
	case errors.Is(err, fs.ErrNotExist):
		err = fmt.Errorf("%w: %w", swath.ErrSourceNotFound, err)
	case errors.Is(err, fs.ErrPermission):
		err = fmt.Errorf("%w: %w", swath.ErrSourceDenied, err)
	}
	return result, fmt.Errorf("open Filesystem listing root: %w", err)
}
