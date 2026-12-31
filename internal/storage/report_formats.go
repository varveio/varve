// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/report"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/quantity"
)

// ReportFormat describes one native provider report format that Varve can
// convert into a Swath dataset, filtered to exclude versioned-output options.
type ReportFormat struct {
	Name            string
	Label           string
	Summary         string
	TargetProtocol  string
	Schema          string
	Location        ReportFormatLocation
	Options         []ReportFormatOption
	Tool            ReportFormatTool
	ServerSupported bool
}

// ReportFormatLocation describes the source location forms accepted by a format.
type ReportFormatLocation struct {
	Schemes          []string
	AcceptsLocalPath bool
	LocalOnly        bool
	Label            string
	Placeholder      string
	Help             string
}

// ReportFormatOption describes one format-specific option exposed by Varve.
type ReportFormatOption struct {
	Name               string
	Type               source.OptionType
	Values             []string
	Default            string
	Label              string
	Help               string
	Class              source.OptionClass
	Required           bool
	Destination        bool
	Costs              bool
	WritesStaging      bool
	ServerSettable     bool
	DerivedFromStorage bool
}

// ReportFormatTool describes an external command-line tool a format may need.
type ReportFormatTool struct {
	Name        string
	Requirement report.ToolRequirement
	Note        string
}

// ReportCreateRequest is the report conversion request carried by
// createInventory.
type ReportCreateRequest struct {
	Format   string
	Location string
	Options  map[string]string
}

// ReportTarget describes the target storage a report conversion imports into.
type ReportTarget struct {
	Kind           extid.Type
	BucketProvider BucketProvider
	BucketName     string
	RemoteProtocol string
	RemoteURI      string
}

// ReportTargetForBucket returns the report compatibility metadata for bucket.
func ReportTargetForBucket(bucket BucketRecord) ReportTarget {
	return ReportTarget{
		Kind:           extid.Bucket,
		BucketProvider: bucket.Provider,
		BucketName:     bucket.Name,
	}
}

// ReportTargetForFilesystem returns the report compatibility metadata for fs.
func ReportTargetForFilesystem(fs FilesystemRecord) ReportTarget {
	info := ReportTarget{Kind: extid.Filesystem}
	if fs.Remote != nil {
		info.RemoteProtocol = fs.Remote.Protocol
		info.RemoteURI = fs.Remote.URI
	}
	return info
}

// ReportFormats returns all native report formats supported by Varve in
// deterministic order, excluding versioned-output options.
func ReportFormats() []ReportFormat {
	raw := report.Formats()
	out := make([]ReportFormat, 0, len(raw))
	for _, f := range raw {
		out = append(out, convertReportFormat(f))
	}
	return out
}

// LookupReportFormat returns the report format named name, or false when unknown.
func LookupReportFormat(name string) (ReportFormat, bool) {
	f, ok := report.Lookup(name)
	if !ok {
		return ReportFormat{}, false
	}
	return convertReportFormat(f), true
}

// withheldReportOptions are the options of how a report's store is reached that
// Varve has not for a Bucket either (Protocols): a certificate bundle, a
// connection without verification, and a file of AWS credentials beside the
// profile. The environment gives them where the conversion runs. The endpoint of
// gcs-inventory is another, for a GCS Bucket has none.
var withheldReportOptions = map[string]bool{
	"ca_bundle":           true,
	"no_verify_ssl":       true,
	"s3_credentials_file": true,
}

