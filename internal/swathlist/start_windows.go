// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// childPreparationVariable names the inherited write end of the pipe on
// which a listing child reports how its preparation ended.
const childPreparationVariable = "VARVE_INVENTORY_CHILD_PREPARATION"

// procThreadAttributeJobList is PROC_THREAD_ATTRIBUTE_JOB_LIST, which
// golang.org/x/sys/windows does not name: the jobs a process is created in.
const procThreadAttributeJobList = 0x0002000d

// afterChildCreated runs once the listing child is created, before it is
// recorded; a test sets it to hold the carrier there.
var afterChildCreated = func(pid uint32) {}

// windowsChild owns the job and receives the result of feeding the child's
// listing document to stdin.
type windowsChild struct {
	childJob
	inputResult <-chan error
}

func (child windowsChild) waitForInput() error {
	return <-child.inputResult
}

// startOwnedChild starts command suspended inside a new kill-on-close job
// that this process alone holds (startInJob), records it in owner and
// resumes it (ownChild), then waits until the child reports that its
// preparation succeeded (reportChildPreparation). The child is in the job
// from its creation and runs nothing before it is recorded, so this
// process's death at any point ends it. It returns the job, which
// watchChild closes once the child has exited. A failure, the child's
// preparation failure included, leaves no child running.
func startOwnedChild(command *exec.Cmd, owner *os.File) (io.Closer, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	inherited, err := passHandle(command, write, childPreparationVariable)
	_ = write.Close()
	if err != nil {
		return nil, err
	}

	job, err := newChildJob()
	if err != nil {
		return nil, errors.Join(err, windows.CloseHandle(inherited))
	}
	inputResult := make(chan error, 1)
	created, err := startInJob(command, job, inputResult)
	// Only the child holds the write end now, so its exit ends the read.
	_ = windows.CloseHandle(inherited)
	if err != nil {
		return nil, errors.Join(err, job.Close())
	}

	afterChildCreated(created.ProcessId)
	err = ownChild(created, owner)
	_ = windows.CloseHandle(created.Thread)
	_ = windows.CloseHandle(created.Process)
	if err == nil {
		err = awaitPreparation(read, command)
	}
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		closeErr := job.Close()
		return nil, errors.Join(err, <-inputResult, closeErr)
	}
	return windowsChild{childJob: job, inputResult: inputResult}, nil
}

// startInJob starts command as command.Start would, but suspended and in
// job from its creation, which command.Start cannot do. Its standard output
// and error must be files; its input is copied to it. It sets
// command.Process, so command.Wait and Kill work as after command.Start,
// and returns the new process's and thread's handles for the caller to
// close. On success the feeder sends its result to the buffered inputResult.
func startInJob(command *exec.Cmd, job childJob, inputResult chan<- error) (windows.ProcessInformation, error) {
	var created windows.ProcessInformation
	if command.Err != nil {
		return created, command.Err
	}
	output, isFile := command.Stdout.(*os.File)
	log, isLogFile := command.Stderr.(*os.File)
	if !isFile || !isLogFile {
		return created, errors.New("the listing child's output and log must be files")
	}
	application, err := windows.UTF16PtrFromString(command.Path)
	if err != nil {
		return created, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(command.Args))
	if err != nil {
		return created, err
	}
	var dir *uint16
	if command.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(command.Dir); err != nil {
			return created, err
		}
	}
	environment, err := environmentBlock(command.Env)
	if err != nil {
		return created, err
	}

	input, feed, err := os.Pipe()
	if err != nil {
		return created, err
	}
	defer input.Close()
	standard, err := inheritableCopies(input, output, log)
	defer func() {
		for _, handle := range standard {
			_ = windows.CloseHandle(handle)
		}
	}()
	if err != nil {
		return created, errors.Join(err, feed.Close())
	}
	attributes, err := childAttributes(append(slices.Clone(standard), additionalHandles(command)...), job)
	if err != nil {
		return created, errors.Join(err, feed.Close())
	}
	defer attributes.Delete()

	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = standard[0], standard[1], standard[2]
	flags := windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT
	err = windows.CreateProcess(application, line, nil, nil, true, uint32(flags), &environment[0], dir, &startup.StartupInfo, &created)
	if err != nil {
		return windows.ProcessInformation{}, errors.Join(fmt.Errorf("create the listing child: %w", err), feed.Close())
	}

	// The created handle keeps the ID this child's. On failure, the
	// caller's closing of the job ends the child, which never ran.
	process, err := os.FindProcess(int(created.ProcessId))
	if err != nil {
		_ = windows.CloseHandle(created.Thread)
		_ = windows.CloseHandle(created.Process)
		return windows.ProcessInformation{}, errors.Join(err, feed.Close())
	}
	command.Process = process
	go func() {
		inputResult <- feedChildInput(feed, command.Stdin)
	}()
	return created, nil
}

