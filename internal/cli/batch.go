// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// pathFile is the FILE of register -f: one JSON object whose only member
// is items. What an item holds is the operation's to check, so each is
// kept as it was written, apart from its path.
type pathFile struct {
	items []map[string]json.RawMessage
}

// readPathFile reads FILE, or standard input for "-". A file that cannot
// be read, is not one JSON object, has no items, or has another member is
// a mistake of the command line.
func readPathFile(name string, stdin io.Reader) (pathFile, error) {
	label := displayWord(name)
	var (
		data []byte
		err  error
	)
	if name == "-" {
		label = "standard input"
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(name)
	}
	if err != nil {
		return pathFile{}, mistakef("%s: it cannot be read", label)
	}

	// JSON text is UTF-8 (RFC 8259 §8.1); decoding would replace each
	// invalid byte with U+FFFD and send a value that was never written.
	if !utf8.Valid(data) || !json.Valid(data) {
		return pathFile{}, mistakef("%s: it is not one JSON object", label)
	}
	if field, ok := repeatedMember(data); ok {
		return pathFile{}, &usageError{sentence: fmt.Sprintf("%s: %s is given twice", label, field), field: &field}
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return pathFile{}, mistakef("%s: it is not one JSON object", label)
	}
	for _, member := range slices.Sorted(maps.Keys(members)) {
		if member != "items" {
			return pathFile{}, mistakef("%s: %q is not a member of a file of paths; it holds items alone", label, member)
		}
	}
	raw, ok := members["items"]
	if !ok {
		return pathFile{}, mistakef("%s: it has no items", label)
	}

	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return pathFile{}, mistakef("%s: its items are not a list of objects", label)
	}

	return pathFile{items: items}, nil
}

// repeatedMember is the first member name that one object of data, valid
// JSON, gives twice at any depth, written as details.field is
// (api/v1/spec/api/request-checks.md, *A member given twice*): `items[0].tags.team`.
// Of several, it is the one whose second occurrence comes first. ok is
// false when no name is given twice; a name may be empty, so the field may
// be too.
// Decoding into a map would keep one of the two values, so the file is
// read token by token.
func repeatedMember(data []byte) (field string, ok bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	field, ok, _ = repeatedIn(decoder, "", true)

	return field, ok
}

// repeatedIn reads the next value from decoder, the one at the field at,
// or the top of the file when root is set, and returns the first member
// name given twice in it, as a field, with ok set.
func repeatedIn(decoder *json.Decoder, at string, root bool) (field string, ok bool, err error) {
	token, err := decoder.Token()
	if err != nil {
		return "", false, err
	}

	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return "", false, err
			}
			name, _ := key.(string)
			field := name
			if !root {
				field = at + "." + name
			}
			if seen[name] {
				return field, true, nil
			}
			seen[name] = true
			if repeat, ok, err := repeatedIn(decoder, field, false); ok || err != nil {
				return repeat, ok, err
			}
		}
	case json.Delim('['):
		for i := 0; decoder.More(); i++ {
			if repeat, ok, err := repeatedIn(decoder, fmt.Sprintf("%s[%d]", at, i), false); ok || err != nil {
				return repeat, ok, err
			}
		}
	default:
		return "", false, nil
	}

	_, err = decoder.Token()
	return "", false, err
}

// body is the applyPathBatch body: each item's path joined to the
// target's path, by "/" in a Filesystem and to the letter in a Bucket.
// Only a path written as a JSON string is joined; null or another value,
// and an item that is null, is sent as written, for the operation to
// refuse.
func (f pathFile) body(at resolved, dryRun, atomic, anonymous bool) ([]byte, error) {
	items := slices.Clone(f.items)
	for i, item := range f.items {
		if item == nil {
			continue
		}

		joined := make(map[string]json.RawMessage, len(item))
		for key, value := range item {
			joined[key] = value
		}

		var path *string
		if raw, ok := item["path"]; ok && json.Unmarshal(raw, &path) == nil && path != nil {
			encoded, err := json.Marshal(joinItemPath(at, *path))
			if err != nil {
				return nil, err
			}
			joined["path"] = encoded
		}
		items[i] = joined
	}

	request := map[string]any{"items": items}
	if anonymous {
		request["anonymous"] = true
	}
	if dryRun {
		request["dry_run"] = true
	}
	if atomic {
		request["atomic"] = true
	}

	return json.Marshal(request)
}

