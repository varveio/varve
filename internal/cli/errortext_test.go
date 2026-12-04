// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

func TestReservedKeyRefusalText(t *testing.T) {
	failure := apierr.New(apierr.CodeInvalidKey, "reserved key", map[string]any{
		"key":    "varve.contents",
		"reason": "reserved",
	})
	var s session
	var stderr strings.Builder
	message := s.describe(t.Context(), failure)
	writeMessage(&stderr, "error", message.sentence, message.steps)

	const want = "error: \"varve.contents\" is one of Varve's own keys\n" +
		"  keys that begin varve. are set by Varve\n"
	if got := stderr.String(); got != want {
		t.Fatalf("reserved key refusal = %q, want %q", got, want)
	}
}

// TestNotListableText prints STORAGE_NOT_LISTABLE as the server's message,
// with the inventory as the other read for ls and no step for refresh.
func TestNotListableText(t *testing.T) {
	const why = "Varve cannot list this level of media: Azure does not give it in order"
	failure := apierr.New(apierr.Code(apiv1.ErrorCodeSTORAGENOTLISTABLE), why, map[string]any{
		"storage_id": "bk_d6jc2u0fctc5g3p2m7hg",
		"protocol":   "azure_blob",
	})
	root := &cobra.Command{Use: "varve"}
	ls := &cobra.Command{Use: "ls"}
	refresh := &cobra.Command{Use: "refresh"}
	root.AddCommand(ls, refresh)

	for _, test := range []struct {
		command *cobra.Command
		want    string
	}{
		{ls, "error: " + why + "\n  to read it from its inventory: leave out --live\n"},
		{refresh, "error: " + why + "\n"},
	} {
		s := session{command: test.command}
		var stderr strings.Builder
		message := s.describe(t.Context(), failure)
		writeMessage(&stderr, "error", message.sentence, message.steps)
		if got := stderr.String(); got != test.want {
			t.Errorf("%s: %q, want %q", test.command.CommandPath(), got, test.want)
		}
	}
}
