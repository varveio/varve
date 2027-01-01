// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/storage"
)

func inventoryStorageOperand(h host, word string) (string, error) {
	if err := h.grammar().refuseAddress(word, false); err != nil {
		return "", err
	}

	form := storageAddForm(word)
	if form == addPath {
		return parseOperand(h, operandStorage, word)
	}

	rawScheme := strings.TrimSuffix(string(form), "://")
	if _, remote := storage.TreeProtocolForScheme(rawScheme); remote {
		if _, err := storage.ParseRemoteFilesystemURI(word); err != nil {
			return "", mistakef("%q is not a STORAGE", displayWord(word))
		}
		return word, nil
	}

	protocol, _, _ := storage.ProtocolOrAlias(rawScheme)
	if _, err := uriBucket(word, string(form), len(protocol.Address)); err != nil {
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
	typed := typedTarget{
		word: operand, form: formURI, scheme: scheme, rest: rest,
	}
	if _, ok := storage.TreeProtocolForScheme(scheme); ok {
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
