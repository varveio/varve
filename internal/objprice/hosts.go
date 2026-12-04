// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package objprice

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

var dnsName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func endpointHost(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return normalizeHost(parsed.Hostname())
}

func checkHostPattern(pattern string) error {
	suffix, wildcard := strings.CutPrefix(pattern, "*.")
	if _, err := netip.ParseAddr(suffix); err == nil && !wildcard {
		return nil
	}
	if len(suffix) > 253 || !dnsName.MatchString(suffix) {
		return fmt.Errorf("invalid host pattern %q", pattern)
	}
	return nil
}

func matchesHost(pattern, host string) bool {
	suffix, wildcard := strings.CutPrefix(pattern, "*.")
	if !wildcard {
		return host == pattern
	}
	if !strings.HasSuffix(host, "."+suffix) || !dnsName.MatchString(host) {
		return false
	}
	_, err := netip.ParseAddr(host)
	return err != nil
}

// overlappingHosts reports whether any endpoint could select both patterns.
func overlappingHosts(first, second string) bool {
	firstBase, firstWildcard := strings.CutPrefix(first, "*.")
	secondBase, secondWildcard := strings.CutPrefix(second, "*.")
	switch {
	case firstWildcard && secondWildcard:
		// Prefix a label so a numeric suffix is tested as a DNS name.
		return matchesHost(first, "x."+secondBase) || matchesHost(second, "x."+firstBase)
	case secondWildcard:
		return matchesHost(second, firstBase)
	default:
		return matchesHost(first, secondBase)
	}
}
