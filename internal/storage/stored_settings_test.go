// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestDecodeCloudAccountSettings pins the decoding behavior and exact error
// text for valid, forward-compatible, and malformed cloud account settings.
func TestDecodeCloudAccountSettings(t *testing.T) {
	t.Run("valid and forward-compatible", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			stored      string
			wantProfile *string
			wantUnread  bool
		}{
			{
				name:   "empty object",
				stored: `{}`,
			},
			{
				name:        "aws_profile set",
				stored:      `{"aws_profile":"prod"}`,
				wantProfile: stringPointer("prod"),
			},
			{
				name:        "leading whitespace",
				stored:      " \t\r\n{\"aws_profile\":\"prod\"}",
				wantProfile: stringPointer("prod"),
			},
			{
				name:   "explicit null profile",
				stored: `{"aws_profile":null}`,
			},
			{
				name:        "unknown key marks unread",
				stored:      `{"aws_profile":"prod","future_setting":123}`,
				wantProfile: stringPointer("prod"),
				wantUnread:  true,
			},
			{
				name:       "wrong case key is not matched and marks unread",
				stored:     `{"AWS_PROFILE":"prod"}`,
				wantUnread: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, unread, err := storage.DecodeCloudAccountSettings([]byte(tc.stored))
				if err != nil {
					t.Fatalf("DecodeCloudAccountSettings(%q) error = %v", tc.stored, err)
				}
				if unread != tc.wantUnread {
					t.Errorf("DecodeCloudAccountSettings(%q) unread = %t, want %t", tc.stored, unread, tc.wantUnread)
				}
				if (got.AWSProfile == nil) != (tc.wantProfile == nil) || (got.AWSProfile != nil && *got.AWSProfile != *tc.wantProfile) {
					t.Errorf("DecodeCloudAccountSettings(%q) AWSProfile = %v, want %v", tc.stored, got.AWSProfile, tc.wantProfile)
				}
			})
		}
	})

	t.Run("invalid settings error text", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			stored   string
			wantErr  string
			typeErr  bool
			syntaxOk bool
		}{
			{
				name:    "empty",
				stored:  ``,
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:    "whitespace only",
				stored:  " \t\r\n",
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:    "null",
				stored:  `null`,
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:    "array",
				stored:  `[]`,
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:    "number",
				stored:  `123`,
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:    "string",
				stored:  `"prod"`,
				wantErr: "database contains invalid cloud account settings: settings are not a JSON object",
			},
			{
				name:     "truncated object",
				stored:   `{`,
				wantErr:  "database contains invalid cloud account settings: unexpected end of JSON input",
				syntaxOk: true,
			},
			{
				name:     "trailing object",
				stored:   `{} {}`,
				wantErr:  "database contains invalid cloud account settings: invalid character '{' after top-level value",
				syntaxOk: true,
			},
			{
				name:    "number aws_profile names cloudAccountSettings",
				stored:  `{"aws_profile":123}`,
				wantErr: "database contains invalid cloud account settings: json: cannot unmarshal number into Go struct field cloudAccountSettings.aws_profile of type string",
				typeErr: true,
			},
			{
				name:    "array aws_profile names cloudAccountSettings",
				stored:  `{"aws_profile":["prod"]}`,
				wantErr: "database contains invalid cloud account settings: json: cannot unmarshal array into Go struct field cloudAccountSettings.aws_profile of type string",
				typeErr: true,
			},
			{
				name:    "object aws_profile names cloudAccountSettings",
				stored:  `{"aws_profile":{}}`,
				wantErr: "database contains invalid cloud account settings: json: cannot unmarshal object into Go struct field cloudAccountSettings.aws_profile of type string",
				typeErr: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, unread, err := storage.DecodeCloudAccountSettings([]byte(tc.stored))
				if err == nil {
					t.Fatalf("DecodeCloudAccountSettings(%q) = (%+v, %t, nil), want error %q", tc.stored, got, unread, tc.wantErr)
				}
				if got.AWSProfile != nil || unread {
					t.Errorf("DecodeCloudAccountSettings(%q) on error = (%+v, %t), want zero values", tc.stored, got, unread)
				}
				if err.Error() != tc.wantErr {
					t.Errorf("DecodeCloudAccountSettings(%q) error = %q, want %q", tc.stored, err.Error(), tc.wantErr)
				}
				if tc.typeErr {
					var unmarshalErr *json.UnmarshalTypeError
					if !errors.As(err, &unmarshalErr) {
						t.Errorf("DecodeCloudAccountSettings(%q) error type = %T, want *json.UnmarshalTypeError", tc.stored, err)
					}
				}
				if tc.syntaxOk {
					var syntaxErr *json.SyntaxError
					if !errors.As(err, &syntaxErr) {
						t.Errorf("DecodeCloudAccountSettings(%q) error type = %T, want *json.SyntaxError", tc.stored, err)
					}
				}
			})
		}
	})

	t.Run("encode round-trip", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			settings storage.CloudAccountSettings
			wantJSON string
		}{
			{"empty", storage.CloudAccountSettings{}, `{}`},
			{"with profile", storage.CloudAccountSettings{AWSProfile: stringPointer("prod")}, `{"aws_profile":"prod"}`},
		} {
			encoded, err := storage.EncodeCloudAccountSettings(tc.settings)
			if err != nil {
				t.Fatalf("%s: EncodeCloudAccountSettings() error = %v", tc.name, err)
			}
			if string(encoded) != tc.wantJSON {
				t.Errorf("%s: encoded = %s, want %s", tc.name, encoded, tc.wantJSON)
			}
			decoded, unread, err := storage.DecodeCloudAccountSettings(encoded)
			if err != nil || unread {
				t.Fatalf("%s: DecodeCloudAccountSettings(%s) = (%+v, %t, %v)", tc.name, encoded, decoded, unread, err)
			}
			if (decoded.AWSProfile == nil) != (tc.settings.AWSProfile == nil) || (decoded.AWSProfile != nil && *decoded.AWSProfile != *tc.settings.AWSProfile) {
				t.Errorf("%s: decoded AWSProfile = %v, want %v", tc.name, decoded.AWSProfile, tc.settings.AWSProfile)
			}
		}
	})
}
