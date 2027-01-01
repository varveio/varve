// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/report"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// clientReportPolicy permits local paths, endpoint overrides, credential
// references, and staging writes when converting a report on the client while
// still refusing versioned outputs (all_versions).
var clientReportPolicy = report.ValidationPolicy{
	AllowLocal:            true,
	AllowEndpointOverride: true,
	AllowCredentialRef:    true,
	AllowStaging:          true,
	AllowAllVersions:      false,
}

type reportImportArgs struct {
	format  storage.ReportFormat
	typed   string
	loc     string
	remote  bool
	options map[string]string
	noUse   bool
	noWait  bool
}

// parseReportOptions parses repeatable KEY=VALUE --option flags and checks
// that each key is unique and exposed by format.
func parseReportOptions(format storage.ReportFormat, raw []string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	parsed := make(map[string]string, len(raw))
	for _, entry := range raw {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			return nil, mistakef("--option needs KEY=VALUE, got %q", displayOperand(entry))
		}
		if key == "" {
			return nil, mistake("--option key cannot be empty")
		}
		if _, dup := parsed[key]; dup {
			return nil, mistakef("--option %s was given more than once", key)
		}
		if _, known := format.Option(key); !known {
			var takes []string
			for _, option := range format.Options {
				takes = append(takes, option.Name)
			}
			return nil, mistakef("unknown option %q for report format %s, which takes %s", displayPart(entry, key), format.Name, joinOr(takes))
		}
		parsed[key] = value
	}
	return parsed, nil
}

// reportFormatNames are the report formats varve converts, in the catalog's order.
func reportFormatNames() []string {
	formats := storage.ReportFormats()
	names := make([]string, len(formats))
	for i, format := range formats {
		names[i] = format.Name
	}
	return names
}

// reportImportLocation parses LOCATION for `inventory import --format`: any
// scheme:// address stays remote as typed; any other word is resolved as a
// local path on this machine.
func reportImportLocation(h host, word string) (location string, remote bool, err error) {
	if err := h.grammar().refuseAddress(word, true); err != nil {
		return "", false, err
	}
	if strings.Contains(word, "://") {
		return word, true, nil
	}
	location, err = serverPath(h, "LOCATION", word)
	return location, false, err
}

// importReport executes `varve inventory import STORAGE LOCATION --format ...`,
// routing to server-side conversion via createInventory when eligible, or
// converting on the client into a temporary folder and committing via drop-off.
func (s *session) importReport(ctx context.Context, command *cobra.Command, name string, args reportImportArgs) error {
	named, err := s.getStorage(ctx, name)
	if err != nil {
		return err
	}
	targetInfo := storageTargetInfo(*named)
	if err := storage.CheckReportTarget(args.format, targetInfo, "format"); err != nil {
		return err
	}
	effectiveOptions, err := storage.ResolveImpliedReportOptions(args.format, targetInfo, args.options, func(key string) string {
		return "option." + key
	})
	if err != nil {
		return err
	}

	endpoint := s.app.endpointValue(command)
	if canConvertOnServer(endpoint, *named, args.format, args.remote, effectiveOptions) {
		available, err := s.serverReportFormatAvailable(ctx, args.format.Name)
		if err != nil {
			return err
		}
		if available {
			return s.importReportOnServer(ctx, command, name, args, effectiveOptions)
		}
	}
	return s.importReportOnClient(ctx, command, *named, args, effectiveOptions)
}

// serverReportFormatAvailable queries GET /api/v1/report-formats on the remote
// server to verify formatName is currently server_available (for example,
// required external tools like duckdb are installed). When the server reports
// server_available=false (or does not expose the format), the caller falls back
// to client-side conversion.
func (s *session) serverReportFormatAvailable(ctx context.Context, formatName string) (bool, error) {
	response, err := s.client.ListReportFormatsWithResponse(ctx)
	if err != nil {
		if failure, ok := errors.AsType[*apierr.Error](err); ok && failure.Code() == apierr.CodeNotFound {
			return false, nil
		}
		return false, err
	}
	page, err := answered(response.JSON200, response.Status())
	if err != nil {
		return false, err
	}
	for _, item := range page.Items {
		if item.Name == formatName {
			return item.ServerAvailable, nil
		}
	}
	return false, nil
}

func canConvertOnServer(endpoint string, st apiv1.Storage, format storage.ReportFormat, remote bool, options map[string]string) bool {
	if endpoint == "" || !remote || !format.ServerSupported {
		return false
	}
	if st.Reader != nil && *st.Reader != apiv1.StorageReaderServer {
		return false
	}
	for key := range options {
		opt, ok := format.Option(key)
		if !ok || !opt.ServerSettable {
			return false
		}
	}
	return true
}

