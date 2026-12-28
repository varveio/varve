// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// storageCheckRules are the pairs of storage check's flags that exclude each
// other.
var storageCheckRules = rules{excludes: append(optionExcludes(false), [2]string{"anonymous", "cloud-account"})}

func (a *app) newStorageCheck() *cobra.Command {
	var options optionFlags
	var cloudAccount string
	command := &cobra.Command{
		Use:   "check STORAGE|URI",
		Short: "Check that a Bucket can be read",
		Args:  operands([]string{"STORAGE|URI"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)
	command.Flags().Bool("anonymous", false, "Read a public Bucket without credentials")
	stringFlag(command, &cloudAccount, "cloud-account", "", "CLOUD_ACCOUNT", "The cloud account to read it with")
	options.add(command, false)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := storageCheckRules.check(command); err != nil {
			return err
		}
		if err := a.host.grammar().refuseSignature(args[0]); err != nil {
			return err
		}
		typed, form := typedFlags(command.Flags()), storageAddForm(args[0])
		for _, name := range slices.Sorted(slices.Values(slices.Concat([]string{"anonymous", "cloud-account"}, optionFlagNames(false)))) {
			switch {
			case command.Flags().Changed(name) && form == addPath:
				return mistakef("--%s is taken only with a URI: a recorded Bucket is checked by its own settings", name)
			case command.Flags().Changed(name) && !addFlagTakes(name, form):
				return mistakef("--%s cannot be used with %s", name, form)
			}
		}
		if form == addPath {
			return a.checkRecorded(command, args[0])
		}

		rawScheme := strings.TrimSuffix(string(form), "://")
		protocol, ok := storage.ProtocolOfScheme(rawScheme)
		isAlias := false
		if !ok {
			protocol, _, isAlias = storage.ProtocolOfAlias(rawScheme)
		}
		name, err := uriBucket(args[0], string(form), len(protocol.Address))
		if err != nil {
			return err
		}
		body := apiv1.CheckStorageRequest{URI: string(form) + name}
		given := options.typed(typed, false)
		var pending *source.AliasLookup
		if isAlias {
			exp, err := source.ExpandAlias(body.URI, optionStrings(given))
			if err != nil {
				return aliasMistake(err, protocol, args[0])
			}
			body.URI = exp.Address
			if exp.Pending != nil {
				pending = exp.Pending
			} else if wireOpts := optionValuesFromText(protocol, exp.Options); len(wireOpts) > 0 {
				body.Options = &wireOpts
			}
		} else {
			if len(given) > 0 {
				body.Options = &given
			}
			if region, named := given[storage.OptionRegion].(string); named && !typed("endpoint-url") {
				if err := checkAWSRegion(region); err != nil {
					return err
				}
			}
		}
		if typed("anonymous") {
			body.Anonymous = new(true)
		}
		if typed("cloud-account") {
			if cloudAccount, err = parseOperand(a.host, operandCloudAccount, cloudAccount); err != nil {
				return err
			}
		}
		return a.checkURI(command, protocol, body, cloudAccount, pending)
	}

	return command
}

// checkRecorded checks the Bucket named by its own settings: this command
// reads one the server leaves to its clients.
func (a *app) checkRecorded(command *cobra.Command, word string) error {
	operand, err := parseOperand(a.host, operandStorage, word)
	if err != nil {
		return err
	}
	return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
		name, err := s.storageName(ctx, operand)
		if err != nil {
			return err
		}
		named, err := s.getStorage(ctx, name)
		if err != nil {
			return err
		}
		label := s.storageLabel(ctx, named.ID)
		here := s.readsBucketOnClient(*named)
		if here || named.Kind == apiv1.StorageKindFilesystem {
			// This command answers in place of the server, which refuses first.
			if err := s.refuseReadOnly(ctx); err != nil {
				return err
			}
		}
		if named.Kind == apiv1.StorageKindFilesystem {
			return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "storage"},
				label+" is a Filesystem; varve machine check reports on a machine's disks")
		}

		if here && !named.LiveListing {
			id, err := extid.ParseStorageID(named.ID)
			if err != nil {
				return err
			}
			return storage.LiveListingOff(id)
		}
		if named.Protocol != nil {
			s.storageProtocol = *named.Protocol
		}

		var check storageChecked
		bucket, err := s.clientBucketFor(ctx, *named, false)
		switch {
		case isCode(err, apierr.CodeStorageNotListable):
			check, err = storageCheckedHere(storage.BucketCheck{Reason: storage.ReasonNotListable}, nil)
		case err != nil:
			return err
		case bucket != nil:
			check, err = s.checkHereAsClient(ctx, bucket.record, nil)
		default:
			var response *apiv1.CheckStorageResponse
			if response, err = s.client.CheckStorageWithResponse(ctx, named.ID); err == nil {
				check, err = checkedByServer(response.JSON200, response.Body, response.Status())
			}
		}
		if err != nil {
			return err
		}
		s.noteChecked(*named, check)
		return s.writeStorageCheck(command.OutOrStdout(), label, checkReader{anonymous: named.Anonymous, here: here}, check,
			func(flags []string) step {
				return step{"to fix it", a.commandLine(programName+" storage edit", append([]string{label}, flags...)...)}
			})
	})
}

