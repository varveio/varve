// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func (a *app) newStorageGroup() *cobra.Command {
	return groupCommand("storage COMMAND", "Add, list, show, edit and remove Filesystems and Buckets",
		a.newStorageAdd(),
		a.newStorageList(),
		a.newStorageShow(),
		a.newStorageCheck(),
		a.newStorageEdit(),
		a.newStorageRemove(),
		a.newStorageWriteMarker(),
	)
}

// storageColumns are the columns of storage list. ADDRESS is, in a table,
// the address of the storage's root, and in tsv its slug; MACHINE is, in a
// table, the slug of the Filesystem's machine, read after the list.
func storageColumns(ctx context.Context, s *session) []column[apiv1.Storage] {
	return []column[apiv1.Storage]{
		textColumn("ADDRESS", "slug", everywhere,
			func(v apiv1.Storage) string { return s.rooted(ctx, v).at("") },
			func(v apiv1.Storage) any { return v.Slug }),
		textColumn("KIND", "kind", everywhere,
			func(v apiv1.Storage) string { return string(v.Kind) },
			func(v apiv1.Storage) any { return string(v.Kind) }),
		textColumn("URI", "uri", everywhere,
			func(v apiv1.Storage) string { return v.URI },
			func(v apiv1.Storage) any { return v.URI }),
		textColumn("DESCRIPTION", "description", everywhere,
			func(v apiv1.Storage) string { return cellText(v.Description) },
			func(v apiv1.Storage) any { return v.Description }),
		textColumn("ID", "id", wideOnly,
			func(v apiv1.Storage) string { return v.ID },
			func(v apiv1.Storage) any { return v.ID }),
		textColumn("MACHINE", "filesystem.machine_id", wideOnly,
			func(v apiv1.Storage) string { return storageMachine(ctx, s, v) },
			func(v apiv1.Storage) any { return storageMachineID(v) }),
		textColumn("PROTOCOL", "protocol", wideOnly,
			func(v apiv1.Storage) string { return cellText((*string)(v.Protocol)) },
			func(v apiv1.Storage) any { return (*string)(v.Protocol) }),
		textColumn("LIVE", "live_listing", wideOnly,
			func(v apiv1.Storage) string { return yesNo(v.LiveListing) },
			func(v apiv1.Storage) any { return v.LiveListing }),
		textColumn("INVENTORY", "inventory_id", wideOnly,
			func(v apiv1.Storage) string { return cellText(v.InventoryID) },
			func(v apiv1.Storage) any { return v.InventoryID }),
		textColumn("TAGS", "tags", wideOnly,
			func(v apiv1.Storage) string { return tagCell(v.Tags) },
			func(v apiv1.Storage) any { return v.Tags }),
		textColumn("OPTIONS", "options", wideOnly,
			func(v apiv1.Storage) string { return settingsCell(shownOptions(v)) },
			func(v apiv1.Storage) any { return tsvOptions(v) }),
		textColumn("PRICING SETTINGS", "pricing_settings", wideOnly,
			func(v apiv1.Storage) string { return settingsCell(pricingMembers(v)) },
			func(v apiv1.Storage) any { return v.PricingSettings }),
		wideStringColumn("CLOUD-ACCOUNT", "cloud_account_id", func(v apiv1.Storage) *string { return v.CloudAccountID }),
		textColumn("MARKER", "filesystem.marker_required", wideOnly,
			func(v apiv1.Storage) string {
				filesystem := v.Filesystem
				switch {
				case filesystem == nil:
					return unknownCell
				case filesystem.MarkerRequired:
					return "expected"
				default:
					return "not expected"
				}
			},
			func(v apiv1.Storage) any {
				filesystem := v.Filesystem
				if filesystem == nil {
					return nil
				}
				return filesystem.MarkerRequired
			}),
		textColumn("CREATED", "created_at", wideOnly,
			func(v apiv1.Storage) string { return lineTime(v.CreatedAt) },
			func(v apiv1.Storage) any { return wireTime(v.CreatedAt) }),
		textColumn("UPDATED", "updated_at", wideOnly,
			func(v apiv1.Storage) string { return lineTime(v.UpdatedAt) },
			func(v apiv1.Storage) any { return wireTime(v.UpdatedAt) }),
		wideStringColumn("INVENTORY RETENTION", "inventory_retention", func(v apiv1.Storage) *string {
			return (*string)(&v.InventoryRetention)
		}),
		inventoryUseColumn("INVENTORY DIGEST", "manifest_digest", func(v apiv1.InventoryUse) any {
			return string(v.ManifestDigest)
		}),
		inventoryUseColumn("INVENTORY PUBLISHED", "published_at", func(v apiv1.InventoryUse) any {
			if v.PublishedAt == nil {
				return nil
			}
			return wireTime(*v.PublishedAt)
		}),
		inventoryUseColumn("IN USE SINCE", "put_in_use_at", func(v apiv1.InventoryUse) any {
			return wireTime(v.PutInUseAt)
		}),
		wideStringColumn("READER", "reader", func(v apiv1.Storage) *string { return (*string)(v.Reader) }),
	}
}

