// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/storage"
)

func inventoryStorageOperand(h host, word string) (string, error) {
	if err := h.grammar().refuseSignature(word); err != nil {
		return "", err
	}

	form := storageAddForm(word)
	if form == addPath {
		return parseOperand(h, operandStorage, word)
	}

	scheme := strings.TrimSuffix(string(form), "://")
	var parts int
	if protocol, ok := storage.ProtocolOfScheme(scheme); ok {
		parts = len(protocol.Address)
	} else if remote, ok := storage.RemoteFilesystemProtocolOfScheme(scheme); ok {
		parts = len(remote.Address)
	}
	if _, err := uriBucket(word, string(form), parts); err != nil {
		return "", mistakef("%q is not a STORAGE", displayWord(word))
	}

	return word, nil
}

func (s *session) inventoryStorageName(ctx context.Context, operand string) (string, error) {
	form := storageAddForm(operand)
	if form == addPath {
		return s.storageName(ctx, operand)
	}

	scheme, rest, _ := strings.Cut(operand, "://")
	typed := typedTarget{word: operand, scheme: scheme, rest: rest}
	if _, ok := storage.RemoteFilesystemProtocolOfScheme(scheme); ok {
		remote, err := s.remoteFilesystemByURI(ctx, typed)
		if err != nil {
			return "", err
		}
		return remote.storage.ID, nil
	}
	bucket, err := s.bucketByURI(ctx, typed)
	if err != nil {
		return "", err
	}

	return bucket.storage.ID, nil
}
