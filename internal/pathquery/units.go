// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// errUnit is a size or a duration not in its form.
var errUnit = errors.New("not of the form")

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?) ?(B|[KMGT]|[KMGT]iB|[KMGT]B)?$`)

// ParseSize reads a number and a unit exactly: K, M, G, T and KiB… are
// powers of 1024; KB, MB, GB, TB powers of 1000; no unit or B is bytes.
// It answers the whole bytes and whether a fraction of a byte is left,
// as 1.1K, 1126.4 bytes, leaves one. A size above the largest int64 is
// refused. The CLI's SIZE and the query's size terms are read by it.
func ParseSize(text string) (whole int64, fraction bool, err error) {
	match := sizePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false, errUnit
	}

	size, ok := new(big.Rat).SetString(match[1])
	if !ok {
		return 0, false, errUnit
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

	bytes := new(big.Int).Quo(size.Num(), size.Denom())
	if !bytes.IsInt64() || bytes.Int64() == math.MaxInt64 && !size.IsInt() {
		return 0, false, errUnit
	}

	return bytes.Int64(), !size.IsInt(), nil
}

var (
	durationPart  = regexp.MustCompile(`^([0-9]+)([smhd])`)
	durationUnits = map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}
)

// ParseDuration adds whole-number parts with units s, m, h or d, for a
// total of at least one second: the CLI's DURATION, and N in a query's
// now-N.
func ParseDuration(text string) (time.Duration, error) {
	var total time.Duration
	for text != "" {
		part := durationPart.FindStringSubmatch(text)
		if part == nil {
			return 0, errUnit
		}

		count, err := strconv.ParseInt(part[1], 10, 64)
		unit := durationUnits[part[2]]
		if err != nil || count > int64((math.MaxInt64-total)/unit) {
			return 0, errUnit
		}
		total += time.Duration(count) * unit
		text = text[len(part[0]):]
	}
	if total == 0 {
		return 0, errUnit
	}

	return total, nil
}
