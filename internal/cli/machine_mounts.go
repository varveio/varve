// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mountreport"
	"github.com/varveio/varve/internal/storagepath"
)

// mountColumns are the columns of machine mounts. STORAGE is, in a table,
// the slug of the Filesystem recorded at the mount, read after the report.
func mountColumns(ctx context.Context, s *session) []column[apiv1.Mount] {
	return []column[apiv1.Mount]{
		textColumn("PATH", "path", everywhere,
			func(m apiv1.Mount) string { return printablePath(m.Path) },
			func(m apiv1.Mount) any { return m.Path }),
		textColumn("KIND", "kind", everywhere,
			func(m apiv1.Mount) string { return string(m.Kind) },
			func(m apiv1.Mount) any { return string(m.Kind) }),
		textColumn("TYPE", "filesystem_type", everywhere,
			func(m apiv1.Mount) string { return m.FilesystemType },
			func(m apiv1.Mount) any { return m.FilesystemType }),
		textColumn("SIZE", "space.total_bytes", everywhere,
			func(m apiv1.Mount) string {
				return spaceCell(m.Space, func(s apiv1.Space) int64 { return s.TotalBytes })
			},
			func(m apiv1.Mount) any { return spaceValue(m.Space, func(s apiv1.Space) int64 { return s.TotalBytes }) }),
		textColumn("FREE", "space.available_bytes", everywhere,
			func(m apiv1.Mount) string {
				return spaceCell(m.Space, func(s apiv1.Space) int64 { return s.AvailableBytes })
			},
			func(m apiv1.Mount) any {
				return spaceValue(m.Space, func(s apiv1.Space) int64 { return s.AvailableBytes })
			}),
		textColumn("ADD", "recommendation", everywhere,
			func(m apiv1.Mount) string { return string(m.Recommendation) },
			func(m apiv1.Mount) any { return string(m.Recommendation) }),
		textColumn("STORAGE", "storage_id", everywhere,
			func(m apiv1.Mount) string { return mountStorage(ctx, s, m) },
			func(m apiv1.Mount) any { return m.StorageID }),
		textColumn("DEVICE", "device", wideOnly,
			func(m apiv1.Mount) string { return m.Device },
			func(m apiv1.Mount) any { return m.Device }),
		textColumn("LABEL", "label", wideOnly,
			func(m apiv1.Mount) string { return cellText(m.Label) },
			func(m apiv1.Mount) any { return m.Label }),
		textColumn("MARKER", "marker_recommended", wideOnly,
			func(m apiv1.Mount) string { return markerCell(m.MarkerRecommended) },
			func(m apiv1.Mount) any { return m.MarkerRecommended }),
		textColumn("COVERED-BY", "covered_by", wideOnly,
			func(m apiv1.Mount) string { return cellText(m.CoveredBy) },
			func(m apiv1.Mount) any { return m.CoveredBy }),
		wideStringColumn("NOTES", "notes", mountNotes),
	}
}

func mountNotes(mount apiv1.Mount) *string {
	var notes []string
	if mount.Label != nil {
		notes = append(notes, *mount.Label)
	}
	if mount.DockerVolume != nil {
		notes = append(notes, "Docker volume "+*mount.DockerVolume)
	}
	if mount.OmittedReason != nil && *mount.OmittedReason == apiv1.MountOmittedReasonSealedSystem {
		notes = append(notes, "the sealed system volume is not included")
	}
	if mount.ContainerRoot {
		notes = append(notes, "lost when the container is rebuilt")
	}
	switch mount.OmittedMountCount {
	case 0:
	case 1:
		notes = append(notes, "its walk leaves 1 mount out")
	default:
		notes = append(notes, fmt.Sprintf("its walk leaves %s mounts out", FormatCount(mount.OmittedMountCount)))
	}
	if mount.Space != nil {
		notes = append(notes, formatBytes(mount.Space.TotalBytes)+", "+formatBytes(mount.Space.AvailableBytes)+" available")
	}

	if len(notes) == 0 {
		return nil
	}
	return new(strings.Join(notes, "; "))
}

func mountStorage(ctx context.Context, s *session, mount apiv1.Mount) string {
	if mount.StorageID == nil {
		return ""
	}

	return s.storageLabel(ctx, *mount.StorageID)
}

func spaceCell(space *apiv1.Space, value func(apiv1.Space) int64) string {
	if space == nil {
		return unknownCell
	}

	return formatBytes(value(*space))
}

func spaceValue(space *apiv1.Space, value func(apiv1.Space) int64) any {
	if space == nil {
		return nil
	}

	return value(*space)
}

