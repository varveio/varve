// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/quantity"
)

// The words a flag's value is read as (cli.yaml, `values`).
const (
	formN           = "N"
	formSize        = "SIZE"
	formDuration    = "DURATION"
	formTime        = "TIME"
	formKeyValue    = "KEY=VALUE"
	formKeyOptValue = "KEY[=VALUE]"
	formKeyJSON     = "KEY=JSON"
)

// stringFlag adds a flag that takes a value, read as form; the value is
// kept as typed and checked by checkForms before the command runs.
func stringFlag(command *cobra.Command, target *string, name, short, form, help string) {
	command.Flags().StringVarP(target, name, short, "", help)
	setForm(command.Flags().Lookup(name), form)
}

// arrayFlag is stringFlag for a flag that may be repeated.
func arrayFlag(command *cobra.Command, target *[]string, name, short, form, help string) {
	command.Flags().StringArrayVarP(target, name, short, nil, help)
	setForm(command.Flags().Lookup(name), form)
}

// wordArrayFlag is arrayFlag for a flag whose values are each one of
// words.
func wordArrayFlag(command *cobra.Command, target *[]string, name, value string, words []string, help string) {
	arrayFlag(command, target, name, "", value, help)
	command.Flags().Lookup(name).Annotations[oneOfAnnotation] = words
}

// wordFlag is stringFlag for a flag whose value is one of words.
func wordFlag(command *cobra.Command, target *string, name, value string, words []string, help string) {
	stringFlag(command, target, name, "", value, help)
	command.Flags().Lookup(name).Annotations[oneOfAnnotation] = words
}

// flagForm is the FORM a mistake names for a flag: its value's word, or
// its one_of joined by commas and a last "or".
func flagForm(flag *pflag.Flag) string {
	if words := flag.Annotations[oneOfAnnotation]; len(words) > 0 {
		return joinOr(words)
	}
	if form := flag.Annotations[formAnnotation]; len(form) > 0 {
		return form[0]
	}

	return "a value"
}

// joinOr joins words by ", " and a last " or ".
func joinOr(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}

	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// checkForms refuses a flag whose value is not of its form, as `--NAME
// needs FORM, got "VALUE"`, VALUE as displayWord prints it. It checks the
// form and nothing more.
func checkForms(now func() time.Time, command *cobra.Command) error {
	var refused error
	command.Flags().Visit(func(flag *pflag.Flag) {
		if refused != nil {
			return
		}
		for _, value := range flagValues(flag) {
			if !validForm(now, flag, value) {
				refused = mistakef("--%s needs %s, got %q", flag.Name, flagForm(flag), shownValue(flag.Name, value))
				if _, explained := formTakes[flagForm(flag)]; explained {
					refused = quantityMistake(flag.Name, flagForm(flag), value)
				}
				return
			}
		}
	})

	return refused
}

// shownValue is the value of --name as a message prints it.
func shownValue(name, value string) string {
	if name == "endpoint" && value != "" {
		return redactedEndpoint(value)
	}
	return displayWord(value)
}

func flagValues(flag *pflag.Flag) []string {
	if values, ok := flag.Value.(pflag.SliceValue); ok {
		return values.GetSlice()
	}

	return []string{flag.Value.String()}
}

// validForm reports whether value is of flag's form. A value that is not
// UTF-8 is of no form but FILE or an --endpoint of unix://, names this
// An empty --endpoint or --token-file names no server and no file, and is not
// read as one not given, nor hidden by a later occurrence (emptySticks), so the
// record on this machine is never used in place of the server meant. An empty
// --expected-digest is refused too: it would take any manifest.
func validForm(now func() time.Time, flag *pflag.Flag, value string) bool {
	if value == "" && (flag.Name == "endpoint" || flag.Name == "token-file" || flag.Name == "expected-digest") {
		return false
	}

	if words := flag.Annotations[oneOfAnnotation]; len(words) > 0 {
		for _, word := range words {
			if value == word {
				return true
			}
		}
		return false
	}

	form := flag.Annotations[formAnnotation]
	if len(form) == 0 {
		return true
	}
	opened := form[0] == "FILE" || (flag.Name == "endpoint" && strings.HasPrefix(value, "unix://"))
	if !opened && !utf8.ValidString(value) {
		return false
	}

	var err error
	switch form[0] {
	case formN:
		_, err = parseN(value)
	case formSize:
		_, err = parseSize(value)
	case formDuration:
		_, err = parseDuration(value)
	case formTime:
		_, err = parseTime(now(), value)
	case formKeyValue:
		_, _, err = parseKeyValue(value)
	case formKeyOptValue:
		_, _, _, err = parseKeyOptValue(value)
	case formKeyJSON:
		_, _, err = parseKeyJSON(value)
	}

	return err == nil
}

var errForm = errors.New("not of the form")

// parseN reads a whole number written in digits.
func parseN(text string) (int64, error) {
	if text == "" || strings.Trim(text, "0123456789") != "" {
		return 0, errForm
	}

	return strconv.ParseInt(text, 10, 64)
}

// parseSize reads a SIZE as its whole bytes, rounded down.
func parseSize(text string) (int64, error) {
	whole, _, err := sizeBytes(text)

	return whole, err
}

// sizeBytes is quantity.ParseSize, any error errForm.
func sizeBytes(text string) (int64, bool, error) {
	whole, fraction, err := quantity.ParseSize(text)
	if err != nil {
		return 0, false, errForm
	}

	return whole, fraction, nil
}

// parseDuration reads a DURATION flag's value, a duration of at least the one
// second its operation counts in. Any error is errForm.
func parseDuration(text string) (time.Duration, error) {
	duration, err := quantity.ParseDuration(text)
	if err != nil || duration < time.Second {
		return 0, errForm
	}

	return duration, nil
}

// parseTime reads the TIME of a flag that looks back from now, its start for
// a date: a time, or a duration alone, meaning that long before now.
func parseTime(now time.Time, text string) (time.Time, error) {
	if since, err := quantity.ParseDuration(text); err == nil {
		return now.Add(-since).UTC(), nil
	}
	span, err := quantity.ParseTime(now, text)
	if err != nil {
		return time.Time{}, errForm
	}

	return span.From.UTC(), nil
}

// parseKeyValue splits KEY=VALUE at its first =. The key is not checked:
// the operation checks it.
func parseKeyValue(text string) (string, string, error) {
	key, value, found := strings.Cut(text, "=")
	if !found || key == "" {
		return "", "", errForm
	}

	return key, value, nil
}

// parseKeyOptValue reads KEY or KEY=VALUE, splitting at its first =. The
// key must be non-empty; the operation checks the key grammar and value.
func parseKeyOptValue(text string) (key, value string, hasValue bool, err error) {
	key, value, hasValue = strings.Cut(text, "=")
	if key == "" {
		return "", "", false, errForm
	}

	return key, value, hasValue, nil
}

// parseKeyJSON reads KEY=JSON, the value a JSON string, string array, number
// or boolean.
func parseKeyJSON(text string) (string, any, error) {
	key, raw, err := parseKeyValue(text)
	if err != nil {
		return "", nil, err
	}

	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", nil, errForm
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "", nil, errForm
	}

	switch typed := value.(type) {
	case string, json.Number, bool:
		return key, typed, nil
	case []any:
		members := make([]string, len(typed))
		for i, elem := range typed {
			member, ok := elem.(string)
			if !ok {
				return "", nil, errForm
			}
			members[i] = member
		}
		return key, members, nil
	default:
		return "", nil, errForm
	}
}
