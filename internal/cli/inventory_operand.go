// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"
)

func inventoryStorageOperand(h host, word string) (string, error) {
	if err := h.grammar().refuseSignature(word); err != nil {
		return "", err
	}

	form := storageAddForm(word)
	if form == addPath {
		return parseOperand(h, operandStorage, word)
	}

	parts := 1
	if form == addAzure {
		parts = 2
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
	bucket, err := s.bucketByURI(ctx, typedTarget{
		word: operand, scheme: scheme, rest: rest,
	})
	if err != nil {
		return "", err
	}

	return bucket.storage.ID, nil
}
