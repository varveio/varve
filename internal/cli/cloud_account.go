// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// getCloudAccount reads the cloud account a slug or an ID names.
func getCloudAccount(ctx context.Context, s *session, name string) (*apiv1.CloudAccount, error) {
	response, err := s.client.GetCloudAccountWithResponse(ctx, name)
	if err != nil {
		return nil, err
	}

	return answered(response.JSON200, response.Status())
}

// cloudAccountOperand allows literal display names that cannot be sent as
// route segments. The cloud-account commands resolve these through the list.
func cloudAccountOperand(h host, word string) (string, error) {
	if word == "." || word == ".." {
		return word, nil
	}

	return parseOperand(h, operandCloudAccount, word)
}

// resolveCloudAccount prefers the slug or ID, then looks for one exact
// display-name match across the account pages. It returns the route
// reference and any detail response that show can use directly.
func resolveCloudAccount(ctx context.Context, s *session, operand string) (string, *apiv1.GetCloudAccountResponse, error) {
	if _, err := extid.ParseAs(operand, extid.CloudAccount); err == nil || storage.ValidSlug(operand) {
		response, err := s.client.GetCloudAccountWithResponse(ctx, operand)
		if !isCode(err, apierr.CodeCloudAccountNotFound) {
			if err != nil {
				return "", nil, err
			}
			if _, err := answered(response.JSON200, response.Status()); err != nil {
				return "", nil, err
			}
			return operand, response, nil
		}
	}

	id, err := cloudAccountIDByName(ctx, s, operand)
	if err != nil {
		return "", nil, err
	}
	if id == "" {
		return "", nil, apierr.New(apierr.CodeCloudAccountNotFound, fmt.Sprintf("no cloud account is called %q", operand),
			map[string]any{"cloud_account": operand})
	}

	return id, nil, nil
}

// cloudAccountIDByName returns the unique exact match, or an empty ID
// when the name has no match or is shared.
func cloudAccountIDByName(ctx context.Context, s *session, name string) (string, error) {
	params := apiv1.ListCloudAccountsParams{}
	var id string
	for {
		response, err := s.client.ListCloudAccountsWithResponse(ctx, &params)
		if err != nil {
			return "", err
		}
		page, err := answered(response.JSON200, response.Status())
		if err != nil {
			return "", err
		}

		for _, account := range page.Items {
			if account.Name != name {
				continue
			}
			if id != "" {
				return "", nil
			}
			id = account.ID
		}
		if page.NextCursor == nil {
			return id, nil
		}
		params.Cursor = page.NextCursor
	}
}

func (a *app) newCloudAccountGroup() *cobra.Command {
	return groupCommand("cloud-account COMMAND", "Record the provider accounts that buckets belong to",
		a.newCloudAccountAdd(),
		a.newCloudAccountList(),
		a.newCloudAccountShow(),
		a.newCloudAccountEdit(),
		a.newCloudAccountRemove(),
	)
}

func (a *app) newCloudAccountAdd() *cobra.Command {
	var (
		provider    string
		slug        string
		accountID   string
		description string
		tags        []string
		profile     string
	)
	command := &cobra.Command{
		Use:   "add NAME",
		Short: "Add an AWS account, a Google Cloud project or an Azure subscription",
		Args:  operands([]string{"NAME"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	flags := command.Flags()
	stringFlag(command, &provider, "provider", "", "PROVIDER", "aws, gcp or azure")
	stringFlag(command, &slug, "slug", "", "SLUG", "The handle to give it")
	stringFlag(command, &accountID, "account-id", "", "ID", "The provider's own ID for it")
	stringFlag(command, &description, "description", "d", "TEXT", "Set the description")
	arrayFlag(command, &tags, "tag", "t", formKeyValue, "Set a tag")
	stringFlag(command, &profile, "s3-profile", "", "NAME", "The AWS profile that reads its buckets")

	command.RunE = func(command *cobra.Command, args []string) error {
		if !flags.Changed("provider") {
			return mistake(programName + " cloud-account add needs --provider")
		}

		set, err := newTags(tags)
		if err != nil {
			return err
		}

		body := apiv1.CreateCloudAccountRequest{Name: args[0], Provider: apiv1.CloudProvider(provider), Tags: set}
		if flags.Changed("slug") {
			body.Slug = &slug
		}
		if flags.Changed("account-id") {
			body.ProviderAccountID = &accountID
		}
		if flags.Changed("description") {
			body.Description = &description
		}
		if flags.Changed("s3-profile") {
			body.Aws = &apiv1.NewAWSAccount{Profile: &profile}
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			response, err := s.client.AddCloudAccountWithResponse(ctx, body)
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
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), cloudAccountColumns, result.CloudAccount)
			}

			line := "Added cloud account " + printable(result.CloudAccount.Slug)
			if !result.Created {
				line = "Cloud account " + printable(result.CloudAccount.Slug) + " is already added"
			}
			writer := command.OutOrStdout()
			if _, err := fmt.Fprintln(writer, line); err != nil {
				return err
			}

			return writeFields(writer, cloudAccountFields(result.CloudAccount))
		})
	}

	return command
}