func convertReportFormat(f report.Format) ReportFormat {
	localOnly := f.Location.LocalOnly()
	serverSupported := !localOnly && f.TargetProtocol != ""
	options := make([]ReportFormatOption, 0, len(f.Options))
	for _, opt := range f.Options {
		if opt.EnablesVersions || withheldReportOptions[opt.Name] || f.Name == "gcs-inventory" && opt.Name == OptionEndpointURL {
			continue
		}
		options = append(options, ReportFormatOption{
			Name:               opt.Name,
			Type:               opt.Type,
			Values:             slices.Clone(opt.Values),
			Default:            opt.Default,
			Label:              opt.Label,
			Help:               opt.Help,
			Class:              opt.Class,
			Required:           opt.Required,
			Destination:        opt.Destination,
			Costs:              opt.Costs,
			WritesStaging:      opt.WritesStaging,
			ServerSettable:     serverSupported && opt.Class == source.ClassPlain && !opt.WritesStaging,
			DerivedFromStorage: isDerivedFromStorageOption(f.Name, opt.Name),
		})
	}
	schemes := slices.Clone(f.Location.Schemes)
	if schemes == nil {
		schemes = []string{}
	}
	return ReportFormat{
		Name:           f.Name,
		Label:          f.Label,
		Summary:        f.Summary,
		TargetProtocol: f.TargetProtocol,
		Schema:         string(f.Schema),
		Location: ReportFormatLocation{
			Schemes:          schemes,
			AcceptsLocalPath: f.Location.AcceptsLocalPath,
			LocalOnly:        localOnly,
			Label:            f.Location.Label,
			Placeholder:      f.Location.Placeholder,
			Help:             f.Location.Help,
		},
		Options: options,
		Tool: ReportFormatTool{
			Name:        f.Tool.Name,
			Requirement: f.Tool.Requirement,
			Note:        f.Tool.Note,
		},
		ServerSupported: serverSupported,
	}
}

// Option returns the option named name, or false when f does not expose one.
func (f ReportFormat) Option(name string) (ReportFormatOption, bool) {
	index := slices.IndexFunc(f.Options, func(opt ReportFormatOption) bool { return opt.Name == name })
	if index < 0 {
		return ReportFormatOption{}, false
	}
	opt := f.Options[index]
	opt.Values = slices.Clone(opt.Values)
	return opt, true
}

// ServerAvailable reports whether a server with toolAvailable can run
// conversions of f.
func (f ReportFormat) ServerAvailable(toolAvailable func(string) bool) bool {
	if !f.ServerSupported {
		return false
	}
	if f.Tool.Requirement == report.ToolRequired {
		return toolAvailable != nil && f.Tool.Name != "" && toolAvailable(f.Tool.Name)
	}
	return true
}

// CheckReportTarget verifies that target storage is compatible with format.
// field names the error field reported in INVALID_REQUEST details.
func CheckReportTarget(format ReportFormat, target ReportTarget, field string) error {
	switch format.TargetProtocol {
	case "s3":
		if target.Kind == extid.Bucket && target.BucketProvider == BucketProviderS3 {
			return nil
		}
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s can only be imported into an S3 Bucket", format.Name), map[string]any{"field": field})
	case "gcs":
		if target.Kind == extid.Bucket && target.BucketProvider == BucketProviderGCS {
			return nil
		}
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s can only be imported into a GCS Bucket", format.Name), map[string]any{"field": field})
	case "hdfs":
		if target.Kind == extid.Filesystem && target.RemoteProtocol == "hdfs" {
			return nil
		}
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s can only be imported into an HDFS Filesystem", format.Name), map[string]any{"field": field})
	case "":
		if target.Kind == extid.Filesystem && target.RemoteProtocol == ExternalFilesystemProtocolName {
			return nil
		}
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s can only be imported into an external Filesystem", format.Name), map[string]any{"field": field})
	default:
		return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("report format %s is not compatible with this storage", format.Name), map[string]any{"field": field})
	}
}

// isDerivedFromStorageOption reports whether Varve automatically derives the
// named option of formatName from the target storage.
func isDerivedFromStorageOption(formatName, optionName string) bool {
	switch formatName {
	case "gcs-insights":
		return optionName == "bucket"
	case "hdfs-fsimage":
		return optionName == "hdfs_nameservice"
	case "listing":
		return optionName == "source_uri"
	default:
		return false
	}
}

