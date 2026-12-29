// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/report"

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
			return nil, mistakef("--option needs KEY=VALUE, got %q", displayWord(entry))
		}
		if key == "" {
			return nil, mistake("--option key cannot be empty")
		}
		if _, dup := parsed[key]; dup {
			return nil, mistakef("--option %s was given more than once", key)
		}
		if _, known := format.Option(key); !known {
			return nil, mistakef("unknown option %q for report format %s", key, format.Name)
		}
		parsed[key] = value
	}
	return parsed, nil
}

// reportImportLocation parses LOCATION for `inventory import --format`: any
// scheme:// address stays remote as typed; any other word is resolved as a
// local path on this machine.
func reportImportLocation(h host, word string) (location string, remote bool, err error) {
	if err := h.grammar().refuseSignature(word); err != nil {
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
		return s.importReportOnServer(ctx, command, name, args, effectiveOptions)
	}
	return s.importReportOnClient(ctx, command, *named, args, effectiveOptions)
}

func canConvertOnServer(endpoint string, st apiv1.Storage, format storage.ReportFormat, remote bool, options map[string]string) bool {
	if endpoint == "" || !remote || !format.ServerSupported {
		return false
	}
	if st.Reader != nil && *st.Reader != apiv1.BucketReaderServer {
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

func storageTargetInfo(st apiv1.Storage) storage.ReportTargetInfo {
	if st.Kind == apiv1.StorageKindBucket {
		info := storage.ReportTargetInfo{Kind: extid.Bucket}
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
	info := storage.ReportTargetInfo{Kind: extid.Filesystem}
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
		return s.addressRefused(ctx, err, listingImport{typed: args.typed, location: args.loc})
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
		return s.writeListingReceipt(writer, response.Body, started.Inventory)
	}
	if err := s.waitListingReceipt(ctx, writer, response.Body, started.Inventory, ""); err != nil {
		return err
	}
	s.noteInventoryRetention(ctx, started.Inventory)
	return nil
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
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return fmt.Errorf("secure temporary conversion folder: %w", err)
	}

	outDir := filepath.Join(tmpDir, "dataset")
	importFn := s.app.importReport
	if importFn == nil {
		importFn = swath.Import
	}
	var logOut io.Writer = io.Discard
	if s.app.flags.verbose {
		logOut = command.ErrOrStderr()
	}
	_, err = importFn(ctx, swath.ImportOptions{
		Format:  args.format.Name,
		Source:  validated.Source,
		Output:  outDir,
		Options: validated.Options,
		Policy:  clientReportPolicy,
		Stderr:  logOut,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return ctx.Err()
		}
		return newFailure(apierr.CodeInvalidInventory, map[string]any{
			"storage_id": string(named.ID),
			"location":   nil,
			"reason":     string(storage.InventoryNotAListing),
		}, printable("failed to convert "+args.format.Name+" report: "+err.Error()))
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