// checkURI checks the Bucket body describes. A server whose new Buckets are
// read by its clients refuses, and this command then reads it.
func (a *app) checkURI(command *cobra.Command, protocol storage.BucketProtocol, body apiv1.CheckStorageRequest, cloudAccount string, pending *source.AliasLookup) error {
	return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
		s.storageProtocol = protocol.Name
		if pending != nil {
			address, resolvedOptions, err := resolvePendingAlias(ctx, protocol, pending, body.Anonymous != nil && *body.Anonymous)
			if err != nil {
				return err
			}
			body.URI = address
			if len(resolvedOptions) > 0 {
				body.Options = &resolvedOptions
			}
		}
		var profile *string
		if cloudAccount != "" {
			account, err := getCloudAccount(ctx, s, cloudAccount)
			if err != nil {
				return err
			}
			body.CloudAccountID = &account.ID
			if account.Aws != nil {
				profile = account.Aws.Profile
			}
		}

		var check storageChecked
		reader := checkReader{anonymous: body.Anonymous != nil}
		response, err := s.client.CheckNewStorageWithResponse(ctx, body)
		switch {
		case err == nil:
			check, err = checkedByServer(response.JSON200, response.Body, response.Status())
		case s.endpoint != "" && refusedReason(err) == storage.ReasonClientReader:
			reader.here = true
			check, err = s.checkNewHere(ctx, body, profile)
		}
		if err != nil {
			return err
		}
		asked := apiv1.Storage{Kind: apiv1.StorageKindBucket, URI: body.URI}
		if body.Options != nil {
			asked.Options = *body.Options
		}
		s.noteChecked(asked, check)
		return s.writeStorageCheck(command.OutOrStdout(), body.URI, reader, check,
			func(flags []string) step { return step{"to use it", a.commandLine("add", flags...)} })
	})
}

// refuseReadOnly is the refusal of a read-only server. A server that does not
// say whether it is one gets nothing read in its place.
func (s *session) refuseReadOnly(ctx context.Context) error {
	if s.endpoint == "" {
		return nil
	}
	record, err := s.getRecord(ctx)
	if err != nil {
		return err
	}
	if record.Server.ReadOnly {
		return newFailure(apierr.CodeReadOnly, map[string]any{"reason": "operation"}, "This Varve server is read-only.")
	}
	return nil
}

// noteChecked prints the note of a credentialed read of bucket, unless check
// answered without asking its provider.
func (s *session) noteChecked(bucket apiv1.Storage, check storageChecked) {
	if reason := check.answer.Reason; reason == nil || *reason != storage.ReasonNotListable {
		s.noteCredentialedUse(bucket)
	}
}

// refusedReason is the reason a failure's details give, "" for none.
func refusedReason(err error) string {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return ""
	}
	return failureDetails(failure.Details()).text("reason")
}

// checkNewHere reads the Bucket body describes with this command's own
// credentials.
func (s *session) checkNewHere(ctx context.Context, body apiv1.CheckStorageRequest, profile *string) (storageChecked, error) {
	bucket, err := storage.ParseBucketURI(body.URI)
	if err != nil {
		return storageChecked{}, err
	}
	bucket.Anonymous = body.Anonymous
	if body.Options != nil {
		bucket.Options = make(map[string]string, len(*body.Options))
		for name, value := range *body.Options {
			bucket.Options[name] = fmt.Sprint(value)
		}
	}
	record, assumed, err := bucket.ToCheck()
	if err != nil {
		return storageChecked{}, err
	}
	record.CloudAccountAWSProfile = profile
	if err := swathlist.IgnoreEndpointEnvironment(); err != nil {
		return storageChecked{}, err
	}
	return s.checkHereAsClient(ctx, record, assumed)
}