// feedChildInput copies the listing document and closes the child's input.
// As with os/exec, a child closing stdin early is allowed.
func feedChildInput(feed io.WriteCloser, document io.Reader) error {
	var err error
	if document != nil {
		_, err = io.Copy(feed, document)
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA) {
			err = nil
		}
	}
	if err = errors.Join(err, feed.Close()); err != nil {
		return fmt.Errorf("feed the listing child: %w", err)
	}
	return nil
}

// inheritableCopies makes an inheritable copy of each file's handle. It
// returns those it made, for the caller to close, even on failure.
func inheritableCopies(files ...*os.File) ([]windows.Handle, error) {
	process := windows.CurrentProcess()
	copies := make([]windows.Handle, 0, len(files))
	for _, file := range files {
		var copied windows.Handle
		if err := windows.DuplicateHandle(process, windows.Handle(file.Fd()), process, &copied, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return copies, err
		}
		copies = append(copies, copied)
	}
	return copies, nil
}

// additionalHandles is the handles passHandle listed for command.
func additionalHandles(command *exec.Cmd) []windows.Handle {
	var handles []windows.Handle
	if command.SysProcAttr != nil {
		for _, handle := range command.SysProcAttr.AdditionalInheritedHandles {
			handles = append(handles, windows.Handle(handle))
		}
	}
	return handles
}

// childAttributes are a child's creation attributes: it inherits handles
// and no other, and is created in job.
func childAttributes(handles []windows.Handle, job childJob) (*windows.ProcThreadAttributeListContainer, error) {
	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, err
	}
	jobs := []windows.Handle{windows.Handle(job)}
	err = attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0]))
	if err == nil {
		err = attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(jobs[0]))
	}
	if err != nil {
		attributes.Delete()
		return nil, fmt.Errorf("set the listing child's attributes: %w", err)
	}
	return attributes, nil
}

// environmentBlock is environment as CreateProcess takes it: sorted by
// name, each entry ended by a NUL, and the block by another. Of entries
// whose names differ only in case it keeps the last, as os/exec does for
// well-formed names, so a block never holds two well-formed entries of a
// name. As os/exec does, it drops an empty entry and keeps every malformed
// one, with no "=" after its first character, outside that rule: each sorts
// by its whole text, after a well-formed entry of that name.
func environmentBlock(environment []string) ([]uint16, error) {
	var named, malformed []string
	for _, variable := range environment {
		switch {
		case strings.Contains(variable[min(1, len(variable)):], "="):
			named = append(named, variable)
		case variable != "":
			malformed = append(malformed, variable)
		}
	}
	byName := func(a, b string) int {
		return cmp.Compare(variableName(a), variableName(b))
	}
	slices.SortStableFunc(named, byName)
	last := named[:0]
	for i, variable := range named {
		if i+1 == len(named) || variableName(named[i+1]) != variableName(variable) {
			last = append(last, variable)
		}
	}
	sorted := append(last, malformed...)
	slices.SortStableFunc(sorted, byName)
	var block []uint16
	for _, variable := range sorted {
		encoded, err := windows.UTF16FromString(variable)
		if err != nil {
			return nil, err
		}
		block = append(block, encoded...)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0), nil
}

// variableName is the name of an environment entry in upper case. A name
// may begin with "=", as the per-drive directories Windows keeps do. A
// malformed entry, with no later "=", is all name.
func variableName(variable string) string {
	end := strings.Index(variable[min(1, len(variable)):], "=")
	if end < 0 {
		return strings.ToUpper(variable)
	}
	return strings.ToUpper(variable[:end+min(1, len(variable))])
}

// awaitPreparation reads what the child reports about its preparation: a
// NUL byte when it succeeded, else the error it ended with, after which
// the child exits on its own.
func awaitPreparation(read *os.File, command *exec.Cmd) error {
	message, err := io.ReadAll(read)
	switch {
	case err == nil && string(message) == "\x00":
		return nil
	case err == nil && len(message) != 0:
		// Let the child write its error to the attempt's log before it is
		// reaped.
		_ = command.Wait()
		return fmt.Errorf("prepare the listing child: %w", errors.New(string(message)))
	case err == nil:
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("prepare the listing child: %w", err)
}

// reportChildPreparation writes, in a listing child, how its preparation
// ended to the carrier waiting for it (awaitPreparation), and closes the
// pipe. A carrier that is gone reads nothing, and its job ends the child.
// A failure taking, writing or closing the report pipe fails preparation.
func reportChildPreparation(err error) error {
	handle, takeErr := takeHandle(childPreparationVariable)
	if handle == 0 {
		return takeErr
	}
	pipe := os.NewFile(uintptr(handle), "listing child preparation")
	message := "\x00"
	if err != nil {
		message = err.Error()
	}
	_, writeErr := io.WriteString(pipe, message)
	if reportErr := errors.Join(writeErr, pipe.Close()); reportErr != nil {
		return fmt.Errorf("report the listing child's preparation: %w", reportErr)
	}
	return nil
}
