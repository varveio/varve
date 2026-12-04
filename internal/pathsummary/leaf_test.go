// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"reflect"
	"strings"
	"testing"
)

func TestLeafRunMatchesTokenizer(t *testing.T) {
	var run leafRun
	for _, s := range []string{
		"CC-MAIN-20200101010101-20200101020101-00000.warc.wat.gz",
		"CC-MAIN-20200101010101-20200101020101-00999.warc.wat.gz",
		"CC-MAIN-20200101010101-20200101020101-00a99.warc.wat.gz",
		"sub-00000_warc-12345.gz", "sub-00001_warc-12346.gz",
		"part-20231201.dat", "part-99999999.dat",
		"backup-20240315-999999.sql.gz", "backup-20240315-021500.sql.gz",
		"part-1900.dat", "part-9999.dat",
		"2001-01-99.txt", "2001-01-01.txt",
		"part-00000.waveform", "part-99999.waveform",
		"part-00000", "part-99999", "part-9999", "",
	} {
		if got, want := run.scan(s), scanSegment(s, false); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: cached %+v; tokenizer %+v", s, got, want)
		}
	}
}

func FuzzLeafRun(f *testing.F) {
	f.Add("CC-MAIN-20170522151715-20170522171715-", ".warc.wat.gz", uint8(5))
	f.Add("event-2020-01-01T10:30:00.", "Z.txt", uint8(5))
	f.Add("aaaaaaaa-aaaa-aaaa-aaaa-", ".uuid", uint8(12))

	f.Fuzz(func(t *testing.T, prefix, suffix string, width uint8) {
		if len(prefix)+len(suffix) > TemplateKeyBytes || strings.ContainsAny(prefix+suffix, "/\x00") {
			t.Skip()
		}

		var run leafRun
		for _, digit := range []string{"0", "2", "9"} {
			s := prefix + strings.Repeat(digit, int(width%32)) + suffix
			if got, want := run.scan(s), scanSegment(s, false); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q: cached %+v; tokenizer %+v", s, got, want)
			}
		}
	})
}