func inventoryUseColumn(header, member string, value func(apiv1.InventoryUse) any) column[apiv1.Storage] {
	col := valueColumn(header, "inventory_use."+member, func(storage apiv1.Storage) any {
		if storage.InventoryUse == nil {
			return nil
		}
		return value(*storage.InventoryUse)
	})
	col.show = tsvOnly
	return col
}

// setting is one option or pricing setting of a Bucket, as text.
type setting struct{ name, value string }

// shownOptions are a Bucket's options by name, with what an endpoint may
// carry of a credential left out.
func shownOptions(shown apiv1.Storage) []setting {
	var options []setting
	for _, name := range slices.Sorted(maps.Keys(shown.Options)) {
		value := optionOf(shown, name)
		options = append(options, setting{name, shownOption(value)})
	}
	return options
}

// tsvOptions are a Bucket's options with what shownOptions leaves out left
// out, nil for a Filesystem.
func tsvOptions(shown apiv1.Storage) apiv1.OptionValues {
	options := maps.Clone(shown.Options)
	for name, value := range options {
		if text, isText := value.(string); isText {
			options[name] = shownOption(text)
		}
	}
	return options
}

// shownOption is an option's value, that of a URL with the credentials,
// query and fragment another version may have stored in it redacted.
func shownOption(value string) string {
	parsed, err := url.Parse(value)
	if err == nil && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" || !strings.Contains(value, "://") {
		return value
	}
	return redactedEndpoint(value)
}

// pricingMembers are the pricing settings a Bucket has, in the contract's
// order.
func pricingMembers(shown apiv1.Storage) []setting {
	pricing := shown.PricingSettings
	if pricing == nil {
		return nil
	}
	var members []setting
	add := func(name string, value *string) {
		if value != nil {
			members = append(members, setting{name, *value})
		}
	}
	add("location", pricing.Location)
	add("location_type", (*string)(pricing.LocationType))
	if pricing.DataLocations != nil {
		add("data_locations", new(strings.Join(*pricing.DataLocations, "+")))
	}
	add("region", pricing.Region)
	add("account_kind", (*string)(pricing.AccountKind))
	add("redundancy", (*string)(pricing.Redundancy))
	return members
}

func settingsCell(settings []setting) string {
	if len(settings) == 0 {
		return unknownCell
	}
	pairs := make([]string, len(settings))
	for i, each := range settings {
		pairs[i] = each.name + "=" + each.value
	}
	return strings.Join(pairs, " ")
}

func storageMachine(ctx context.Context, s *session, storage apiv1.Storage) string {
	filesystem := storage.Filesystem
	if filesystem == nil {
		return unknownCell
	}

	return s.machineSlug(ctx, filesystem.MachineID)
}

func storageMachineID(storage apiv1.Storage) any {
	filesystem := storage.Filesystem
	if filesystem == nil {
		return nil
	}

	return filesystem.MachineID
}

