// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/ui"
)

func (a *app) runRemoteUI(command *cobra.Command, options ui.Options) error {
	selected, release, err := a.connectEndpoint(command.Context(), command)
	if err != nil {
		return err
	}
	defer release()

	client, ok := selected.ClientInterface.(*apiv1.Client)
	if !ok {
		return a.reportRunnerFailure(command, errors.New("UI needs an HTTP endpoint client"))
	}
	base, ok := strings.CutSuffix(client.Server, "/api/v1/")
	if !ok {
		return a.reportRunnerFailure(command, errors.New("UI needs a v1 endpoint client"))
	}
	target, err := url.Parse(base)
	if err != nil || target.Hostname() == "" || target.User != nil || target.Opaque != "" ||
		target.RawQuery != "" || target.ForceQuery || strings.Contains(base, "#") {
		return mistake("--endpoint needs a base URL without user info, query or fragment")
	}

	proxy := remoteUI{base: strings.TrimSuffix(target.String(), "/"), doer: client.Client}
	options.ClientsRead = true
	listener, err := ui.Listen(command.Context(), command.ErrOrStderr(), options)
	if err == nil {
		err = listener.Run(command.Context(), proxy)
	}
	if err != nil {
		return a.reportRunnerFailure(command, err)
	}
	return nil
}

// remoteUI forwards only requests admitted by the browser bridge, using the
// selected endpoint client's credential, transport and redirect policy.
type remoteUI struct {
	base string
	doer apiv1.HttpRequestDoer
}

func (proxy remoteUI) ServeHTTP(w http.ResponseWriter, browser *http.Request) {
	// Keep the bridge-approved escaping and query, including literal Bucket slashes.
	request, err := http.NewRequestWithContext(browser.Context(), browser.Method, proxy.base+browser.URL.RequestURI(), browser.Body)
	if err != nil {
		writeRemoteUIError(w, err)
		return
	}
	request.ContentLength = browser.ContentLength
	for _, name := range []string{"Accept", "Content-Type"} {
		if values := browser.Header.Values(name); len(values) > 0 {
			request.Header[name] = values
		}
	}

	response, err := proxy.doer.Do(request)
	if err != nil {
		writeRemoteUIError(w, err)
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		writeRemoteUIError(w, nil)
		return
	}

	// Upstream headers must not set browser state or change the bridge's policy.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func writeRemoteUIError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	body := apiv1.ErrorBody{
		Code:    apiv1.ErrorCode(apierr.CodeUnavailable),
		Message: "the selected server did not return an API response",
		Details: map[string]any{},
	}
	// The typed endpoint client turns upstream error envelopes into Go errors.
	// Restore the wire envelope for the browser.
	var failure *apierr.Error
	if errors.As(err, &failure) && failure.HTTPStatus() >= 400 {
		status = failure.HTTPStatus()
		body.Code = apiv1.ErrorCode(failure.Code())
		body.Message = failure.Message()
		if details := failure.Details(); details != nil {
			body.Details = details
		}
		body.RequestID = failure.RequestID()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiv1.Error{Error: body})
}