// cloudAccountColumns are the columns of cloud-account list.
var cloudAccountColumns = []column[apiv1.CloudAccount]{
	textColumn("SLUG", "slug", everywhere,
		func(c apiv1.CloudAccount) string { return c.Slug },
		func(c apiv1.CloudAccount) any { return c.Slug }),
	textColumn("NAME", "name", everywhere,
		func(c apiv1.CloudAccount) string { return c.Name },
		func(c apiv1.CloudAccount) any { return c.Name }),
	textColumn("PROVIDER", "provider", everywhere,
		func(c apiv1.CloudAccount) string { return string(c.Provider) },
		func(c apiv1.CloudAccount) any { return string(c.Provider) }),
	textColumn("ACCOUNT-ID", "provider_account_id", everywhere,
		func(c apiv1.CloudAccount) string { return cellText(c.ProviderAccountID) },
		func(c apiv1.CloudAccount) any { return c.ProviderAccountID }),
	textColumn("BUCKETS", "bucket_count", everywhere,
		func(c apiv1.CloudAccount) string { return fmt.Sprint(c.BucketCount) },
		func(c apiv1.CloudAccount) any { return c.BucketCount }),
	textColumn("ID", "id", wideOnly,
		func(c apiv1.CloudAccount) string { return c.ID },
		func(c apiv1.CloudAccount) any { return c.ID }),
	textColumn("PROFILE", "aws.profile", wideOnly,
		func(c apiv1.CloudAccount) string { return cellText(awsProfile(c)) },
		func(c apiv1.CloudAccount) any { return awsProfile(c) }),
	textColumn("DESCRIPTION", "description", wideOnly,
		func(c apiv1.CloudAccount) string { return cellText(c.Description) },
		func(c apiv1.CloudAccount) any { return c.Description }),
	textColumn("TAGS", "tags", wideOnly,
		func(c apiv1.CloudAccount) string { return tagCell(c.Tags) },
		func(c apiv1.CloudAccount) any { return c.Tags }),
}

func awsProfile(account apiv1.CloudAccount) *string {
	if account.Aws == nil {
		return nil
	}

	return account.Aws.Profile
}

func (a *app) newCloudAccountList() *cobra.Command {
	var paging pageFlags
	command := &cobra.Command{
		Use:   "list",
		Short: "List the cloud accounts of the record",
		Args:  operands(nil, 0, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{excludes: [][2]string{{"limit", "all"}}}).check(command); err != nil {
			return err
		}
		params := apiv1.ListCloudAccountsParams{Limit: paging.limitValue()}

		return a.run(command, readRecord, pagesLimit(paging.all, thingLimit), func(ctx context.Context, s *session) error {
			stream := newRowStream(a, command, paging.all, cloudAccountColumns)
			defer stream.end()

			result, err := readEachPage[apiv1.CloudAccount](paging.all, func(cursor *string) ([]byte, error) {
				params.Cursor = cursor
				response, err := s.client.ListCloudAccountsWithResponse(ctx, &params)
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
				a.note(command, "no cloud accounts",
					step{"to add one", "varve cloud-account add NAME --provider PROVIDER"})
			}
			return nil
		})
	}

	return command
}

func (a *app) newCloudAccountShow() *cobra.Command {
	command := &cobra.Command{
		Use:   "show CLOUD_ACCOUNT",
		Short: "Show one cloud account",
		Args:  operands([]string{"CLOUD_ACCOUNT"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		name, err := cloudAccountOperand(a.host, args[0])
		if err != nil {
			return err
		}

		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			ref, response, err := resolveCloudAccount(ctx, s, name)
			if err != nil {
				return err
			}
			if response == nil {
				response, err = s.client.GetCloudAccountWithResponse(ctx, ref)
				if err != nil {
					return err
				}
			}

			account, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), cloudAccountColumns, *account)
			}
			return writeFields(command.OutOrStdout(), cloudAccountFields(*account))
		})
	}

	return command
}

