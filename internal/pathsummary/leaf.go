// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import "strings"

// A fixed-width decimal after a separator can change spelling while all
// preceding captures and the literal suffix stay the same. Use the normal
// tokenizer for widths that could change a year or calendar-date decision.
type leafRun struct {
	tokens         tokenBuffer
	prefix, suffix string
	width          int
	cached         part
}

func (r *leafRun) scan(name string) part {
	end := len(r.prefix) + r.width
	if r.width != 0 && len(name) == end+len(r.suffix) &&
		strings.HasPrefix(name, r.prefix) && strings.HasSuffix(name, r.suffix) {
		if value := name[len(r.prefix):end]; digits(value) {
			r.cached.values[len(r.cached.values)-1] = value
			return r.cached
		}
	}

	p := r.tokens.scan(name, false)
	r.width = 0
	if len(p.values) == 0 {
		return p
	}
	i := strings.LastIndexByte(p.shape, 0)
	if p.shape[i+1] != 'n' {
		return p
	}
	last := len(p.values) - 1
	width := len(p.values[last])
	suffix := p.shape[i+2:]
	at := len(name) - len(suffix) - width
	// Six digits after a backup date can turn from an invalid clock into
	// a timestamp when the next filename changes only those digits.
	clock := width == 6 && at >= 9 && name[at-1] == '-' && plausible(name[at-9:at-1])
	if clock || width < 5 || width == 8 || at < 1 || !delimiter(name[at-1]) {
		return p
	}

	r.width = width
	r.prefix = strings.Clone(name[:at])
	r.suffix = strings.Clone(suffix)
	r.cached.shape = p.shape
	if cap(r.cached.values) < len(p.values) {
		r.cached.values = make([]string, len(p.values))
	}
	r.cached.values = r.cached.values[:len(p.values)]
	for i, v := range p.values[:last] {
		r.cached.values[i] = strings.Clone(v)
	}
	return p
}
