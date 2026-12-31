// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// addForm is the form of storage add's operand, which says the kind of
// storage before any request.
type addForm string

const (
	addPath       addForm = "a path"
	addImportOnly addForm = "an import-only URI"
)

// addPathFlags are the flags of storage add that only a PATH takes, and
// addURIFlags those that only a Bucket's URI takes: the contract's `for`.
// A flag that only one provider's form takes is one of flagProvider; any
// other takes every form.
var (
	addPathFlags = []string{"mount-only", "write-marker", "no-refresh", "machine"}
	addURIFlags  = []string{"anonymous", "reader", "lookup-location", "cloud-account"}
)

// addFlagTakes reports whether the storage add flag name takes form.
func addFlagTakes(name string, form addForm) bool {
	if protocol, found := storage.ProtocolOf(flagProvider(name, false)); found {
		if formProto, _, ok := storage.ProtocolOrAlias(strings.TrimSuffix(string(form), "://")); ok {
			return formProto.Provider == protocol.Provider
		}
		return false
	}
	if form == addImportOnly {
		return !slices.Contains(addPathFlags, name) && !slices.Contains(addURIFlags, name)
	}
	if proto, found := storage.TreeProtocolForScheme(strings.TrimSuffix(string(form), "://")); found {
		return (name == "reader" && proto.Capabilities.List) || (!slices.Contains(addPathFlags, name) && !slices.Contains(addURIFlags, name))
	}
	switch {
	case slices.Contains(addPathFlags, name):
		return form == addPath
	case slices.Contains(addURIFlags, name):
		return form != addPath
	default:
		return true
	}
}

// storageAddRules are the pairs of storage add's flags that exclude each
// other, in the contract's order.
var storageAddRules = rules{excludes: append(optionExcludes(false), [][2]string{
	{"live-listing", "no-live-listing"},
	{"anonymous", "cloud-account"},
	{"machine", "no-refresh"},
}...)}

// storageAddFlags are the values of storage add's flags.
type storageAddFlags struct {
	retention    string
	reader       string
	slug         string
	description  string
	tags         []string
	attributes   []string
	attrJSON     []string
	cloudAccount string
	machine      string
	options      optionFlags
	pricing      pricingValues
}