// cloudAccountFields are the lines of cloud-account show.
func cloudAccountFields(account apiv1.CloudAccount) []field {
	lines := []field{
		{"Slug", printable(account.Slug)},
		{"ID", printable(account.ID)},
		{"Name", printable(account.Name)},
		{"Provider", printable(string(account.Provider))},
	}
	if account.ProviderAccountID != nil {
		lines = append(lines, field{"Account ID", printable(*account.ProviderAccountID)})
	}
	if account.Description != nil {
		lines = append(lines, field{"Description", printable(*account.Description)})
	}
	lines = append(lines, tagFields(account.Tags)...)
	if profile := awsProfile(account); profile != nil {
		lines = append(lines, field{"Profile", printable(*profile)})
	}

	return append(lines,
		field{"Buckets", FormatCount(account.BucketCount)},
		field{"Added", lineTime(account.CreatedAt)},
		field{"Updated", lineTime(account.UpdatedAt)},
	)
}

func (a *app) newCloudAccountEdit() *cobra.Command {
	var (
		slug      string
		name      string
		accountID string
		profile   string
		metadata  editFlags
	)
	command := &cobra.Command{
		Use:   "edit CLOUD_ACCOUNT",
		Short: "Change a cloud account",
		Args:  operands([]string{"CLOUD_ACCOUNT"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	flags := command.Flags()
	stringFlag(command, &slug, "slug", "", "SLUG", "A new slug")
	stringFlag(command, &name, "name", "", "NAME", "What people call the account")
	stringFlag(command, &accountID, "account-id", "", "ID", "The provider's own ID for it")
	flags.Bool("remove-account-id", false, "Forget the provider's ID")
	metadata.addDescriptionAndTags(command)
	stringFlag(command, &profile, "s3-profile", "", "NAME", "The AWS profile that reads its buckets")
	flags.Bool("remove-s3-profile", false, "Forget the AWS profile")

	command.RunE = func(command *cobra.Command, args []string) error {
		edit := rules{
			excludes: [][2]string{
				{"description", "remove-description"},
				{"account-id", "remove-account-id"},
				{"s3-profile", "remove-s3-profile"},
			},
			needsOneOf: append([]string{"slug", "name", "account-id", "remove-account-id", "s3-profile", "remove-s3-profile"}, metadataFlagNames...),
		}
		if err := edit.check(command); err != nil {
			return err
		}

		typed := typedFlags(flags)
		patch := apiv1.CloudAccountPatch{}
		var err error
		if patch.Description, patch.Tags, err = metadata.metadataPatch(command); err != nil {
			return err
		}
		account, err := cloudAccountOperand(a.host, args[0])
		if err != nil {
			return err
		}
		if typed("slug") {
			patch.Slug = wire.Of(slug)
		}
		if typed("name") {
			patch.Name = wire.Of(name)
		}
		switch {
		case typed("account-id"):
			patch.ProviderAccountID = wire.Of(accountID)
		case typed("remove-account-id"):
			patch.ProviderAccountID = wire.Null[string]()
		}
		switch {
		case typed("s3-profile"):
			patch.Aws = wire.Of(apiv1.AWSAccountPatch{Profile: wire.Of(profile)})
		case typed("remove-s3-profile"):
			patch.Aws = wire.Of(apiv1.AWSAccountPatch{Profile: wire.Null[string]()})
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			ref, _, err := resolveCloudAccount(ctx, s, account)
			if err != nil {
				return err
			}

			response, err := s.client.UpdateCloudAccountWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, ref, patch)
			if err != nil {
				return err
			}
			updated, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), cloudAccountColumns, *updated)
			}
			return writeUpdated(command.OutOrStdout(), updated.Slug)
		})
	}

	return command
}

func (a *app) newCloudAccountRemove() *cobra.Command {
	command := &cobra.Command{
		Use:   "remove CLOUD_ACCOUNT",
		Short: "Remove a cloud account that no bucket belongs to",
		Args:  operands([]string{"CLOUD_ACCOUNT"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		account, err := cloudAccountOperand(a.host, args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			ref, _, err := resolveCloudAccount(ctx, s, account)
			if err != nil {
				return err
			}

			response, err := s.client.RemoveCloudAccountWithResponse(ctx, ref)
			if err != nil {
				return err
			}
			removed, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), cloudAccountColumns, *removed)
			}
			writer := command.OutOrStdout()
			if _, err := fmt.Fprintf(writer, "Removed cloud account %s\n", printable(removed.Slug)); err != nil {
				return err
			}

			return writeFields(writer, cloudAccountFields(*removed))
		})
	}

	return command
}
