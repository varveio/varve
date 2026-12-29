// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

//go:generate go run ./protocolgen -report-formats ../../api/v1/report-formats.json

// ListReportFormats answers the native provider report formats this binary
// supports and whether this server can run conversions of each format.
func (ops *operations) ListReportFormats(context.Context, apiv1.ListReportFormatsRequestObject) (apiv1.ListReportFormatsResponseObject, error) {
	return apiv1.ListReportFormats200JSONResponse(ReportFormatPage(ops.backend.ToolAvailable)), nil
}

// StaticReportFormatPage is the deterministic static catalog of report formats
// committed as api/v1/report-formats.json: formats requiring an external tool
// report server_available as false until a running server probes its PATH.
func StaticReportFormatPage() apiv1.ReportFormatPage {
	return ReportFormatPage(nil)
}

// ReportFormatPage builds the answer of listReportFormats, evaluating
// server_available for required external tools via toolAvailable.
func ReportFormatPage(toolAvailable func(string) bool) apiv1.ReportFormatPage {
	page := apiv1.ReportFormatPage{Items: []apiv1.ReportFormat{}}
	for _, format := range storage.ReportFormats() {
		schemes := append([]string{}, format.Location.Schemes...)
		options := make([]apiv1.ReportFormatOption, 0, len(format.Options))
		for _, opt := range format.Options {
			item := apiv1.ReportFormatOption{
				Name:               opt.Name,
				Flag:               opt.Flag,
				Type:               apiv1.ReportFormatOptionType(opt.Type),
				Default:            stated(opt.Default),
				Label:              opt.Label,
				Help:               opt.Help,
				Class:              string(opt.Class),
				Required:           opt.Required,
				Destination:        opt.Destination,
				Costs:              opt.Costs,
				WritesStaging:      opt.WritesStaging,
				ServerSettable:     opt.ServerSettable,
				DerivedFromStorage: opt.DerivedFromStorage,
			}
			if len(opt.Values) > 0 {
				values := append([]string{}, opt.Values...)
				item.Values = &values
			}
			options = append(options, item)
		}
		page.Items = append(page.Items, apiv1.ReportFormat{
			Name:           format.Name,
			Label:          format.Label,
			Summary:        format.Summary,
			TargetProtocol: stated(format.TargetProtocol),
			Schema:         format.Schema,
			Location: apiv1.ReportFormatLocation{
				Schemes:          schemes,
				AcceptsLocalPath: format.Location.AcceptsLocalPath,
				LocalOnly:        format.Location.LocalOnly,
				Label:            format.Location.Label,
				Placeholder:      format.Location.Placeholder,
				Help:             format.Location.Help,
			},
			Options: options,
			Tool: apiv1.ReportFormatTool{
				Name:        stated(format.Tool.Name),
				Requirement: apiv1.ReportFormatToolRequirement(format.Tool.Requirement),
				Note:        stated(format.Tool.Note),
			},
			ServerSupported: format.ServerSupported,
			ServerAvailable: format.ServerAvailable(toolAvailable),
		})
	}
	return page
}
