// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

//go:generate go run ./protocolgen ../../api/v1/protocols.json

// ListProtocols answers what this binary can read Buckets by.
func (ops *operations) ListProtocols(context.Context, apiv1.ListProtocolsRequestObject) (apiv1.ListProtocolsResponseObject, error) {
	return apiv1.ListProtocols200JSONResponse(ProtocolList()), nil
}

// ProtocolList is the answer of listProtocols, which is the same for every
// server of this version.
func ProtocolList() apiv1.ProtocolList {
	list := apiv1.ProtocolList{Items: []apiv1.Protocol{}}
	for _, protocol := range storage.Protocols() {
		item := apiv1.Protocol{
			Name: protocol.Name, Label: protocol.Label, Scheme: protocol.Scheme,
			Aliases: []apiv1.ProtocolAlias{}, Address: []apiv1.ProtocolAddressPart{}, Options: []apiv1.ProtocolOption{}, Presets: []apiv1.ProtocolPreset{},
			Anonymous: protocol.Anonymous, Credentials: protocol.Credentials,
			PricingSettings: append([]string{}, protocol.Pricing...),
		}
		if protocol.Account != "" {
			item.CloudAccountProvider = new(string(protocol.Account))
		}
		for _, alias := range protocol.Aliases {
			item.Aliases = append(item.Aliases, apiv1.ProtocolAlias{
				Scheme:            alias.Scheme,
				Label:             alias.Label,
				Defaults:          optionsToWire(protocol, alias.Defaults),
				Resolution:        apiv1.ProtocolAliasResolution(alias.Resolution),
				SupportsAnonymous: alias.SupportsAnonymous,
				Help:              alias.Help,
			})
		}
		for _, part := range protocol.Address {
			item.Address = append(item.Address, apiv1.ProtocolAddressPart{Name: part.Name, Label: part.Label, Pattern: stated(part.Pattern)})
		}
		for _, option := range protocol.Options {
			described := apiv1.ProtocolOption{
				Name: option.Name, Type: apiv1.ProtocolOptionType(option.Type), Pattern: stated(option.Pattern),
				Label: option.Label, Help: option.Help, Class: string(option.Class),
				Required: option.Required, Identity: option.Identity, Costs: option.Costs, Flag: option.Flag,
			}
			if len(option.Values) > 0 {
				described.Values = &option.Values
			}
			item.Options = append(item.Options, described)
		}
		for _, preset := range protocol.Presets {
			item.Presets = append(item.Presets, apiv1.ProtocolPreset{Label: preset.Label, Options: optionsToWire(protocol, preset.Options)})
		}
		list.Items = append(list.Items, item)
	}
	return list
}

// stated is nil for "", which an answer leaves out.
func stated(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