func storageTargetInfo(st apiv1.Storage) storage.ReportTarget {
	if st.Kind == apiv1.StorageKindBucket {
		info := storage.ReportTarget{Kind: extid.Bucket}
		if st.Protocol != nil {
			if protocol, ok := storage.ProtocolNamed(*st.Protocol); ok {
				info.BucketProvider = protocol.Provider
				if rest, found := strings.CutPrefix(st.URI, protocol.Scheme+"://"); found {
					info.BucketName = strings.TrimSuffix(rest, "/")
				}
			}
		}
		return info
	}
	info := storage.ReportTarget{Kind: extid.Filesystem}
	if st.Protocol != nil {
		info.RemoteProtocol = *st.Protocol
		info.RemoteURI = st.URI
	}
	return info
}

func (s *session) importReportOnServer(ctx context.Context, command *cobra.Command, name string, args reportImportArgs, effectiveOptions map[string]string) error {
	if args.noUse {
		return mistake("--no-use cannot be used with server-side report conversion")
	}
	validated, err := storage.ValidateReportRequest(args.format.Name, args.loc, effectiveOptions, report.ValidationPolicy{}, "report.")
	if err != nil {
		return err
	}
	request := apiv1.CreateInventoryRequest{
		Report: &apiv1.CreateInventoryReportRequest{
			Format:   args.format.Name,
			Location: validated.Source,
		},
	}
	if wireOpts := storage.ReportOptionValuesFromText(args.format, validated.Options); len(wireOpts) > 0 {
		opts := apiv1.OptionValues(wireOpts)
		request.Report.Options = &opts
	}

	response, err := s.client.CreateInventoryWithResponse(ctx, name, request)
	if err != nil {
		return s.reportAddressRefused(ctx, err, name, args)
	}
	started := response.JSON201
	if started == nil {
		started = response.JSON200
	}
	if _, err := answered(started, response.Status()); err != nil {
		return err
	}
	s.noteListingUse(ctx, started.Inventory)

	writer := command.OutOrStdout()
	if args.noWait {
		if s.app.format == formatTSV {
			return s.writeInventoryListRow(ctx, writer, started.Inventory)
		}
		return s.writeListingReceipt(ctx, writer, response.Body, started.Inventory)
	}
	return s.waitServerReportConversion(ctx, command, response.Body, started.Inventory)
}

// waitServerReportConversion waits for a server-side report conversion to end.
// On completion it renders with writeRecordedInventory so users see import
// details and the freshness-protection note when a newer listing stays in use;
// non-completed endings keep the standard waitListingReceipt error & exit code.
func (s *session) waitServerReportConversion(ctx context.Context, command *cobra.Command, body []byte, inventory apiv1.Inventory) error {
	slug := s.storageLabel(ctx, inventory.StorageID)
	ended, endedBody, err := s.waitListing(ctx, inventory, slug)
	if err != nil {
		return err
	}

	if s.app.format == formatJSON && endedBody != nil {
		if body, err = withMembers(body, map[string]json.RawMessage{"inventory": endedBody}); err != nil {
			return err
		}
	}

	if ended.Status != apiv1.InventoryStatusCompleted {
		writer := command.OutOrStdout()
		switch s.app.format {
		case formatJSON:
			if err := writeJSON(writer, body); err != nil {
				return err
			}
			return listingEnd(ended)
		case formatTSV:
			if err := s.writeInventoryListRow(ctx, writer, ended); err != nil {
				return err
			}
			return listingEnd(ended)
		default:
			if err := s.writeListingReceipt(ctx, writer, nil, ended); err != nil {
				return err
			}
			return s.reportListingEnd(ctx, ended, slug)
		}
	}

	if err := s.writeRecordedInventory(ctx, command, body, ended, true); err != nil {
		return err
	}
	if putInUse(ended) {
		s.noteFiguresToCount(ended, slug)
		s.noteInventoryRetention(ctx, ended)
	}
	return nil
}

// reportAddressRefused tailors server-side report location refusals with
// report-appropriate guidance (whole-bucket --allow-import-from for manifest
// formats and local report conversion rather than "download the listing").
func (s *session) reportAddressRefused(ctx context.Context, err error, storageName string, args reportImportArgs) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	details := failureDetails(failure.Details())
	location := displayWord(args.typed)
	localStep := step{
		label: "to convert it on this client instead",
		text:  "run varve swath import " + args.format.Name + " " + location + " --output DIR and then " + s.app.commandLine(programName+" inventory import", storageName, "DIR"),
	}
	if args.format.Location.AcceptsLocalPath {
		localStep.text = "download the report locally and run " + s.app.commandLine(programName+" inventory import", storageName, "LOCAL_PATH", "--format", args.format.Name)
	}
	switch details.text("reason") {
	case storage.ReasonLocationNotAllowed:
		allowTarget := location
		if args.format.Name == "s3-inventory" || args.format.Name == "gcs-inventory" {
			if bucketRoot := reportBucketRoot(args.loc); bucketRoot != "" {
				allowTarget = displayWord(bucketRoot)
			}
		}
		serve := s.app.commandLine(programName+" serve", "--allow-import-from", allowTarget)
		return explained(failure, failureText{
			sentence: "this server does not read reports at " + location,
			steps:    []step{{"to let it read there", "start the server with " + serve}, localStep},
		})
	case storage.ReasonClientReader:
		return explained(failure, failureText{
			sentence: location + " is in " + s.storageLabel(ctx, details.text("storage_id")) + ", which only the client reads",
			steps:    []step{localStep},
		})
	}
	return err
}

