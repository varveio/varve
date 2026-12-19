// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
)

// UnmarshalJSON checks the settings of known storage kinds and protocols,
// and refuses null settings for them. Settings for unfamiliar protocols
// remain opaque to the client.
func (storage *Storage) UnmarshalJSON(data []byte) error {
	type plain Storage
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	raw := decoded.Settings.union
	if len(raw) != 0 {
		var target any
		switch {
		case decoded.Kind == StorageKindFilesystem:
			target = new(FilesystemSettings)
		case decoded.Kind == StorageKindBucket && decoded.Protocol != nil:
			switch *decoded.Protocol {
			case StorageProtocolS3:
				target = new(S3Settings)
			case StorageProtocolGcs:
				target = new(GCSSettings)
			case StorageProtocolAzureBlob:
				target = new(AzureBlobSettings)
			}
		}
		if target != nil {
			if isJSONNull(raw) {
				return errors.New(`required member "settings" is null`)
			}
			if err := json.Unmarshal(raw, target); err != nil {
				return err
			}
		}
	}

	*storage = Storage(decoded)
	return nil
}