func (a *app) newStorageList() *cobra.Command {
	var (
		kind      string
		paging    pageFlags
		selection columnSelection
	)
	command := &cobra.Command{
		Use:   "list",
		Short: "List the Filesystems and Buckets of the record",
		Args:  operands(nil, 0, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	stringFlag(command, &kind, "kind", "", "KIND", "Only: filesystem or bucket")
	stringFlag(command, &selection.fields, "fields", "", "NAMES", "Print these columns and no others, in this order")
	arrayFlag(command, &selection.addFields, "add-field", "", "NAMES", "Print these columns as well, after the others")
	paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{excludes: [][2]string{{"limit", "all"}}}).check(command); err != nil {
			return err
		}
		selection.replace = command.Flags().Changed("fields")
		if a.format == formatJSON {
			for _, name := range []string{"fields", "add-field"} {
				if command.Flags().Changed(name) {
					return mistake("--" + name + " cannot be used with -o json")
				}
			}
		}
		var projection lsProjection
		if selection.replace || len(selection.addFields) != 0 {
			var err error
			projection, err = planColumnProjection(storageColumns(command.Context(), &session{app: a}), a.format, selection)
			if err != nil {
				return err
			}
		}

		params := apiv1.ListStorageParams{Limit: paging.limitValue()}
		if command.Flags().Changed("kind") {
			value := apiv1.StorageKind(kind)
			params.Kind = &value
		}

		return a.run(command, readRecord, pagesLimit(paging.all, thingLimit), func(ctx context.Context, s *session) error {
			columns := projectLsColumns(storageColumns(ctx, s), projection)
			stream := newRowStream(a, command, paging.all, columns)
			defer stream.end()

			result, err := readEachPage[apiv1.Storage](paging.all, func(cursor *string) ([]byte, error) {
				params.Cursor = cursor
				response, err := s.client.ListStorageWithResponse(ctx, &params)
				if err != nil {
					return nil, err
				}
				if _, err := answered(response.JSON200, response.Status()); err != nil {
					return nil, err
				}
				return response.Body, nil
			}, stream.page)
			if err != nil {
				return err
			}
			if err := stream.print(result); err != nil {
				return err
			}
			if len(result.items) == 0 && result.last.NextCursor == nil {
				a.noteEmptyStorageList(command, kind)
			}
			return nil
		})
	}

	return command
}

func (a *app) noteEmptyStorageList(command *cobra.Command, kind string) {
	filesystem := step{"to add a folder of this machine", "varve storage add PATH"}
	bucket := step{"to add a Bucket", "varve storage add s3://BUCKET"}

	switch apiv1.StorageKind(kind) {
	case apiv1.StorageKindFilesystem:
		a.note(command, "no Filesystems added yet", filesystem)
	case apiv1.StorageKindBucket:
		a.note(command, "no Buckets added yet", bucket)
	default:
		a.note(command, "no storage added yet", filesystem, bucket)
	}
}

func (a *app) newStorageShow() *cobra.Command {
	command := &cobra.Command{
		Use:   "show STORAGE",
		Short: "Show one Filesystem or Bucket",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		storage, err := parseOperand(a.host, operandStorage, args[0])
		if err != nil {
			return err
		}

		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			storage, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			response, err := s.client.GetStorageWithResponse(ctx, storage)
			if err != nil {
				return err
			}
			shown, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), storageColumns(ctx, s), *shown)
			}
			if err := writeFields(command.OutOrStdout(), storageFields(ctx, s, *shown, true)); err != nil {
				return err
			}
			a.notePlainHTTPEndpoint(command, *shown)

			return nil
		})
	}

	return command
}

// plainHTTPEndpointNote is what storage add and storage show say of a
// Bucket whose endpoint has the scheme http, and what a command that sends
// it credentials says once in a run (noteCredentialedUse): what
// reaches whoever is on the network path.
const plainHTTPEndpointNote = "requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network"

// notePlainHTTPEndpoint writes plainHTTPEndpointNote, with the endpoint it
// names on the line below, when storage is a Bucket whose endpoint has the
// scheme http. writeMessage escapes both; with json or tsv nothing is
// written.
func (a *app) notePlainHTTPEndpoint(command *cobra.Command, storage apiv1.Storage) {
	endpoint, ok := plainHTTPEndpoint(storage)
	if !ok {
		return
	}

	a.note(command, plainHTTPEndpointNote, step{label: "endpoint", text: redactedEndpoint(endpoint)})
}

