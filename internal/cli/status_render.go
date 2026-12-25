// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

func (s *session) writeStatus(record *apiv1.Record, where string) error {
	// The Record line is the home, then the endpoint through a server; a
	// read-only server names no home (null), so the endpoint stands alone.
	var place []string
	if record.HomePath != nil {
		place = append(place, printablePath(*record.HomePath))
	}
	if s.endpoint != "" {
		place = append(place, printable(redactedEndpoint(s.endpoint)))
	}
	var fields []field
	if len(place) > 0 {
		fields = append(fields, field{"Record", strings.Join(place, " at ")})
	}

	machine := "none yet"
	if record.OwnMachine != nil {
		machine = printable(string(record.OwnMachine.Slug))
		if s.endpoint != "" {
			machine += " (the server's machine)"
		}
	}
	named := s.namedHere(s.command.Context())
	switch {
	case named.recorded():
		machine = printable(named.slug()) + " (this machine)"
	case named != nil:
		machine = printable(named.slug()) + " (this machine, not recorded yet)"
	}

	out := s.command.OutOrStdout()
	fields = append(fields, field{"Machine", machine}, field{"Here", where})
	if status := record.Status; status != nil && status.Here.Target != nil {
		fields = append(fields, field{"ID", status.Here.Target.StorageID})
	}
	if err := writeFields(out, fields); err != nil {
		return err
	}
	if status := record.Status; status != nil {
		if err := s.writeStatusSections(out, status); err != nil {
			return err
		}
	}
	// A read-only server refuses machine mounts: there is nothing to run first.
	if (record.OwnMachine == nil || named != nil) && !named.recorded() && !record.Server.ReadOnly {
		return s.app.writeFirstCommand(s.command, out)
	}
	return nil
}

func (s *session) writeStatusSections(out io.Writer, status *apiv1.RecordStatus) error {
	if nearest := status.Here.Nearest; nearest != nil {
		var tags []string
		for _, key := range slices.Sorted(maps.Keys(nearest.EffectiveTags)) {
			tags = append(tags, printable(key+"="+string(nearest.EffectiveTags[key].Value)))
		}
		fields := []field{{"Nearest registered path", statusPlaceAddress(nearest.Target, status.Here.StorageSlug, nearest.Address)}}
		if len(tags) > 0 {
			fields = append(fields, field{"Effective tags", strings.Join(tags, ", ")})
		}
		if err := writeFields(out, fields); err != nil {
			return err
		}
	}

	counts := status.Counts
	if _, err := fmt.Fprintf(out, "Record contains %s, %s, %s\n",
		statusCount(counts.FilesystemCount, "Filesystem"),
		statusCount(counts.BucketCount, "Bucket"),
		statusCount(counts.RegisteredPathCount, "registered path"),
	); err != nil {
		return err
	}

	if err := s.writeStatusActivity(out, status); err != nil {
		return err
	}
	if failure := status.ConventionsError; failure != nil {
		s.app.warn(s.command, "the examples could not be read: "+failure.Message)
		return nil
	}
	return writeStatusExamples(out, status)
}

func (s *session) writeStatusActivity(out io.Writer, status *apiv1.RecordStatus) error {
	activity := status.Activity
	if activity.RunningInventoryCount > 0 {
		if err := s.writeStatusFact(out, "In progress", statusInventoryCount(activity.RunningInventoryCount, "running"), "inventory list --status running"); err != nil {
			return err
		}
	}
	if activity.InterruptedInventoryCount > 0 {
		if err := s.writeStatusFact(out, "Needs attention", statusInventoryCount(activity.InterruptedInventoryCount, "interrupted"), "inventory list --status interrupted"); err != nil {
			return err
		}
	}

	measurements := status.Measurements
	if measurements.NeverRefreshedPathCount > 0 {
		count := statusCount(measurements.NeverRefreshedPathCount, "never-refreshed registered path")
		if err := s.writeStatusFact(out, "Measurements", count, "find --refresh-status never"); err != nil {
			return err
		}
	}
	if measurements.NewerObservationStorageCount > 0 && measurements.ExampleStorageID != nil {
		count := statusCount(measurements.NewerObservationStorageCount, "storage") + " with observations newer than its inventory in use"
		command := ""
		if id, err := extid.ParseStorageID(*measurements.ExampleStorageID); err == nil {
			command = "find " + id.String() + ":"
		}
		return s.writeStatusFact(out, "Measurements", count, command)
	}
	return nil
}

func (s *session) writeStatusFact(out io.Writer, label, value, command string) error {
	if command != "" {
		hint := s.app.connected(s.command, []step{{text: programName + " " + command}})[0].text
		if hint != untypable {
			value += " (see " + hint + ")"
		}
	}
	return writeFields(out, []field{{label, value}})
}

func statusInventoryCount(count int64, state string) string {
	if count == 1 {
		return "1 " + state + " inventory"
	}
	return fmt.Sprintf("%d %s inventories", count, state)
}

func statusCount(count int64, name string) string {
	if count != 1 {
		name += "s"
	}
	return fmt.Sprintf("%d %s", count, name)
}

func statusPlaceAddress(place apiv1.StoragePath, slug, address *string) string {
	if slug != nil {
		return printableTarget(storageAddress(place.StorageID, *slug, place.Path))
	}
	if address != nil {
		return printableTarget(*address)
	}

	return statusTarget(place)
}

func statusTarget(place apiv1.StoragePath) string {
	return printableTarget(place.StorageID + ":" + place.Path)
}

func writeStatusExamples(out io.Writer, status *apiv1.RecordStatus) error {
	examples := status.Conventions
	if examples == nil {
		return nil
	}

	scope := string(examples.Scope)
	if under := examples.Under; under != nil {
		if place, err := under.AsStoragePath(); err == nil && place.StorageID != "" {
			scope += " " + statusTarget(place)
		} else if place, err := under.AsMachineScope(); err == nil && place.ID != "" {
			scope += " " + printableTarget(place.ID)
			if place.Path != nil {
				scope += ":" + printablePath(*place.Path)
			}
		}
	}
	var tags []string
	for _, key := range slices.Sorted(maps.Keys(examples.Tags)) {
		for _, value := range examples.Tags[key] {
			tags = append(tags, printable(key+"="+string(value)))
		}
	}
	if err := writeFields(out, []field{
		{"Scope", scope},
		{"Tags", strings.Join(tags, ", ")},
	}); err != nil {
		return err
	}

	for _, example := range examples.Items {
		if _, err := fmt.Fprintf(out, "%s (%s) %s\n", statusTarget(example.Target), example.Reason, printable(example.Description)); err != nil {
			return err
		}
	}
	if len(examples.Items) == 0 {
		_, err := fmt.Fprintln(out, "no suitable example shown")
		return err
	}
	if examples.More {
		_, err := fmt.Fprintln(out, "more suitable examples not shown")
		return err
	}
	return nil
}
