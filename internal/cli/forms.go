// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The words a flag's value is read as (cli.yaml, `values`).
const (
	formN        = "N"
	formSize     = "SIZE"
	formDuration = "DURATION"
	formTime     = "TIME"
	formKeyValue = "KEY=VALUE"
	formKeyJSON  = "KEY=JSON"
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
func checkForms(command *cobra.Command) error {
	var refused error
	command.Flags().Visit(func(flag *pflag.Flag) {
		if refused != nil {
			return
		}
		for _, value := range flagValues(flag) {
			if !validForm(flag, value) {
				refused = mistakef("--%s needs %s, got %q", flag.Name, flagForm(flag), displayWord(value))
				return
			}
		}
	})

	return refused
}

func flagValues(flag *pflag.Flag) []string {
	if values, ok := flag.Value.(pflag.SliceValue); ok {
		return values.GetSlice()
	}

	return []string{flag.Value.String()}
}

// validForm reports whether value is of flag's form. A value that is not
// UTF-8 is of no form but FILE or an --endpoint of unix://, names this
// machine opens: JSON would change any other on the wire. An empty
// --endpoint or --token-file names no server and no file, and is not read
// as one not given, nor hidden by a later occurrence (emptySticks), so the
// record on this machine is never used in place of the server meant.
func validForm(flag *pflag.Flag, value string) bool {
	if value == "" && (flag.Name == "endpoint" || flag.Name == "token-file") {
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
		_, err = parseTime(time.Now(), value)
	case formKeyValue:
		_, _, err = parseKeyValue(value)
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

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?) ?(B|[KMGT]|[KMGT]iB|[KMGT]B)?$`)

// parseSize reads a SIZE as its whole bytes, rounded down.
func parseSize(text string) (int64, error) {
	whole, _, err := sizeBytes(text)

	return whole, err
}

// sizeBytes reads a number and a unit exactly: K, M, G, T and KiB… are
// powers of 1024; KB, MB, GB, TB powers of 1000; no unit or B is bytes.
// It answers the whole bytes and whether a fraction of a byte is left,
// as 1.1K, 1126.4 bytes, leaves one. A size above the largest int64 is
// refused.
func sizeBytes(text string) (int64, bool, error) {
	match := sizePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false, errForm
	}

	size, ok := new(big.Rat).SetString(match[1])
	if !ok {
		return 0, false, errForm
	}
	if unit := match[2]; unit != "" && unit != "B" {
		base := int64(1024)
		if len(unit) == 2 {
			base = 1000
		}
		exponent := int64(strings.IndexByte("KMGT", unit[0]) + 1)
		scale := new(big.Int).Exp(big.NewInt(base), big.NewInt(exponent), nil)
		size.Mul(size, new(big.Rat).SetInt(scale))
	}

	whole := new(big.Int).Quo(size.Num(), size.Denom())
	if !whole.IsInt64() || whole.Int64() == math.MaxInt64 && !size.IsInt() {
		return 0, false, errForm
	}

	return whole.Int64(), !size.IsInt(), nil
}

var durationPart = regexp.MustCompile(`^([0-9]+)([smhd])`)

// parseDuration adds whole-number parts with units s, m, h or d, for a
// total of at least one second.
func parseDuration(text string) (time.Duration, error) {
	units := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}
	var total time.Duration
	for text != "" {
		part := durationPart.FindStringSubmatch(text)
		if part == nil {
			return 0, errForm
		}

		count, err := strconv.ParseInt(part[1], 10, 64)
		unit := units[part[2]]
		if err != nil || count > int64((math.MaxInt64-total)/unit) {
			return 0, errForm
		}
		total += time.Duration(count) * unit
		text = text[len(part[0]):]
	}
	if total == 0 {
		return 0, errForm
	}

	return total, nil
}

// parseTime reads a DURATION, meaning that long before now, or an RFC 3339
// instant.
func parseTime(now time.Time, text string) (time.Time, error) {
	if since, err := parseDuration(text); err == nil {
		return now.Add(-since).UTC(), nil
	}

	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, errForm
	}

	return at.UTC(), nil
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

// parseKeyJSON reads KEY=JSON, the value a JSON string, number or boolean.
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

	switch value.(type) {
	case string, json.Number, bool:
		return key, value, nil
	default:
		return "", nil, errForm
	}
}
