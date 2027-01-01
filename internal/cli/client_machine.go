// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// machineVariable is the environment variable that names the machine a command
// runs on.
const machineVariable = "VARVE_MACHINE"

// namedMachine is the machine this command runs on, as VARVE_MACHINE names it,
// when that is not the server's own. See
// api/v1/spec/cli/one-command-one-operation.md#the-machine-a-command-runs-on.
type namedMachine struct {
	// named is the slug or ID as VARVE_MACHINE gives it.
	named string
	// machine is nil while the record has none by that name. Only machine edit
	// and storage add create it.
	machine *apiv1.Machine
}

// recorded reports whether the record has the machine. It is false for nil.
func (n *namedMachine) recorded() bool {
	return n != nil && n.machine != nil
}

// holds reports whether id is the machine's ID.
func (n *namedMachine) holds(id apiv1.MachineID) bool {
	return n != nil && n.machine != nil && n.machine.ID == id
}

// creatable reports whether the name is a slug a new machine can take. An ID
// is not.
func (n *namedMachine) creatable() bool {
	return storage.CheckSlug(n.named) == nil
}

// slug is the machine's slug once recorded, else the name VARVE_MACHINE gives
// it.
func (n *namedMachine) slug() string {
	if n.machine != nil {
		return string(n.machine.Slug)
	}
	return n.named
}

// nameThisMachineStep is the step that names the machine the command runs on.
var nameThisMachineStep = step{"to name the machine this command runs on", machineVariable + "=SLUG"}

// parseMachineVariable returns the slug or ID in VARVE_MACHINE, "" when it is
// not set. Any other value is a usage error.
func (a *app) parseMachineVariable() (string, error) {
	named := a.env(machineVariable)
	if named == "" {
		return "", nil
	}
	machine, err := parseOperand(a.host, operandMachine, named)
	if err != nil {
		return "", mistakef("%s %q is not a machine's slug or ID", machineVariable, displayOperand(named))
	}
	return machine, nil
}

// namedMachine returns the machine VARVE_MACHINE names. It is nil without an
// endpoint, without the variable, and when the variable names the server's own
// machine. The first answer or failure of a session stands for every later
// call. It never creates the machine.
func (s *session) namedMachine(ctx context.Context) (*namedMachine, error) {
	if !s.namedRead {
		s.named, s.namedErr = s.readNamedMachine(ctx)
		s.namedRead = true
	}
	return s.named, s.namedErr
}

func (s *session) readNamedMachine(ctx context.Context) (*namedMachine, error) {
	if s.endpoint == "" {
		return nil, nil
	}
	name, err := s.app.machineVariable()
	if err != nil || name == "" {
		return nil, err
	}

	named := &namedMachine{named: name}
	machine, err := s.getMachine(ctx, name)
	switch {
	case isCode(err, apierr.CodeMachineNotFound):
		return named, nil
	case err != nil:
		return nil, err
	}
	record, err := s.getRecord(ctx)
	if err != nil {
		return nil, err
	}
	if record.OwnMachine != nil && record.OwnMachine.ID == machine.ID {
		return nil, nil
	}
	named.machine = machine
	return named, nil
}

// namedHere is namedMachine for the words of a message only: it returns nil on
// a failure. A decision that sends a request must use namedMachine.
func (s *session) namedHere(ctx context.Context) *namedMachine {
	named, err := s.namedMachine(ctx)
	if err != nil {
		return nil
	}
	return named
}

// implicitMachine is the machine that a MACHINE left out, a path of this
// computer or a file:// URI stands for.
type implicitMachine struct {
	// machine is nil while the record does not have it.
	machine *apiv1.Machine
	// here is the machine VARVE_MACHINE names, nil for the record's own.
	here *namedMachine
}

func (s *session) implicitMachine(ctx context.Context) (implicitMachine, error) {
	here, err := s.namedMachine(ctx)
	if err != nil {
		return implicitMachine{}, err
	}
	if here != nil {
		return implicitMachine{machine: here.machine, here: here}, nil
	}
	record, err := s.getRecord(ctx)
	if err != nil {
		return implicitMachine{}, err
	}
	return implicitMachine{machine: record.OwnMachine}, nil
}