func markerCell(recommended *bool) string {
	if recommended == nil {
		return unknownCell
	}

	return yesNo(*recommended)
}

// noteDiskToAdd writes the next step after the mounts, with flags after it:
// the storage add of the first mount that says add and has no Filesystem
// recorded. It skips a path this machine does not read as absolute.
// Outside Windows a
// path that holds a control character is written as one $'…' word, which
// a POSIX shell reads as the path itself and not as the escaped text a
// table prints.
func (a *app) noteDiskToAdd(command *cobra.Command, listed []apiv1.Mount, flags ...string) {
	var points []string
	for _, mount := range listed {
		// storage add would misread such a path: a POSIX mount of the server on
		// Windows, for one.
		if mount.Recommendation == apiv1.MountRecommendationAdd && mount.StorageID == nil && a.grammar().isAbsolute(mount.Path) {
			points = append(points, mount.Path)
		}
	}
	if len(points) == 0 {
		return
	}

	sentence := "1 disk marked add is not in the record yet"
	if len(points) > 1 {
		sentence = FormatCount(int64(len(points))) + " disks marked add are not in the record yet"
	}
	add := a.commandLine(programName+" storage add", append([]string{points[0]}, flags...)...)
	a.note(command, sentence, step{"to add a disk", add})
}

func (a *app) newMachineMounts() *cobra.Command {
	var all bool
	command := &cobra.Command{
		Use:   "mounts [MACHINE]",
		Short: "Show this machine's disks and which to add",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	command.Flags().BoolVar(&all, "all", false, "Also the mounts that are hidden, such as system and memory mounts")

	command.RunE = func(command *cobra.Command, args []string) error {
		machine, err := machineOperand(a.host, args)
		if err != nil {
			return err
		}

		// Without MACHINE the route's "-" names the record's own machine
		// whether or not the record has one, so nothing is read before.
		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			report, body, here, err := s.machineMounts(ctx, machine, all)
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), body)
			}
			if err := writeList(command.OutOrStdout(), a.format, a.listOptions(), mountColumns(ctx, s), report.Mounts); err != nil {
				return err
			}

			// Only the record's own machine reports its mounts besides the one
			// VARVE_MACHINE names.
			flags, ok := s.addTopFlags(ctx, "", here, func() string { return machine })
			if !ok {
				return nil
			}
			a.noteDiskToAdd(command, report.Mounts, flags...)
			return nil
		})
	}

	return command
}

// machineMounts returns the mount report of machine and its body. here is
// whether this machine made the report: machine is left out, or is the one
// VARVE_MACHINE names.
func (s *session) machineMounts(ctx context.Context, machine string, all bool) (report *apiv1.MountReport, body []byte, here bool, err error) {
	named, err := s.namedMachine(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	if named != nil && (machine == ownMachine || machine == named.named || machine == named.slug() || named.machine != nil && machine == string(named.machine.ID)) {
		report, body, err = s.hereMounts(ctx, named, all)
		return report, body, true, err
	}

	params := apiv1.ListMachineMountsParams{}
	if all {
		params.All = &all
	}
	response, err := s.client.ListMachineMountsWithResponse(ctx, machine, &params)
	if err != nil {
		return nil, nil, false, err
	}
	report, err = answered((*apiv1.MountReport)(response.JSON200), response.Status())
	return report, response.Body, false, err
}

// hereMounts is the mount report of the machine VARVE_MACHINE names, made on
// this machine by the server's own rules. A machine the record does not have
// has no Filesystems and a null machine_id, and is not created.
func (s *session) hereMounts(ctx context.Context, named *namedMachine, all bool) (*apiv1.MountReport, []byte, error) {
	entries, err := s.app.readMounts(ctx)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil, nil, newFailure(apierr.CodeNotImplemented, nil, programName+" cannot read this machine's mount table")
	}
	if err != nil {
		return nil, nil, localFailure("this machine's mount table could not be read", err)
	}

	places := map[string]apiv1.StorageID{}
	report := apiv1.MountReport{}
	if named.recorded() {
		report.MachineID = &named.machine.ID
		filesystems, err := s.filesystemsOf(ctx, named.machine.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, filesystem := range filesystems {
			places[storagepath.MountKey(readStorageSettings(filesystem).filesystem.Path, s.app.host.windows)] = filesystem.ID
		}
	}
	if report.Mounts, err = mountreport.Mounts(entries, places, s.app.host.windows, all); err != nil {
		return nil, nil, err
	}

	body, err := json.Marshal(report)
	return &report, body, err
}