// reportBucketRoot returns "scheme://bucket" for an s3:// or gs:// URI, or "".
func reportBucketRoot(raw string) string {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || (scheme != "s3" && scheme != "gs") {
		return ""
	}
	bucket, _, _ := strings.Cut(rest, "/")
	if bucket == "" {
		return ""
	}
	return scheme + "://" + bucket
}

func (s *session) importReportOnClient(ctx context.Context, command *cobra.Command, named apiv1.Storage, args reportImportArgs, effectiveOptions map[string]string) error {
	if args.noWait {
		return mistake("--no-wait is only supported for server-side report conversions (needs --endpoint, a server-readable storage, a remote location, a server-supported format, and no client-only options)")
	}
	validated, err := storage.ValidateReportRequest(args.format.Name, args.loc, effectiveOptions, clientReportPolicy, "")
	if err != nil {
		return err
	}
	offered, err := s.listingDropOffs(ctx, "it takes no listing")
	if err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "varve-report-import-*")
	if err != nil {
		return fmt.Errorf("create temporary conversion folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	// Resolve symlinks on the temp directory (e.g. /var -> /private/var on
	// macOS) so localfs.OpenUnlinkedFolder can open outDir without following
	// a symlink component.
	if resolved, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = resolved
	}

	outDir := filepath.Join(tmpDir, "dataset")
	importFn := s.app.importReport
	if importFn == nil {
		importFn = swath.Import
	}
	var logOut io.Writer = io.Discard
	redactor := newRedactingWriter(command.ErrOrStderr(), sensitiveReportValues(s.app.grammar(), args, validated.Options))
	if s.app.flags.verbose {
		logOut = redactor
	}
	result, err := importFn(ctx, swath.ImportOptions{
		Format:  args.format.Name,
		Source:  validated.Source,
		Output:  outDir,
		Options: validated.Options,
		Policy:  clientReportPolicy,
		Stderr:  logOut,
	})
	_ = redactor.Flush()
	// A partial conversion ends with an error too, and its listing is final. It
	// says that it is incomplete, and is recorded as such.
	partial := result.Committed && errors.Is(err, swath.ErrIncomplete)
	if err != nil && !partial {
		return classifyClientImportError(ctx, named, args.format.Name, err, redactor.scrub)
	}

	folder, err := localfs.OpenUnlinkedFolder(ctx, outDir)
	if err != nil {
		return fmt.Errorf("open converted listing folder: %w", err)
	}
	listing, err := swathlist.HoldListing(folder)
	if err != nil {
		return fmt.Errorf("read converted listing: %w", err)
	}
	defer listing.Close()

	var use *bool
	if args.noUse {
		use = new(false)
	}
	// Do not leak the temporary conversion folder path into imported_from.
	sent := sentListing{origin: apiv1.DropOffOriginImported, importedFrom: nil, use: use}
	recorded, body, err := s.sendHeld(ctx, string(named.ID), cmp.Or(slugText(named), string(named.ID)), listing, offered, sent)
	if err != nil {
		return err
	}
	return s.writeRecordedInventory(ctx, command, body, recorded.Inventory, !args.noUse)
}

// classifyClientImportError translates swath.Import failures into diagnostics.
// One that Varve has no words of its own for gives swath's, through scrub, as
// the verbose log does: a raw error can hold a credential-file path or a signed
// URI.
func classifyClientImportError(ctx context.Context, named apiv1.Storage, formatName string, err error, scrub func(string) string) error {
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return cmp.Or(ctx.Err(), err)
	}
	if optErr, ok := errors.AsType[*report.OptionError](err); ok {
		return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "option"}, printable("invalid "+formatName+" option: "+optErr.Error()))
	}
	details := map[string]any{
		"storage_id": string(named.ID),
		"location":   nil,
		"reason":     string(storage.InventoryNotAListing),
	}
	switch {
	case errors.Is(err, swath.ErrSourceNotFound):
		details["reason"] = string(storage.InventoryLocationUnreadable)
		return newFailure(apierr.CodeInvalidInventory, details, printable("failed to convert "+formatName+" report: report source could not be found"))
	case errors.Is(err, swath.ErrSourceDenied):
		details["reason"] = string(storage.InventoryLocationUnreadable)
		return newFailure(apierr.CodeInvalidInventory, details, printable("failed to convert "+formatName+" report: access to the report source was denied or credentials were unavailable"))
	case errors.Is(err, swath.ErrUsage):
		return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "format"}, printable("failed to convert "+formatName+" report: "+optionWords(formatName, scrub(err.Error()))))
	case errors.Is(err, swath.ErrOutputInUse):
		return newFailure(apierr.CodeUnavailable, nil, printable("failed to convert "+formatName+" report: conversion output folder is in use"))
	default:
		return newFailure(apierr.CodeInvalidInventory, details, printable("failed to convert "+formatName+" report: "+scrub(err.Error())))
	}
}

