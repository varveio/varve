// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"strings"
	"testing"
)

func unixGrammar() grammar {
	return grammar{workingDir: func() (string, error) { return "/home/dana/proj", nil }}
}

func TestTargetForms(t *testing.T) {
	for word, want := range map[string]typedTarget{
		"data":                     {form: formLocal, local: "/home/dana/proj/data"},
		"./a:b":                    {form: formLocal, local: "/home/dana/proj/a:b"},
		"lab/./x/..//atlas/":       {form: formLocal, local: "/home/dana/proj/lab/atlas"},
		"/mnt/work":                {form: formLocal, local: "/mnt/work"},
		"../up":                    {form: formLocal, local: "/home/dana/up"},
		"work:":                    {form: formHeadRest, head: "work"},
		"work:x:y":                 {form: formHeadRest, head: "work", tail: "x:y"},
		"devbox:/mnt/work":         {form: formHeadRest, head: "devbox", tail: "/mnt/work"},
		"fs_d6jc2s8fctc5g3p2m7g0:": {form: formHeadRest, head: "fs_d6jc2s8fctc5g3p2m7g0"},
		"s3://bucket/key":          {form: formURI, scheme: "s3", rest: "bucket/key"},
		"file:///abs/path":         {form: formURI, scheme: "file", rest: "/abs/path", local: "/abs/path"},
	} {
		got, err := unixGrammar().read(word)
		if err != nil {
			t.Errorf("read(%q): %v", word, err)
			continue
		}
		want.word = word
		if got != want {
			t.Errorf("read(%q) = %+v, want %+v", word, got, want)
		}
	}
}

func TestTargetMistakes(t *testing.T) {
	for _, word := range []string{"", "s3:bucket/x", "file:x", "c:atlas", "Work:x", "inv_d6jd41gfctc5g3p2m7j0:x", "ca_d6jc2tgfctc5g3p2m7h0:"} {
		_, err := unixGrammar().read(word)
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Errorf("read(%q) = %v, want a mistake of the command line", word, err)
		}
	}
}

func TestPathMap(t *testing.T) {
	entries, err := parsePathMap(unixGrammar(), "/workspaces/proj=mac:/Users/me/proj,/workspaces/proj/data=work:,/srv=archive:runs/")
	if err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]string{
		"/workspaces/proj":          "mac:/Users/me/proj",
		"/workspaces/proj/runs/42":  "mac:/Users/me/proj/runs/42",
		"/workspaces/proj/data/x/y": "work:x/y",
		"/workspaces/proj/data":     "work:",
		"/srv/a":                    "archive:runs/a",
	} {
		if got, ok := entries.apply(path); !ok || got != want {
			t.Errorf("apply(%q) = %q, %v; want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"/workspaces/proj2", "/elsewhere"} {
		if got, ok := entries.apply(path); ok {
			t.Errorf("apply(%q) = %q, want no entry", path, got)
		}
	}

	for _, value := range []string{"/a", "a=work:", "/a=work:,/a=mac:/x", "/a=nothing"} {
		if _, err := parsePathMap(unixGrammar(), value); err == nil {
			t.Errorf("parsePathMap(%q) is accepted, want a mistake", value)
		}
	}
}

func TestValueForms(t *testing.T) {
	sizes := map[string]int64{"0": 0, "512B": 512, "4K": 4096, "1.5G": 1610612736, "2KB": 2000, "3KiB": 3072, "10G": 10 << 30}
	for text, want := range sizes {
		if got, err := parseSize(text); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"big", "", "1X", "iB", "-1K"} {
		if _, err := parseSize(text); err == nil {
			t.Errorf("parseSize(%q) is accepted", text)
		}
	}
	for _, text := range []string{"0s", "soon", "1.5m", "5"} {
		if _, err := parseDuration(text); err == nil {
			t.Errorf("parseDuration(%q) is accepted", text)
		}
	}
	for _, text := range []string{"seed={}", "seed=[1]", "seed=null", "seed=x"} {
		if _, _, err := parseKeyJSON(text); err == nil {
			t.Errorf("parseKeyJSON(%q) is accepted", text)
		}
	}
}

func TestUnknownSchemeOperands(t *testing.T) {
	for _, args := range [][]string{{"show", "foo://x"}, {"inventory", "import", "work", "ftp://x"}, {"storage", "add", "foo://x"}} {
		word := args[len(args)-1]
		stdout, stderr, status := runCommand(t, append(args, "--endpoint", "http://127.0.0.1:0"))
		firstLine, _, _ := strings.Cut(stderr, "\n")
		if stdout != "" || firstLine != "error: "+word+" has a scheme Varve does not read" || status != 2 {
			t.Errorf("%v: stdout=%q stderr=%q exit=%d", args, stdout, stderr, status)
		}
	}
}