// ResolveImpliedReportOptions returns a copy of options populated with any
// storage-implied option for format, rejecting conflicting caller values with
// INVALID_REQUEST.
func ResolveImpliedReportOptions(format ReportFormat, target ReportTarget, options map[string]string, optionField func(name string) string) (map[string]string, error) {
	effective := make(map[string]string, len(options)+1)
	maps.Copy(effective, options)

	var impliedKey, impliedVal string
	switch format.Name {
	case "gcs-insights":
		if target.Kind == extid.Bucket && target.BucketProvider == BucketProviderGCS && target.BucketName != "" {
			impliedKey, impliedVal = "bucket", target.BucketName
		}
	case "hdfs-fsimage":
		if target.Kind == extid.Filesystem && target.RemoteProtocol == "hdfs" {
			impliedKey, impliedVal = "hdfs_nameservice", strings.TrimPrefix(target.RemoteURI, "hdfs://")
		}
	case "listing":
		if target.Kind == extid.Filesystem && target.RemoteProtocol == ExternalFilesystemProtocolName && target.RemoteURI != "" {
			impliedKey, impliedVal = "source_uri", target.RemoteURI
		}
	}
	if impliedKey == "" {
		return effective, nil
	}
	if given, ok := effective[impliedKey]; ok && given != impliedVal && !sameImpliedAddress(impliedKey, given, impliedVal) {
		return nil, apierr.New(
			apierr.CodeInvalidRequest,
			fmt.Sprintf("option %s conflicts with the target storage (%s)", impliedKey, impliedVal),
			map[string]any{"field": optionField(impliedKey)},
		)
	}
	effective[impliedKey] = impliedVal
	return effective, nil
}

// sameImpliedAddress reports whether given, a caller's value of the option
// key, spells the address of the remote Filesystem that implies it.
func sameImpliedAddress(key, given, implied string) bool {
	switch key {
	case "hdfs_nameservice":
		return CanonicalRemoteURI("hdfs://"+given) == "hdfs://"+implied
	case "source_uri":
		return CanonicalRemoteURI(given) == implied
	default:
		return false
	}
}

// quantityOptions are the options that are a size or a time. Swath reads them in
// Varve's grammar (api/v1/spec/quantities.md), so they are passed on as typed;
// Varve checks them first for its own words of a refusal.
var quantityOptions = map[string]struct {
	takes string
	check func(text string) error
}{
	"max_bytes_billed": {quantity.SizeTakes, func(text string) error {
		_, _, err := quantity.ParseSize(text)
		return err
	}},
	"listed_at": {quantity.TimeTakes, func(text string) error {
		_, err := quantity.ParseTime(time.Now(), text)
		return err
	}},
}

// checkQuantityOptions refuses a quantityOptions value that is not in the
// grammar. A refusal never quotes the value, as Swath's do not. An empty value
// is left for Swath to refuse.
func checkQuantityOptions(options map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(options)) {
		option, known := quantityOptions[name]
		if !known || options[name] == "" {
			continue
		}
		err := option.check(options[name])
		if reason, ok := errors.AsType[quantity.RangeError](err); ok {
			return &report.OptionError{Option: name, Err: reason}
		}
		if err != nil {
			return &report.OptionError{Option: name, Err: errors.New("want " + option.takes)}
		}
	}

	return nil
}