// missing is the refusal of a read of a machine the record does not have.
func (m implicitMachine) missing(h host) error {
	if m.here != nil {
		return notRecordedYet(h, m.here)
	}
	return noOwnMachine()
}

// machinePath returns the absolute path typed, on the implicitMachine. A
// machine the record does not have holds no Filesystem.
func (s *session) machinePath(ctx context.Context, typed typedTarget) (location, error) {
	implicit, err := s.implicitMachine(ctx)
	if err != nil {
		return location{}, err
	}
	if implicit.machine == nil {
		return location{}, s.notInFilesystem(ctx, typed.local, true)
	}
	return location{machine: implicit.machine, machinePath: typed.local, ownMachine: true, posix: !typed.windows, windowsPath: typed.windows, here: implicit.here != nil}, nil
}

// recordNamed keeps machine, just created or found, as the machine that named
// names.
func (s *session) recordNamed(named *namedMachine, machine apiv1.Machine) {
	named.machine = &machine
	s.machines[string(machine.ID)] = machine
	delete(s.machineBodies, string(machine.ID))
}

// filesystemsOf returns the record's Filesystems of the machine id.
func (s *session) filesystemsOf(ctx context.Context, id apiv1.MachineID) ([]apiv1.Storage, error) {
	filesystems, err := s.recordFilesystems(ctx)
	if err != nil {
		return nil, err
	}
	var of []apiv1.Storage
	for _, filesystem := range filesystems {
		if settings := filesystem.Filesystem; settings != nil && settings.MachineID == id {
			of = append(of, filesystem)
		}
	}
	return of, nil
}

// addable reports whether storage add run here can add a disk to the machine.
func (n *namedMachine) addable() bool {
	return n.recorded() || n.creatable()
}

// addTopFlags returns the flags after storage add PATH in a step that adds the
// mount at PATH to the machine owner. They include --mount-only: without it, a
// folder that an unplugged disk left would add the disk that holds it. ok is
// false when storage add run here cannot add the disk to that machine.
func (s *session) addTopFlags(ctx context.Context, owner apiv1.MachineID, here bool, machine func() string) (flags []string, ok bool) {
	named := s.namedHere(ctx)
	switch {
	case here:
		return []string{"--mount-only"}, named.addable()
	case !s.isServersMachine(ctx, owner):
		return nil, false
	case named == nil:
		return []string{"--mount-only"}, true
	default:
		return []string{"--machine", machine(), "--mount-only"}, true
	}
}

// isServersMachine reports whether id is the record's own machine. An empty id
// stands for it.
func (s *session) isServersMachine(ctx context.Context, id apiv1.MachineID) bool {
	if id == "" {
		return true
	}
	own, ok := s.recordMachine(ctx)
	return ok && own == id
}

// elsewhereStep replaces the command of a step that only machine can run: here
// it would act on this machine's disk.
func elsewhereStep(label, machine, what string) step {
	return step{label, "only " + printable(machine) + ", the machine that has it, can " + what}
}

// findMachineSteps are the steps that find the slug of a machine.
var findMachineSteps = []step{
	{"to see the machines recorded", programName + " machine list"},
	{"to name this machine by its slug", machineVariable + "=SLUG"},
}

// notRecordedYet is MACHINE_NOT_FOUND for the machine VARVE_MACHINE names. Its
// steps create the machine, or find its slug when the name is not one a
// machine can take.
func notRecordedYet(h host, named *namedMachine) error {
	failure := apierr.New(apierr.CodeMachineNotFound, fmt.Sprintf("the machine %s that %s names is not recorded yet", named.named, machineVariable),
		map[string]any{"machine": named.named})
	steps := findMachineSteps
	if named.creatable() {
		steps = []step{{"to record it", h.commandLine(programName+" machine edit --slug", named.named)}}
		if named.addable() {
			steps = append(steps, step{"to add a disk of it", programName + " storage add FOLDER"})
		}
	}
	return explained(failure, failureText{sentence: printable(failure.Message()), steps: steps})
}