// optionWords is a refusal of Swath's with each flag of its command named as the
// format's option that Varve takes: --seed-from is option seed_from.
func optionWords(formatName, text string) string {
	format, _ := storage.LookupReportFormat(formatName)
	return swathFlag.ReplaceAllStringFunc(text, func(flag string) string {
		name := strings.ReplaceAll(strings.TrimPrefix(flag, "--"), "-", "_")
		if _, taken := format.Option(name); taken {
			return "option " + name
		}
		return flag
	})
}

var swathFlag = regexp.MustCompile(`--[a-z][a-z0-9-]*`)

// sensitiveReportValues collects local-path, credential-reference, and
// environment credential-file paths so verbose conversion logs never disclose
// credential-file paths. Of the LOCATION it collects what displayOperand hides, as
// typed and in the path it was read as. The converter also looks beside that path
// and in the folder above, which a secret with a / splits.
func sensitiveReportValues(g grammar, args reportImportArgs, options map[string]string) []string {
	var secrets []string
	addSecret := func(val string) {
		if val == "" {
			return
		}
		secrets = append(secrets, val)
		if cleaned := filepath.Clean(val); cleaned != val && cleaned != "" {
			secrets = append(secrets, cleaned)
		}
	}
	// A part of separators alone is in any text. One that .. folds into another
	// folder no longer names what is hidden, but text the converter needs.
	for hidden := hiddenPart(args.typed); strings.Trim(hidden, ":/") != ""; hidden = hidden[:max(0, strings.LastIndexByte(hidden, '/'))] {
		secrets = append(secrets, hidden)
		name, _, _ := strings.Cut(hidden, "/")
		if absolute, err := g.absolute(hidden); err == nil && strings.HasPrefix(path.Clean(hidden), name) {
			secrets = append(secrets, absolute)
		}
	}
	for key, val := range options {
		opt, ok := args.format.Option(key)
		if !ok {
			continue
		}
		if opt.Class == source.ClassLocal || opt.Class == source.ClassCredentialRef || opt.Class == source.ClassEndpoint {
			addSecret(val)
		}
	}
	for _, envName := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE"} {
		addSecret(os.Getenv(envName))
	}
	// Replace longer strings first so a substring never partially masks a full path.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	return slices.Compact(secrets)
}

type redactingWriter struct {
	dst     io.Writer
	secrets []string
	buf     bytes.Buffer
}

func newRedactingWriter(dst io.Writer, secrets []string) *redactingWriter {
	return &redactingWriter{dst: dst, secrets: secrets}
}

func (w *redactingWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		nl := bytes.IndexByte(data, '\n')
		if nl < 0 {
			break
		}
		line := string(data[:nl+1])
		w.buf.Next(nl + 1)
		if _, err := io.WriteString(w.dst, w.scrub(line)); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (w *redactingWriter) Flush() error {
	if w.buf.Len() == 0 {
		return nil
	}
	line := w.buf.String()
	w.buf.Reset()
	_, err := io.WriteString(w.dst, w.scrub(line))
	return err
}

func (w *redactingWriter) scrub(text string) string {
	for _, secret := range w.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	text = uriQuery.ReplaceAllStringFunc(text, func(uri string) string {
		address, query, _ := strings.Cut(uri, "?")
		if strings.HasPrefix(query, "[redacted]") {
			return uri
		}
		after := query[len(strings.TrimRight(query, `"'()[]{},;:.`)):]
		return address + "?[redacted]" + after
	})
	return uriUserinfo.ReplaceAllString(text, "://[redacted]@")
}

// uriQuery is a URI in a text with its query, which can hold a signature. The
// query runs to the next space: another URI or a quote inside it ends nothing.
var uriQuery = regexp.MustCompile(`://[^\s?]*\?\S*`)

// uriUserinfo is the user information of a URI, wherever in a word it begins.
var uriUserinfo = regexp.MustCompile(`://[^\s/?#]*@`)