// ValidateReportRequest validates formatName, location, and options via
// swath/report.Validate under policy, returning INVALID_REQUEST on refusal.
func ValidateReportRequest(formatName, location string, options map[string]string, policy report.ValidationPolicy, fieldPrefix string) (report.Validated, error) {
	err := checkQuantityOptions(options)
	var validated report.Validated
	if err == nil {
		validated, err = report.Validate(formatName, location, options, policy)
	}
	if err == nil {
		scheme, rest, _ := strings.Cut(validated.Source, "://")
		if bucket, _, _ := strings.Cut(rest, "/"); strings.EqualFold(scheme, "s3") && tenantName(bucket) && withoutTenants(options[OptionEndpointURL]) {
			field := fieldPrefix + "location"
			return report.Validated{}, invalidStorageMember(field, tenantNeedsEndpoint)
		}
		return validated, nil
	}
	if optErr, ok := errors.AsType[*report.OptionError](err); ok {
		field := fieldPrefix + "options"
		if optErr.Option != "" {
			field = field + "." + optErr.Option
		}
		return report.Validated{}, apierr.New(apierr.CodeInvalidRequest, optErr.Error(), map[string]any{"field": field})
	}
	field := fieldPrefix + "location"
	if _, ok := report.Lookup(formatName); !ok {
		field = fieldPrefix + "format"
	}
	return report.Validated{}, apierr.New(apierr.CodeInvalidRequest, reportRefusal(field, location, err), map[string]any{"field": field})
}

// reportRefusal is the message of err, Swath's refusal of field, a report's
// format or its location. An address that may hold a credential is refused as a
// listing's is (ListingLocation).
func reportRefusal(field, location string, err error) string {
	problem := strings.TrimPrefix(err.Error(), listing.ErrInvalidRequest.Error()+": ")
	if scheme, rest, remote := strings.Cut(location, "://"); remote {
		authority, _, _ := strings.Cut(rest, "/")
		if SignedAddress(location) || strings.ContainsAny(rest, "?#") || strings.Contains(authority, "@") || HidesCredential(scheme, authority) {
			problem = "has a query, a fragment, a port or a credential"
		}
	}
	if !strings.HasPrefix(problem, "has ") {
		problem = "is refused: " + problem
	}
	return fmt.Sprintf(`"%s" %s`, field, problem)
}

// ReportOptionValuesToText validates wire option values against format's
// exposed options and converts them to string values for report.Validate.
func ReportOptionValuesToText(format ReportFormat, values map[string]any, fieldPrefix string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	text := make(map[string]string, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		field := fieldPrefix + "options." + name
		opt, ok := format.Option(name)
		if !ok {
			return nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("unknown option %q for format %s", name, format.Name), map[string]any{"field": field})
		}
		raw := values[name]
		switch opt.Type {
		case source.OptionBool:
			b, ok := raw.(bool)
			if !ok {
				return nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("option %s must be a boolean", name), map[string]any{"field": field})
			}
			if b {
				text[name] = "true"
			} else {
				text[name] = "false"
			}
		default:
			s, ok := raw.(string)
			if !ok {
				return nil, apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("option %s must be a string", name), map[string]any{"field": field})
			}
			text[name] = s
		}
	}
	return text, nil
}

// ReportOptionValuesFromText converts validated string options into typed wire
// values (booleans for bool options, strings for others).
func ReportOptionValuesFromText(format ReportFormat, values map[string]string) map[string]any {
	if len(values) == 0 {
		return nil
	}
	wire := make(map[string]any, len(values))
	for name, val := range values {
		if opt, ok := format.Option(name); ok && opt.Type == source.OptionBool {
			wire[name] = val == "true"
			continue
		}
		wire[name] = val
	}
	return wire
}

// ReportRequestKey returns the canonical 64-hex-character SHA-256 key for a
// pinned managed report conversion request.
func ReportRequestKey(format, location string, options map[string]string) string {
	type kv struct {
		K string `json:"k"`
		V string `json:"v"`
	}
	sorted := make([]kv, 0, len(options))
	for _, k := range slices.Sorted(maps.Keys(options)) {
		sorted = append(sorted, kv{K: k, V: options[k]})
	}
	payload, _ := json.Marshal(struct {
		Format   string `json:"format"`
		Location string `json:"location"`
		Options  []kv   `json:"options"`
	}{
		Format:   format,
		Location: location,
		Options:  sorted,
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