// noteCredentialedUse writes plainHTTPEndpointNote when storage is a
// Bucket whose endpoint has the scheme http, once for each endpoint in a
// run of varve. A command calls it where its answer shows it sent, or
// tried to send, a request that carries the Bucket's credentials, as the
// command's rules in api/v1/spec/cli/commands/ say; whether or not the
// command then fails. With json or tsv nothing is written, and the
// endpoint is not marked, so a later command of the run that writes text
// still prints the note.
func (s *session) noteCredentialedUse(storage apiv1.Storage) {
	if anonymous, _ := s.command.Flags().GetBool("anonymous"); anonymous {
		return
	}
	if s.app.format == formatJSON || s.app.format == formatTSV {
		return
	}
	endpoint, ok := plainHTTPEndpoint(storage)
	if !ok || s.app.notedEndpoints[endpoint] {
		return
	}

	if s.app.notedEndpoints == nil {
		s.app.notedEndpoints = map[string]bool{}
	}
	s.app.notedEndpoints[endpoint] = true
	s.app.notePlainHTTPEndpoint(s.command, storage)
}

// noteListingUse is noteCredentialedUse for a listing that a command
// started, joined or carried on: for the storage the inventory lists, read
// by its ID, unless the inventory is anonymous, made without credentials.
// The listing is made in the mode the inventory records, so a Bucket
// recorded anonymous since the inventory began is still listed with
// credentials and still gets the note.
func (s *session) noteListingUse(ctx context.Context, inventory apiv1.Inventory) {
	if inventory.Anonymous || s.app.format == formatJSON || s.app.format == formatTSV {
		return
	}
	storage, err := s.getStorage(ctx, string(inventory.StorageID))
	if err != nil {
		return
	}

	listed := *storage
	listed.Anonymous = inventory.Anonymous
	s.noteCredentialedUse(listed)
}

// plainHTTPEndpoint is the endpoint of shown when it is a Bucket whose
// endpoint has the scheme http and that is not read anonymously, without
// credentials.
func plainHTTPEndpoint(shown apiv1.Storage) (string, bool) {
	endpoint := optionOf(shown, storage.OptionEndpointURL)
	if shown.Anonymous || endpoint == "" {
		return "", false
	}
	scheme, _, found := strings.Cut(endpoint, "://")
	if !found || !strings.EqualFold(scheme, "http") {
		return "", false
	}

	return endpoint, true
}

// storageFields are the lines of storage show, in the contract's order. A
// line whose value is null is left out, unless the contract gives the word
// it prints.
func storageFields(ctx context.Context, s *session, storage apiv1.Storage, showVolumeID bool) []field {
	var marks machineMarks
	if filesystem := storage.Filesystem; filesystem != nil && filesystem.MachineID != "" {
		marks = s.machineMarks(ctx)
	}
	return storageDetails(ctx, s, storage, marks, showVolumeID)
}