// checkHereAsClient is the answer of a server's check of record, made here.
// assumed are the options the request did not give.
func (s *session) checkHereAsClient(ctx context.Context, record storage.BucketRecord, assumed map[string]string) (storageChecked, error) {
	if s.app.checkBucket == nil {
		return storageChecked{}, newFailure(apierr.CodeUnavailable, nil, "this "+programName+" reads no Bucket itself")
	}
	check, err := s.app.checkBucket(ctx, record)
	if err != nil {
		return storageChecked{}, err
	}

	return storageCheckedHere(check, assumed)
}

// storageCheckedHere is check as a server would answer it.
func storageCheckedHere(check storage.BucketCheck, assumed map[string]string) (storageChecked, error) {
	answer := apiv1.StorageCheck{Reachable: check.Reason == "", SuggestedOptions: apiv1.OptionValues{}}
	suggested := check.Suggested
	if answer.Reachable {
		suggested = assumed
	} else {
		answer.Reason = &check.Reason
	}
	for name, value := range suggested {
		answer.SuggestedOptions[name] = value
	}
	body, err := json.Marshal(answer)
	return storageChecked{answer: answer, body: body}, err
}

// storageChecked is the answer of a check, with its JSON as it was given.
type storageChecked struct {
	answer apiv1.StorageCheck
	body   []byte
}

func checkedByServer(answer *apiv1.StorageCheck, body []byte, status string) (storageChecked, error) {
	answer, err := answered(answer, status)
	if err != nil {
		return storageChecked{}, err
	}
	return storageChecked{answer: *answer, body: body}, nil
}

// writeStorageCheck writes checked, of the Bucket label names, and fix, given
// the flags that set the options it suggests. A Bucket that cannot be read
// ends the command with exit 1.
func (s *session) writeStorageCheck(writer io.Writer, label string, reader checkReader, checked storageChecked, fix func(flags []string) step) error {
	check := checked.answer
	if s.app.format == formatJSON {
		if err := writeJSON(writer, checked.body); err != nil {
			return err
		}
	} else {
		text := printable(label) + " can be read"
		if !check.Reachable {
			cause := ""
			if check.Reason != nil {
				cause = *check.Reason
			}
			text = printable(label) + " cannot be read: " + checkWords(cause, reader)
		}
		if _, err := fmt.Fprintln(writer, text); err != nil {
			return err
		}
		if flags := suggestedFlags(s.storageProtocol, check.SuggestedOptions); len(flags) > 0 {
			step := fix(flags)
			if _, err := fmt.Fprintf(writer, "  %s: %s\n", step.label, step.text); err != nil {
				return err
			}
		}
	}
	if !check.Reachable {
		return errReported
	}
	return nil
}

// checkReader is how a check read the Bucket: without credentials, or with
// those of this command rather than the server's.
type checkReader struct{ anonymous, here bool }

// checkWords is a reason of StorageCheck in words. One this varve does not
// know is printed as the server gave it.
func checkWords(reason string, reader checkReader) string {
	switch reason {
	case "access_denied":
		if reader.here && !reader.anonymous {
			return "access was denied or this command found no credentials for it"
		}
		return strings.TrimSuffix(bucketAccessDeniedReason(reader.anonymous), ".")
	case "not_found":
		return "the provider has no such bucket"
	case "host_not_found":
		return "its host was not found, so its address or a setting is likely wrong"
	case "network":
		return "the provider did not answer"
	case "region_redirect":
		return "the bucket is in another region"
	case storage.ReasonNotListable:
		return programName + " does not list a Bucket of this kind"
	default:
		return printable(reason)
	}
}

// suggestedFlags are the flags that give options of protocol, each with its
// value.
func suggestedFlags(protocol string, options apiv1.OptionValues) []string {
	var flags []string
	for _, name := range slices.Sorted(maps.Keys(options)) {
		eachOptionFlag(false, func(of storage.BucketProtocol, option storage.BucketOption, form storage.OptionFlag) {
			if of.Name == protocol && option.Name == name && form.Sets == storage.OptionSetValue {
				flags = append(flags, "--"+form.Name, printable(fmt.Sprint(options[name])))
			}
		})
	}
	return flags
}