// ofNamedMachine reports whether id is a Filesystem of the machine
// VARVE_MACHINE names.
func (s *session) ofNamedMachine(ctx context.Context, id string) bool {
	named := s.namedHere(ctx)
	if named == nil || id == "" {
		return false
	}
	storage, err := s.getStorage(ctx, id)
	if err != nil {
		return false
	}
	settings := storage.Filesystem
	return settings != nil && named.holds(settings.MachineID)
}

// hereReaderFor is clientReaderFor for a command that must read named: a
// refusal is its error.
func (s *session) hereReaderFor(ctx context.Context, named apiv1.Storage, anonymous bool) (clientReader, error) {
	reader, refusal, err := s.clientReaderFor(ctx, named, anonymous)
	if refusal == nil {
		return reader, err
	}
	failure := refusal.failure(s.app.host, s.storageLabel(ctx, string(named.ID)))
	var made *madeFailure
	if refusal.unnamed && errors.As(failure, &made) {
		return nil, explained(made.err, failureText{sentence: made.text.sentence, steps: s.unnamedSteps(ctx, named)})
	}
	return nil, failure
}

// unnamedSteps are the steps of an unnamed refusal of named. They hold on the
// disk's own machine and on any other, so none writes a marker: what is at the
// disk's place here can be another machine's disk.
func (s *session) unnamedSteps(ctx context.Context, named apiv1.Storage) []step {
	ctx, cancel := s.stepsContext(ctx)
	defer cancel()

	settings := named.Filesystem
	other := nameThisMachineStep
	if s.refreshableFromInventory(ctx, named) {
		other = step{"to read it from its inventory, if this is another machine",
			"add --inventory " + string(*named.InventoryID) + ", or set " + machineVariable + " to this machine's slug"}
	}
	return []step{elsewhereStep("", s.machineSlug(ctx, string(settings.MachineID)), "read it"), itsDisk(settings.Path), other}
}

// refreshableFromInventory reports whether the command is a refresh that the
// inventory in use of named can answer: of a registered path below the root,
// without a limit, which only a live read takes.
func (s *session) refreshableFromInventory(ctx context.Context, named apiv1.Storage) bool {
	if s.target == nil || s.target.path == "" || named.InventoryID == nil ||
		s.command.Flags().Changed("max-entries") || s.command.Flags().Changed("max-duration") {
		return false
	}
	_, err := s.client.GetPathWithResponse(ctx, string(named.ID), &apiv1.GetPathParams{Path: s.target.path})
	return err == nil
}

// describeHereDisk words ON_OTHER_MACHINE for label, a Filesystem of the
// machine VARVE_MACHINE names.
func (s *session) describeHereDisk(ctx context.Context, label string, details failureDetails) failureText {
	path := ""
	if storage, err := s.getStorage(ctx, details.text("storage_id")); err == nil {
		if settings := storage.Filesystem; settings != nil {
			path = settings.Path
		}
	}

	switch commandName(s.command) {
	case "ls", "du", "patterns":
		text := failureText{sentence: label + " is a disk of this machine, which " + programName + " does not read live through a server yet"}
		if s.target != nil && s.target.storage.InventoryID != nil {
			text.steps = []step{{"to read it from its inventory", "leave out --live"}}
		} else {
			text.steps = []step{{"to list it on this machine", s.app.commandLine(programName+" inventory create", label)}}
		}
		return text
	case "storage write-marker":
		text := failureText{sentence: "the server does not write the marker of " + label + ", a disk of this machine"}
		if flags, ok := s.addTopFlags(ctx, "", true, nil); path != "" && ok {
			text.steps = []step{{"to write it on this machine", s.app.commandLine(programName+" storage add", append(append([]string{path}, flags...), "--write-marker")...)}}
		}
		return text
	case "storage edit":
		return failureText{sentence: label + " is a disk of this machine, which " + programName + " does not move through a server yet"}
	default:
		return failureText{
			sentence: printable(fmt.Sprintf("%s is a disk of this machine, and %s here is not the top of a mount that holds it", label, path)),
			steps:    []step{{"to see this machine's disks", programName + " machine mounts"}},
		}
	}
}