func storageDetails(ctx context.Context, s *session, storage apiv1.Storage, marks machineMarks, showVolumeID bool) []field {
	root := s.rooted(ctx, storage)
	rootAddress := root.at("")
	filesystem := storage.Filesystem

	lines := []field{{"Address", printable(rootAddress)}}
	if storage.Slug != nil {
		lines = append(lines, field{"Slug", printable(*storage.Slug)})
	}
	lines = append(lines,
		field{"ID", printable(storage.ID)},
		field{"Kind", printable(string(storage.Kind))},
	)
	if storage.Protocol != nil {
		lines = append(lines, field{"Protocol", printable(string(*storage.Protocol))})
	}
	lines = append(lines, field{"URI", printable(storage.URI)})

	if filesystem != nil {
		marker := "not required"
		if filesystem.MarkerRequired {
			marker = "required"
		}
		machine := marks.mark(s.machineSlug(ctx, filesystem.MachineID), filesystem.MachineID)
		lines = append(lines,
			field{"Machine", printable(machine)},
			field{"Path", printablePath(filesystem.Path)},
		)
		if id := filesystem.VolumeID; showVolumeID && id != nil {
			lines = append(lines, field{"Volume ID", printable(id.Kind + " " + id.Value)})
		}
		lines = append(lines, field{"Marker", marker})
	}
	if storage.Description != nil {
		lines = append(lines, field{"Description", printable(*storage.Description)})
	}
	lines = append(lines, tagFields(storage.Tags)...)
	if len(storage.Attributes) > 0 {
		lines = append(lines, field{"Attributes", attributeLines(storage.Attributes)})
	}

	live := "off"
	if storage.LiveListing {
		live = "on"
	}
	inventory := "none"
	if storage.InventoryID != nil {
		inventory = printable(*storage.InventoryID)
	}
	lines = append(lines,
		field{"Live listing", live},
		field{"Inventory retention", printable(string(storage.InventoryRetention))},
		field{"Inventory", inventory},
	)
	lines = append(lines, inventoryUseFields(storage.InventoryUse)...)

	switch {
	case storage.CloudAccountID != nil:
		account, ok := s.cloudAccountSlug(ctx, *storage.CloudAccountID)
		if !ok {
			account = *storage.CloudAccountID
		}
		lines = append(lines, field{"Cloud account", printable(account)})
	case storage.Kind == apiv1.StorageKindBucket:
		lines = append(lines, field{"Cloud account", "none"})
	}
	if storage.Anonymous {
		lines = append(lines, field{"Access", "anonymous"})
	}
	if storage.Reader != nil {
		lines = append(lines, field{"Reader", printable(string(*storage.Reader))})
	}
	lines = append(lines, providerFields(storage)...)

	return append(lines,
		field{"Added", lineTime(storage.CreatedAt)},
		field{"Updated", lineTime(storage.UpdatedAt)},
	)
}

// parseReader is the reader a --reader flag names: client or server.
func parseReader(value string) (apiv1.StorageReader, error) {
	reader := apiv1.StorageReader(value)
	if !reader.Valid() {
		return "", mistakef("--reader needs client or server, got %q", displayOperand(value))
	}
	return reader, nil
}

// inventoryUseFields renders the inventory receipt shared by storage show and inventory use.
func inventoryUseFields(receipt *apiv1.InventoryUse) []field {
	if receipt == nil {
		return nil
	}

	var lines []field
	if receipt.Location != nil {
		lines = append(lines, field{"Inventory location", printable(*receipt.Location)})
	}
	lines = append(lines, field{"Inventory digest", printable(string(receipt.ManifestDigest))})
	if receipt.PublishedAt != nil {
		lines = append(lines, field{"Inventory published", lineTime(*receipt.PublishedAt)})
	}
	lines = append(lines, field{"In use since", lineTime(receipt.PutInUseAt)})
	if space := receipt.Space; space != nil {
		lines = append(lines, field{"Volume space", fmt.Sprintf("%s available of %s", formatBytes(space.AvailableBytes), formatBytes(space.TotalBytes))})
	}
	return lines
}

// providerFields are the lines of a Bucket's options and pricing settings.
func providerFields(shown apiv1.Storage) []field {
	var lines []field
	optionalLine := func(label string, value *string) {
		if value != nil {
			lines = append(lines, field{label, printable(*value)})
		}
	}

	protocol := storage.BucketProtocol{}
	if shown.Protocol != nil {
		protocol, _ = storage.ProtocolNamed(*shown.Protocol)
	}
	for _, each := range shownOptions(shown) {
		option, known := protocol.Option(each.name)
		label := option.Label
		switch {
		case !known:
			label = each.name
		case option.Type == source.OptionBool:
			each.value = yesNo(each.value == "true")
		}
		optionalLine(label, &each.value)
	}
	if note := priceListNote(shown.Pricing); note != "" {
		lines = append(lines, field{"Cost estimate", note})
	}
	if pricing := shown.PricingSettings; pricing != nil {
		if pricing.Location != nil {
			location := *pricing.Location
			if pricing.LocationType != nil {
				location += " (" + string(*pricing.LocationType) + ")"
			}
			if pricing.DataLocations != nil {
				location += " " + strings.Join(*pricing.DataLocations, " + ")
			}
			optionalLine("Location", &location)
		}
		optionalLine("Region", pricing.Region)
		optionalLine("Account kind", (*string)(pricing.AccountKind))
		optionalLine("Redundancy", (*string)(pricing.Redundancy))
	}

	return lines
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}

	return "no"
}