func joinItemPath(at resolved, path string) string {
	if at.storage.Kind == apiv1.StorageKindBucket {
		return at.path + path
	}
	if at.path == "" {
		return path
	}

	return at.path + "/" + path
}

// applyBatch sends the file to applyPathBatch and prints one line for
// each item. Any item invalid, failed or skipped is exit 1.
func (s *session) applyBatch(ctx context.Context, at resolved, file pathFile, dryRun, atomic, anonymous bool) error {
	body, err := file.body(at, dryRun, atomic, anonymous)
	if err != nil {
		return err
	}

	response, err := s.client.ApplyPathBatchWithBodyWithResponse(ctx, string(at.storage.ID), "application/json", bytes.NewReader(body))
	var failure *apierr.Error
	if errors.As(err, &failure) {
		text := s.describe(ctx, failure)
		return explained(failure, text)
	}
	if err != nil {
		return err
	}
	if response.JSON200 == nil {
		return unexpected(response.Status())
	}

	out := s.command.OutOrStdout()
	if s.app.format == formatJSON {
		answer, err := shownBatch(response.Body, at)
		if err != nil {
			return err
		}
		if err := writeJSON(out, answer); err != nil {
			return err
		}
	} else if s.app.format == formatTSV {
		var rows []pathRow
		for _, item := range response.JSON200.Items {
			if item.Result != nil && item.Result.Registration != nil {
				rows = append(rows, rowOfPath(*item.Result.Registration))
			}
		}
		if err := writeTSV(out, s.app.listOptions(), s.registeredPathColumns(ctx, listFigures{}), rows); err != nil {
			return err
		}
	} else if err := s.writeBatch(ctx, out, at, *response.JSON200); err != nil {
		return err
	}

	for _, item := range response.JSON200.Items {
		switch item.Status {
		case apiv1.PathBatchItemResultStatusInvalid, apiv1.PathBatchItemResultStatusFailed, apiv1.PathBatchItemResultStatusSkipped:
			return errReported
		}
	}

	return nil
}

// typedItemPath is the path the file gives for an item, without the path of the
// target that joinItemPath put before it.
func typedItemPath(at resolved, path string) string {
	return strings.TrimPrefix(path, joinItemPath(at, ""))
}

// shownBatch is body, the answer of applyPathBatch, with the path of each item that
// was refused, in the item and in its error, as displayOperand prints it. An item
// that was or would be registered keeps its path exactly, as the record does.
func shownBatch(body []byte, at resolved) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var answer map[string]any
	if err := decoder.Decode(&answer); err != nil {
		return nil, fmt.Errorf("the server's answer is not JSON: %w", err)
	}

	masked := false
	items, _ := answer["items"].([]any)
	for i, item := range items {
		members, _ := item.(map[string]any)
		path, _ := members["path"].(string)
		typed := typedItemPath(at, path)
		if shown := displayOperand(typed); shown != typed && members["result"] == nil && refusedItem(members["status"]) {
			items[i] = maskStrings(item, wordMask(typed, shown))
			masked = true
		}
	}
	if !masked {
		return body, nil
	}

	return json.Marshal(answer)
}

func refusedItem(status any) bool {
	switch status {
	case string(apiv1.PathBatchItemResultStatusInvalid), string(apiv1.PathBatchItemResultStatusFailed), string(apiv1.PathBatchItemResultStatusSkipped):
		return true
	default:
		return false
	}
}

func (s *session) writeBatch(ctx context.Context, writer io.Writer, at resolved, result apiv1.PathBatchResult) error {
	var lines strings.Builder
	for _, item := range result.Items {
		typed := typedItemPath(at, item.Path)
		shown := displayOperand(typed)
		line := string(item.Status) + " " + printableTarget(at.at(joinItemPath(at, shown)))
		switch item.Status {
		case apiv1.PathBatchItemResultStatusInvalid, apiv1.PathBatchItemResultStatusFailed:
			if item.Error != nil {
				failure := apierr.New(apierr.Code(item.Error.Code), item.Error.Message, item.Error.Details)
				sentence := s.describe(ctx, failure).sentence
				if shown != typed {
					sentence = wordMask(typed, shown)(sentence)
				}
				line += ": " + printable(redactStoreToken(sentence))
			}
		}
		fmt.Fprintln(&lines, line)
	}

	if _, err := io.WriteString(writer, lines.String()); err != nil {
		return err
	}

	for _, item := range result.Items {
		if item.Result != nil && firstReadingLive(item.Result.Refresh) {
			s.noteCredentialedUse(at.storage)
			break
		}
	}

	return nil
}