func (a *app) newStorageAdd() *cobra.Command {
	var given storageAddFlags
	command := &cobra.Command{
		Use:   "add PATH|URI",
		Short: "Add a Filesystem or Bucket to the record",
		Args:  operands([]string{"PATH|URI"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	flags := command.Flags()
	stringFlag(command, &given.slug, "slug", "", "SLUG", "The handle to give it")
	stringFlag(command, &given.description, "description", "d", "TEXT", "Set the description")
	arrayFlag(command, &given.tags, "tag", "t", formKeyValue, "Set a tag")
	arrayFlag(command, &given.attributes, "attr", "", formKeyValue, `Set an attribute string (repeat KEY for a string set; KEY=a,b writes literal "a,b")`)
	arrayFlag(command, &given.attrJSON, "attr-json", "", formKeyJSON, "Set an attribute to a JSON string, string array, number or boolean ([] removes key)")
	flags.Bool("live-listing", false, "Let Varve read it directly (the default for a disk)")
	flags.Bool("no-live-listing", false, "Read it only from an inventory (the default for a bucket)")
	stringFlag(command, &given.retention, "inventory-retention", "", "RETENTION", "Inventories made by Varve to keep: latest, two (the default) or all")
	flags.Bool("mount-only", false, "Refuse a folder that is not the top of its mount")
	flags.Bool("write-marker", false, "Also write the file .varveio-fs at the top of the disk")
	flags.Bool("no-refresh", false, "Do not read the folder's size when registering it")
	stringFlag(command, &given.machine, "machine", "", "MACHINE", "The machine the disk is on, when it is not the server's")
	flags.Bool("import-only", false, "Add an import-only external filesystem by its canonical URI (never fetched over the network)")
	flags.Bool("lookup-location", false, "Read and store the provider location in place of stated settings (S3 uses the stated region if skipped)")
	flags.Bool("anonymous", false, "A public bucket, read without credentials")
	stringFlag(command, &given.reader, "reader", "", "READER", "client: only the client that runs a command reads the storage; server: only the server")
	stringFlag(command, &given.cloudAccount, "cloud-account", "", "CLOUD_ACCOUNT", "The cloud account it belongs to")
	given.options.add(command, false)
	given.pricing.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (storageAddRules).check(command); err != nil {
			return err
		}
		prepared, err := storageAddRequest(a.host, command, args[0], given)
		if err != nil {
			return err
		}
		body := prepared.body
		machine, err := a.diskMachine(command, body.Filesystem != nil && body.Filesystem.ExternalURI == nil, given.machine)
		if err != nil {
			return err
		}
		typed := typedToAdd(command, given)
		lookupLocation := body.LookupLocation != nil
		if lookupLocation {
			typed["lookup-location"] = nil
		}

		return a.run(command, writeRecord, addLimit, func(ctx context.Context, s *session) error {
			s.storageProtocol = prepared.protocolName
			if prepared.bucket.pending != nil {
				if err := prepared.bucket.resolve(ctx, body.Anonymous != nil && *body.Anonymous); err != nil {
					return err
				}
				var uri string
				prepared.bucket.apply(&uri, &body.Options)
				body.URI = &uri
			}
			if prepared.cloudAccount != "" {
				account, err := getCloudAccount(ctx, s, prepared.cloudAccount)
				if err != nil {
					return err
				}
				body.CloudAccountID = &account.ID
				s.link = accountLink{bucket: s.storageProtocol, account: account.Provider}
			}
			disk, folder, err := s.diskToAdd(ctx, &body, machine, !command.Flags().Changed("machine"))
			if err != nil {
				return err
			}

			response, err := s.client.AddStorageWithResponse(ctx, body)
			if isCode(err, apierr.CodeStorageConflict) && a.format != formatJSON {
				return s.explainConflict(ctx, err, typed)
			}
			if err != nil {
				return err
			}
			result := response.JSON201
			if result == nil {
				result = response.JSON200
			}
			if result, err = answered(result, response.Status()); err != nil {
				return err
			}
			answer := response.Body
			if disk != nil {
				if err := disk.refuseUnmarked(result.Storage, a.host, s.addressed(ctx, result.Storage, "").label()); err != nil {
					return err
				}
			}
			if folder.path != "" {
				registration, registered, err := s.registerHere(ctx, result.Storage, folder)
				if err != nil {
					return s.notRegisteredHere(ctx, result.Storage, folder, err)
				}
				result.RegistrationResult = registration
				if answer, err = withMembers(answer, map[string]json.RawMessage{"registration_result": registered}); err != nil {
					return err
				}
			}
			if disk != nil && disk.write {
				outcome := disk.writeMarker(ctx, result.Storage.ID)
				result.Marker = &outcome
				marker, err := json.Marshal(outcome)
				if err != nil {
					return err
				}
				members := map[string]json.RawMessage{"marker": marker}
				if outcome.Outcome != apiv1.MarkerOutcomeOutcomeFailed && !result.Storage.Filesystem.MarkerRequired {
					if result.Storage, members["storage"], err = disk.recordMarker(ctx, s, result.Storage); err != nil {
						return err
					}
				}
				if answer, err = withMembers(answer, members); err != nil {
					return err
				}
			}

			switch a.format {
			case formatJSON:
				err = writeJSON(command.OutOrStdout(), answer)
			case formatTSV:
				err = writeOneTSV(a, command.OutOrStdout(), storageColumns(ctx, s), result.Storage)
			default:
				err = writeStorageAdded(ctx, s, *result)
			}
			if err == nil && result.Marker != nil && result.Marker.Outcome == apiv1.MarkerOutcomeOutcomeFailed {
				return errReported
			}
			return err
		})
	}

	return command
}

// preparedStorageAdd holds an offline-validated addStorage request together
// with the Bucket protocol, any pending alias lookup, and the cloud account
// operand to resolve before sending the request.
type preparedStorageAdd struct {
	body         apiv1.CreateStorageRequest
	protocolName string
	protocol     storage.BucketProtocol
	bucket       preparedBucketURI
	cloudAccount string
}

// storageAddRequest builds the addStorage body from the operand and the
// flags, with a Bucket's protocol, the cloud account to resolve, and any
// pending reader-side alias lookup, and finds the mistakes the operand's form
// makes: a flag of another form, s3:// without --s3-region, a URI with a key.
func storageAddRequest(h host, command *cobra.Command, word string, given storageAddFlags) (preparedStorageAdd, error) {
	if err := h.grammar().refuseAddress(word); err != nil {
		return preparedStorageAdd{}, err
	}

	flags := command.Flags()
	importOnly, _ := flags.GetBool("import-only")
	form := storageAddForm(word)
	if importOnly {
		form = addImportOnly
	}
	names := slices.Concat(addPathFlags, addURIFlags, optionFlagNames(false))
	for _, flag := range pricingFlags {
		names = append(names, flag.name)
	}
	for _, name := range slices.Sorted(slices.Values(names)) {
		if flags.Changed(name) && !addFlagTakes(name, form) {
			return preparedStorageAdd{}, mistakef("--%s cannot be used with %s", name, form)
		}
	}

	if err := checkAttributeSetters(given.attributes, given.attrJSON); err != nil {
		return preparedStorageAdd{}, err
	}

	tags, err := newTags(given.tags)
	if err != nil {
		return preparedStorageAdd{}, err
	}

	prepared := preparedStorageAdd{
		body: apiv1.CreateStorageRequest{Tags: tags},
	}
	if attrs := buildAttributeValues(given.attributes, given.attrJSON); len(attrs) > 0 {
		wireAttrs := apiv1.Attributes(attrs)
		prepared.body.Attributes = &wireAttrs
	}
	typed := typedFlags(flags)
	switch {
	case form == addImportOnly:
		uri := word
		prepared.body.Filesystem = &apiv1.NewFilesystem{ExternalURI: &uri}
		prepared.protocolName = storage.ExternalFilesystemProtocolName
	case form == addPath:
		if err := writeFilesystemAdd(h, &prepared.body, word, typed); err != nil {
			return preparedStorageAdd{}, err
		}
	default:
		rawScheme := strings.TrimSuffix(string(form), "://")
		if remoteProto, isRemote := storage.TreeProtocolForScheme(rawScheme); isRemote {
			if err := writeRemoteFilesystemAdd(&prepared.body, remoteProto, word); err != nil {
				return preparedStorageAdd{}, err
			}
			prepared.protocolName = remoteProto.Name
		} else {
			described, alias, _ := storage.ProtocolOrAlias(rawScheme)
			bucket, err := prepareBucketURI(described, alias, word, given.options.typed(typed, false), typed, true)
			if err != nil {
				return preparedStorageAdd{}, err
			}
			var uri string
			bucket.apply(&uri, &prepared.body.Options)
			prepared.body.URI = &uri
			prepared.body.PricingSettings = given.pricing.settings(typed)
			prepared.protocolName = described.Name
			prepared.protocol = described
			prepared.bucket = bucket
		}
	}
	if typed("slug") {
		prepared.body.Slug = &given.slug
	}
	if typed("description") {
		prepared.body.Description = &given.description
	}
	if typed("inventory-retention") {
		value := apiv1.InventoryRetention(given.retention)
		prepared.body.InventoryRetention = &value
	}
	switch {
	case typed("live-listing"):
		prepared.body.LiveListing = boolOf(true)
	case typed("no-live-listing"):
		prepared.body.LiveListing = boolOf(false)
	}
	if typed("anonymous") {
		prepared.body.Anonymous = boolOf(true)
	}
	if typed("reader") {
		reader, err := parseReader(given.reader)
		if err != nil {
			return preparedStorageAdd{}, err
		}
		prepared.body.Reader = &reader
	}

	if typed("lookup-location") {
		prepared.body.LookupLocation = boolOf(true)
	}

	if !typed("cloud-account") {
		return prepared, nil
	}
	cloudAccount, err := parseOperand(h, operandCloudAccount, given.cloudAccount)
	if err != nil {
		return preparedStorageAdd{}, err
	}
	prepared.cloudAccount = cloudAccount
	return prepared, nil
}

// writeFilesystemAdd sets the filesystem of a request for the disk that has
// the folder word.
func writeFilesystemAdd(h host, body *apiv1.CreateStorageRequest, word string, typed func(string) bool) error {
	path, err := serverPath(h, "PATH", word)
	if err != nil {
		return err
	}
	body.Filesystem = &apiv1.NewFilesystem{Path: path}
	if typed("mount-only") {
		body.Filesystem.MountOnly = new(true)
	}
	if typed("write-marker") {
		body.Filesystem.WriteMarker = new(true)
	}
	if typed("no-refresh") {
		body.Refresh = new(false)
	}
	return nil
}

// checkAWSRegion refuses, as a mistake of the command line, the --s3-region
// of an S3 Bucket at AWS itself that is not shaped like an AWS region. It
// checks the shape alone: it keeps no list of regions and asks no
// provider. A Bucket at an endpoint takes any region, since an
// S3-compatible store names its own.
func checkAWSRegion(region string) error {
	if storage.ValidAWSRegion(region) {
		return nil
	}

	return mistakef("--s3-region needs an AWS region such as us-east-1, got %q", displayWord(region))
}

func boolOf(value bool) *bool {
	return &value
}

// storageAddForm reads the form of storage add's operand by its scheme
// alone, that of a Bucket protocol, registered alias, or remote Filesystem
// protocol; any word that is not such a URI, file:// included, is a PATH.
func storageAddForm(word string) addForm {
	scheme, _, isURI := strings.Cut(word, "://")
	if !isURI {
		return addPath
	}
	if _, _, known := storage.ProtocolOrAlias(scheme); known {
		return addForm(scheme + "://")
	}
	if _, remote := storage.TreeProtocolForScheme(scheme); remote {
		return addForm(scheme + "://")
	}

	return addPath
}

// writeRemoteFilesystemAdd checks that a remote Filesystem URI such as
// hdfs://analytics names only the storage (no path, userinfo, query or
// fragment) before sending addStorage.
func writeRemoteFilesystemAdd(body *apiv1.CreateStorageRequest, protocol storage.TreeProtocol, word string) error {
	scheme := protocol.Scheme + "://"
	rest := strings.TrimPrefix(word, scheme)
	parts := len(protocol.Address)
	components := strings.SplitN(rest, "/", parts+1)
	head := strings.Join(components[:min(parts, len(components))], "/")
	if strings.ContainsAny(head, "@?#") {
		return mistakef("%q is not a %s URI", displayWord(word), protocol.Label)
	}
	if len(components) > parts && components[parts] != "" {
		without := scheme + head
		_, kept := redacted(word)
		if len(without) > kept {
			return mistakef("%s names a path", displayWord(word))
		}
		return mistakef("%s names a path; the Filesystem's URI is %s", displayWord(word), without)
	}
	uri := word
	body.URI = &uri
	return nil
}

// uriBucket is what follows the scheme of a bucket's URI: its first parts
// components, the bucket, or the account and container. One "/" at the end
// is no key; anything more is the mistake of a URI that names a key. A
// bucket or container holding @, ? or # (a user, a query or a fragment) or %
// (one of them encoded) is no Bucket URI, refused without echoing what it holds,
// whether or not a key follows it.
func uriBucket(word, scheme string, parts int) (string, error) {
	rest := strings.TrimPrefix(word, scheme)
	components := strings.SplitN(rest, "/", parts+1)
	bucket := strings.Join(components[:min(parts, len(components))], "/")
	if strings.ContainsAny(bucket, "@?#%") {
		return "", mistakef("%q is not a Bucket URI", displayWord(word))
	}

	if len(components) > parts && components[parts] != "" {
		without := scheme + bucket
		_, kept := redacted(word)
		if len(without) > kept {
			return "", mistakef("%s names a key", displayWord(word))
		}
		return "", mistakef("%s names a key; the Bucket's URI is %s", displayWord(word), without)
	}

	return bucket, nil
}

// serverPath makes a PATH or LOCATION, named by operand, absolute on the
// server's machine: a file:// URI is its absolute path, and any other path
// is made absolute against the working directory as a target is. The path
// map does not apply. An empty word, a URI of a Bucket's scheme, and a
// file:// URI that names no absolute path, are mistakes, never read as the
// working directory.
func serverPath(h host, operand, word string) (string, error) {
	grammar := h.grammar()
	if err := grammar.refuseAddress(word); err != nil {
		return "", err
	}

	scheme, err := grammar.scheme(word)
	if err != nil {
		return "", err
	}

	rest, isURI := strings.CutPrefix(word, "file://")
	switch {
	case scheme != "" && scheme != "file":
		return "", mistakef("%q is not a %s", displayWord(word), operand)
	case isURI:
		path, err := grammar.fileURIPath(word, rest)
		if err != nil {
			return "", mistakef("%q is not a %s: a file:// URI names an absolute path, file:///…", displayWord(word), operand)
		}
		return path, nil
	case word == "":
		return "", mistakef("%q is not a %s", displayWord(word), operand)
	}
	if shown, kept := redacted(word); kept > 0 && kept < len(word) {
		// An address with a slash too few is no path to look for or to send. A word
		// masked from its first byte may be a local name.
		return "", mistakef("%q is not a %s", shown, operand)
	}

	return grammar.nativePath(word, true)
}

// writeStorageAdded writes what storage add did: the storage by its label,
// the path it registered, as register words it, and the marker. The
// record's Filesystems are read again, as the one added is new.
func writeStorageAdded(ctx context.Context, s *session, result apiv1.CreateStorageResult) error {
	stdout := s.command.OutOrStdout()
	kind := storageKindWord(result.Storage.Kind)
	s.filesystems = nil
	added := s.addressed(ctx, result.Storage, "")
	label := printable(added.label())

	line := fmt.Sprintf("Added %s %s", kind, label)
	if !result.Created {
		line = fmt.Sprintf("%s %s is already added", kind, label)
	}
	if _, err := fmt.Fprintln(stdout, line); err != nil {
		return err
	}

	if err := writeFields(stdout, storageFields(ctx, s, result.Storage, true)); err != nil {
		return err
	}

	if registration := result.RegistrationResult; registration != nil && registration.Registration != nil {
		at := added
		at.path = registration.Registration.Path
		if err := s.writeReceipt(stdout, at, *registration, "is already registered", true); err != nil {
			return err
		}
	}

	if err := writeMarkerOutcome(s, result.Marker); err != nil {
		return err
	}

	if result.LocationLookupSkipped {
		if _, err := fmt.Fprintln(stdout, "Location lookup skipped"); err != nil {
			return err
		}
	}
	s.app.notePlainHTTPEndpoint(s.command, result.Storage)
	s.noteStorageRegistration(ctx, result, added)
	return nil
}

// noteStorageRegistration suggests the next commands when the storage has no registrations.
func (s *session) noteStorageRegistration(ctx context.Context, result apiv1.CreateStorageResult, root resolved) {
	if result.RegistrationResult != nil {
		return
	}
	if !result.Created {
		limit := 1
		response, err := s.client.ListPathsWithResponse(ctx, result.Storage.ID, &apiv1.ListPathsParams{Limit: &limit})
		if err != nil || response.JSON200 == nil || response.JSON200.Total != 0 {
			return
		}
	}

	const note = "no paths registered yet"
	if root.storage.Slug == nil && root.machine == nil {
		s.app.note(s.command, note)
		return
	}

	const placeholder = "PATH"
	addressPrefix := strings.TrimSuffix(root.at(placeholder), placeholder)
	registerLine := untypable
	if quoted, ok := typedWord(addressPrefix, s.app.windows); ok {
		// Keep the leading angle bracket outside shell quotes.
		registerLine = "varve register <" + quoted + placeholder + ">"
	}
	register := step{"to register a path", registerLine}
	s.app.note(s.command, note, s.folderNoteSteps(ctx, root, register)...)
}

// writeMarkerOutcome writes the line of a marker written or found, and the
// warning of one that failed.
func writeMarkerOutcome(s *session, marker *apiv1.MarkerOutcome) error {
	if marker == nil {
		return nil
	}

	path := marker.Path

	var err error
	switch marker.Outcome {
	case apiv1.MarkerOutcomeOutcomeWritten:
		_, err = fmt.Fprintf(s.command.OutOrStdout(), "Wrote marker %s\n", printable(path))
	case apiv1.MarkerOutcomeOutcomePresent:
		_, err = fmt.Fprintf(s.command.OutOrStdout(), "Marker already at %s\n", printable(path))
	default:
		message := string(marker.Outcome)
		if marker.Error != nil {
			message = marker.Error.Message
		}
		s.app.warn(s.command, "the marker was not written: "+message)
	}
	return err
}

func storageKindWord(kind apiv1.StorageKind) string {
	if kind == apiv1.StorageKindBucket {
		return "Bucket"
	}

	return "Filesystem"
}
