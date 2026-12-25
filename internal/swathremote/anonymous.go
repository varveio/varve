// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathremote

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	azsdk "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/objfile/azblob"
	"github.com/varveio/swath/objfile/gcs"
	"github.com/varveio/swath/objfile/remote"
	"github.com/varveio/swath/objfile/s3"
)

// OpenAnonymousObjects restores the same pinned dataset as OpenObjects using
// a client that sends no credentials, including on range reads and retries.
func OpenAnonymousObjects(ctx context.Context, location string, recorded []byte, cache *objfile.ByteCache) (*ObjectSource, error) {
	loc, err := objfile.ParseLocation(location)
	if err != nil {
		return nil, err
	}
	scope := loc.String()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var store objfile.Opener
	closeStore := func() error { return nil }
	switch loc.Scheme {
	case "s3":
		cfg, err := config.LoadDefaultConfig(ctx, config.WithHTTPClient(client), config.WithCredentialsProvider(aws.AnonymousCredentials{}))
		if err != nil {
			return nil, err
		}
		sdk := awss3.NewFromConfig(cfg)
		if endpoint := aws.ToString(sdk.Options().BaseEndpoint); endpoint != "" {
			// A recorded custom endpoint is part of the snapshot identity.
			// Refuse endpoint settings that might themselves carry credentials.
			u, err := url.Parse(endpoint)
			if err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(endpoint, "?#") || strings.ContainsAny(u.Path, "?#%") {
				return nil, errors.New("invalid endpoint for an unsigned inventory read")
			}
			scope += " at " + endpoint
		}
		store = s3.New(sdk, loc.Container)
	case "gs":
		if endpoint, emulator := remote.ResolveEndpoint(""); emulator {
			sdk, err := remote.OpenWith(ctx, location, remote.Options{Endpoint: endpoint, Emulator: true})
			if err != nil {
				return nil, err
			}
			return openPinned(sdk, sdk.Scope(), sdk.Close, recorded, cache)
		}
		sdk, err := gcs.NewClient(gcs.ClientOptions{HTTPClient: client})
		if err != nil {
			return nil, err
		}
		store, closeStore = gcs.New(sdk, loc.Container), sdk.Close
	case "az":
		options := &azsdk.ClientOptions{}
		options.Transport = client
		sdk, err := azsdk.NewClientWithNoCredential("https://"+loc.Account+".blob.core.windows.net", options)
		if err != nil {
			return nil, err
		}
		store = azblob.New(sdk, loc.Container)
	default:
		return nil, errors.New("unsupported remote inventory location")
	}
	return openPinned(objfile.Root(store, loc.Prefix), scope, closeStore, recorded, cache)
}
